# ADR-0037: Built-in test phone: a synthetic subscriber pair that places a real call through the IMS on a schedule

- **Status:** Accepted (owner-selected batch, phase 7). Built, with unit tests; live results are in the amendment at the end.
- **Date:** 2026-12-14
- **Deciders:** project owner, architect
- **Relates to:** ADR-0014 (configuration engine), ADR-0019 (observability), ADR-0028 (Wi-Fi calling), ADR-0029 (MMTel), ADR-0031 (charging), phase-7 plan §T5

## Context

A VoLTE outage is usually found by a customer. The appliance has health checks for every daemon,
but nothing proves the whole voice path works: that a phone can register through the P-CSCF, that
the S-CSCF finds the callee, that the media proxy relays audio, and that the HSS still holds the
keys. A real phone does that, but not at three in the morning.

The repository had no Go AKA/Milenage and no SIP user agent. Constraints from the project: the
IMS stack only; the packet core is never controlled; no subscriber key, digest or session key is
ever shown, logged or documented; new behaviour is off by default; the P-CSCF must not be restarted
for this (a restart drops real phones for many minutes).

## Decision

**A built-in test phone runs inside `easyims-api`.** Two synthetic IMS-only subscribers, test lines
A and B, are made in the HSS (pyHSS) and nowhere else. A small SIP user agent, written for this,
registers both lines through the P-CSCF with IMS-AKA, calls A to B, exchanges RTP both ways through
rtpengine, hangs up, optionally sends an SMS A to B over IMS, and de-registers. It runs every N
minutes (default 5) and on "Run now". It is off by default.

### Where it runs

In the `easyims-api` process, not as a new daemon or part of the root agent. The probe needs no
privilege: it binds UDP sockets on addresses of this host and talks to the P-CSCF's SIP port. It
needs the secret store, the database and the HSS client, which `easyims-api` already has. A separate
`easyims-probe` unit would have needed its own copy of all three, a way to read the keys (the secret
store is encrypted with a key only `easyims-api` opens), and one more unit for the installer to
manage. The cost is that the probe stops with the API; the Health card shows "not running" when no
run happened for three intervals.

### Source address

Each line sends from its own address, default a loopback address (`127.77.0.1` and `127.77.0.2`;
settings). A loopback address is local to the host and cannot be used by a real phone or spoofed
from the network, it needs no interface or netplan change, and the P-CSCF, the S-CSCF and rtpengine
all run on the same host and reach it. Another host address can be set.

### AKA and Milenage

Milenage (TS 35.206) is implemented in `internal/milenage`, about 100 lines on `crypto/aes`, written
from the specification and checked against the implementors' test data of TS 35.207 (test sets 1
and 2: f1, f1*, f2, f3, f4, f5, f5* and OPc). No third-party library, so nothing to add to CREDITS or
THIRD_PARTY_NOTICES. The user agent answers the S-CSCF's `Digest AKAv1-MD5` challenge as RFC 3310
says: the RAND and AUTN come from the nonce, MAC-A is checked (a challenge that fails is a "wrong
key" failure, not an answer), the SQN is checked against the highest value the line has accepted,
and RES is the password in the Digest response (qop auth). A SQN that is not greater, or too far
ahead, makes the phone send an AUTS (SQN_MS xor AK*, then MAC-S, TS 33.102 6.3.3) in a REGISTER with an
empty response, as a SIM does; the HSS resynchronises and the S-CSCF challenges again. The accepted
SQN is kept between runs with the line's state, never a key.

### IPsec: no carve-out

The P-CSCF creates IPsec security associations only for a REGISTER that carries a Security-Client
header (`route/register.cfg`: `ipsec_create` runs only then). A REGISTER without it is a phone that
does not set up IPsec, which is what a Wi-Fi-calling phone or a Samsung phone using AKAv2 does, and
the site already accepts those. So the test lines register in the clear over UDP, with no change to
the P-CSCF template, no carve-out and no restart. The cost: the probe does not exercise the
IPsec SA set-up, which a real phone on LTE or NR needs; that stays the job of the SIPp-with-IPsec
tests and real phones.

### Synthetic flag

The test lines' IMSIs are held in the `testphone.state` setting; `subscribers.Service` is told them
with `SetSynthetic`. `subscribers.Subscriber.Synthetic` marks a line returned by `Get` or `Find`; the
list, its total, and the subscriber backup (`ExportAll`) leave them out. Other consumers (usage reports of
track T4, charging) ask `subscribers.Service.IsSynthetic(ctx, imsi)` or `testphone.Service.Synthetic(ctx)`.
Charging never charges them: the default test numbers are in the fixed exempt list of the S-CSCF
(`ims.TestPhoneMSISDNA/B`), so a call or SMS to them is never charged. A site that changes the numbers
adds them to its own exempt list; the page says so.

The lines are never created in the packet core. A phone without a data session has no PCRF or PCF
session, so the P-CSCF's per-call Rx or N5 authorisation cannot succeed for it; what the live test
found is in the amendment.

### Numbers and keys

Default MSISDNs are `99900000001` and `99900000002`: country code 999 is reserved by the ITU and
never assigned, so no real number can clash, and no operator's numbering plan uses it. Both are
settings. The IMSIs are the site's MCC and MNC followed by nines ending in 01 and 02. K and OPc are
random, made on the host at the first run, written to the HSS (as every subscriber's are) and, as
`<K>:<OPc>`, to the secret store (`testphone.line_a`, `testphone.line_b`); the secret store has no
reveal. They are held in memory for a run only. If the HSS loses a line (a restore) it is made again
with the same keys; if the keys are lost, both sides get new ones; "Reset the test lines" does it on
demand.

### Results

Each run stores one row in `testphone_runs`: when, how long, who started it, whether it passed,
the failed step, and each step's name, status, time and reason (JSON), with the SIP messages the two
lines sent and received (JSON; Digest responses, `auts` and `cnonce` masked). The messages are
the probe's own view, so they exist for every run whether or not the SIP trace was capturing; where the
trace also holds the dialog (the Call-ID matches) the step links to it. Retention is a setting (14
days). Steps, in order: `provision`, `register_a`, `register_b`, `call_setup`, `call_answer`,
`media_a_to_b`, `media_b_to_a`, `hangup`, `sms` (optional), `deregister`; a failed step names itself
and the steps after it are "skipped".

### Surfaces

- **GUI:** a Test phone page (status, Run now, every setting, run history with per-step times and the
  messages), a card on the Overview and Health pages ("Test call OK 2 min ago").
- **API and permissions:** `GET/PUT /testphone`, `POST /testphone/run`, runs and run detail,
  `POST /testphone/reset-lines`, `DELETE /testphone/lines`; `testphone.read` (admin, operator, viewer)
  and `testphone.manage` (admin, operator). Changes are audited.
- **Metrics:** `easyims_testphone_*`, served by `easyims-api` on loopback port 9171 (site setting
  `metrics.ports.test_phone`) and scraped by Prometheus as the `testphone` job; an "IMS: Test phone"
  Grafana dashboard.

## Options considered

1. Part of `easyims-agent` (root): rejected, root for no reason, and the agent does not talk to the HSS or the secret store.
2. A separate `easyims-probe` daemon: rejected, see above.
3. SIPp with IPsec in a container: rejected for the product (a container runtime the appliance does not have); it remains the lab's tool.
4. A carve-out in the P-CSCF for the probe's address: not needed (see IPsec); it would have meant a P-CSCF restart.
5. Implementing IPsec in the probe: out of scope; needs xfrm and root.
6. Using a third-party Milenage package: a small, specified function; the dependency and licence bookkeeping outweigh it.

## Consequences

- The route a customer's phone takes is checked every few minutes; failures name the step. It does
  not replace real phones: the radio, the bearer and IPsec SA set-up are not exercised.
- Each run registers and de-registers two lines (four Cx exchanges with the HSS) and bumps their SQNs.
  Nothing stays registered between runs.
- The upgrade changes the S-CSCF's fixed charging exemption by two numbers and Prometheus's job list
  by one. Both take effect at the next deploy of the IMS configuration; neither changes what a site
  does.
- Registration counts on the P-CSCF blip by two for a few seconds during a run.
- If the site sets Wi-Fi calling QoS to "cellular", or Rx is the only policy interface, per-call
  authorisation for a line with no packet-core session may fail; the amendment says what was seen.

## Amendment: live results on the dev host (2026-12-14)

- A REGISTER without Security-Client was accepted: IMS-AKA registration of both lines passed through the P-CSCF with no carve-out and no P-CSCF restart.
- Per-call Rx/N5 authorisation did not block the call, so no template change was needed.
- A full run (register twice, call, 50 of 50 RTP packets each way through rtpengine, BYE, de-register) takes about 3 seconds. With SMS on, the MESSAGE round trip passed too.
- The first run failed at `call_setup` with 477: the P-CSCF sends a request over `udp_mtu` (1300 bytes) by TCP to the contact port. The probe now also listens on TCP on each line port, as a phone does.
- Failure naming was seen on `call_setup` (the 477) and `provision` (an HSS delete timed out). Changing a line MSISDN deletes and re-creates it in pyHSS, and that delete timed out twice on the dev host; the run reports a `provision` failure and the next run with unchanged numbers recovers.
- The scheduler ran by itself, and the `easyims_testphone_*` metrics are served on the loopback port.

## Amendment: calls to real phones (2026-12-17)

Either test line can now call any phone on demand (owner item 12), from the Test phone page or
`POST /testphone/calls`, so a subscriber's calls and audio can be checked without a second handset.

- **Same lines, same core path.** The call uses line A or B as a normal originating UE: provision,
  REGISTER with IMS-AKA, INVITE to the P-CSCF, de-register at the end. Only one test runs at a time:
  a call refuses to start during a scheduled run and the other way round; a scheduled run that falls
  due during a call starts after it.
- **What a VoLTE/VoNR/Wi-Fi calling phone needs.** The INVITE carries the MMTel ICSI
  (P-Preferred-Service and Accept-Contact) and `Supported: 100rel`. Reliable 18x responses are
  answered with a PRACK in the early dialog (RFC 3262); a phone's UPDATE or re-INVITE is answered with
  an SDP answer. Preconditions are not offered: the P-CSCF removes them towards the phone and handles
  them itself, so the line does not need them. The SDP offer is AMR-WB and AMR, each in the
  bandwidth-efficient and octet-aligned formats, then PCMA, PCMU and telephone-event.
- **No EVS, no encoder at run time.** The tone (1 kHz, 0.4 s every second) is committed as AMR-WB and
  AMR storage files in every mode, made once with the Apache-2.0 VisualOn and OpenCORE libraries and
  checked by decoding (`internal/testphone/tones/gen_tones.py`). At run time the line only packs these
  frames into RTP (RFC 4867), at the highest mode the answer's mode-set allows (up to 12.65 and
  12.2 kbit/s), and follows CMR when the answer allows mode changes. G.711 is generated. EVS has no
  free encoder, so it is not offered; an EVS-only phone answers 488.
- **Measured, not assumed.** The line measures what the phone sends (RFC 3550 loss, interarrival
  jitter, first packet after the answer, longest gap, AMR speech and SID frames, CMR). It sends RTCP
  sender reports and reads the phone's receiver reports, for what reached the phone and the round trip.
  A phone that sends no RTCP leaves the far side unknown, and the step says so instead of passing a guess.
- **History, not health.** A call is stored in `testphone_runs` with `kind = 'call'` and its target
  and call summary (migration 00017). The status, Health card, metrics, 24-hour counts and scheduler
  count `self_test` rows only, so a busy or unanswered phone never turns the test phone red.
- **Privacy and permissions.** Placing or hanging up a call needs `testphone.manage`; each call is
  audited once (`testphone.call`, plus `testphone.call.hangup` when a user hangs up). The number called,
  who answered and the SIP messages (which carry the phone's instance ID) are shown only with
  `subscribers.read`.
- **Live updates.** The server publishes `update` on the `testphone` websocket topic whenever a call
  changes; the page refetches `GET /testphone/calls/current` and polls each second while a call is up.
- **Needs a live test.** Real phones on VoLTE, VoNR and Wi-Fi calling (PRACK, UPDATE, the tone being
  heard, RTCP), the originating test line's missing Rx/N5 session with a real terminating leg, numbers
  that are not subscribers (PSTN), and forwarding or voicemail being reported as such have only been
  tested against fake peers.
