# ADR-0027: SMSC and SMS over IMS with VectorCore SMSC, pinned and patched

- **Status:** Proposed (2026-12-12). The open owner decisions are listed below. The build follows the recommended pick for each, with the choice configurable in the GUI where that is reasonable. Built (patches 0001–0017). Verified: the plan's tests T1–T12 on the dev VM (2026-12-12), MO and MT SMS in the dev lab's regression run (2026-12-13), and SMS over IMS on a real phone (2026-12-14, [working baseline](../../test/lab/vms/BASELINE-2026-12-13.md))
- **Date:** 2026-12-12
- **Deciders:** project owner, architect
- **Research** (local notes, not published): `16-smsc-sms-over-ims.md`, `12-reference-vm103.md` §3.5–3.6
- **Plan:** [phase-6b-smsc.md](../implementation/phase-6b-smsc.md)
- **Amends:** ADR-0022, its "SMS over IMS" row: EasyIMS now includes an SMSC; the external-SMSC setting stays as a mode.

## Context

Today EasyIMS only routes SIP MESSAGE to an external SMSC at `smsc.<domain>` (127.0.1.5:5060). Nothing listens there on VM 103 either. The owner asked for a full SMSC with SMS over IMS (roadmap Phase 6b).

Constraints:
- The appliance owns, builds and installs every component, with no Docker.
- Open5GS is integrated with, never controlled.
- Every setting is in the GUI.
- The research approach favours wrapping maintained software.

The research note compared the candidates the owner named, plus others. Its scores are out of 95.

| Candidate | SMS over IMS | Weighted score | Finding |
|---|---|---|---|
| **VectorCore SMSC** (Go, Apache-2.0) | Yes | **72** | The only open-source, licence-compatible SMSC with ISC SMS over IMS, RP/TP, store-and-forward, status reports, SMPP, REST and Prometheus. The owner's open5gs-nms ran it at 127.0.1.5:5060. It is young: one maintainer, no releases, defects the NMS patched live |
| Own Go IP-SM-GW | Yes (to build) | 65 | Best fit, but 4–6 weeks of new protocol code before it reaches VectorCore's level |
| osmo-msc SMSC | **No** | 44 | A good SMS-over-SGs gateway. Needs osmo-hlr as a second subscriber database. Weak store-and-forward and fake delivery reports |
| Kamailio `smsops` SMSC (docker_open5gs) | Partly | 33 | A demo. Ubuntu 6.0.5's `smsops` rejects UCS-2 over 35 characters and can't build RP-ERROR or status reports |
| Open5GS | — | not an SMSC | It has no SMSF and refuses SMS over NAS. Its MME has an SGsAP client only, with no SGd |
| Jasmin, Kannel, RestComm, Omnitouch, Ella | No / closed / BUSL | — | Not candidates |

Evidence (commits, files, a local build and run of VectorCore `55bb8b1`) is in note 16, F3–F4.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **A. VectorCore SMSC, pinned, built by EasyIMS with an EasyIMS patch set** | It already does what the IMS needs. Proven against this script lineage by the owner's NMS. Static Go binary. REST, OpenAPI and metrics give the GUI what it needs. Apache-2.0 allows a fork if upstream stops | One-person upstream with no releases. We carry about ten patches. Its API has no authentication. SQLite is a second database engine on the host |
| B. Own Go IP-SM-GW | Full control; one code base and style | Weeks of new SIP, RP/TP and SMPP code to prove; no field history |
| C. Kamailio SMSC on `smsops` | Same stack as the CSCFs; module in the archive | The script is a rewrite. `smsops` must come from master (unreleased). No API, no metrics, no SMPP |
| D. osmo-msc as the SMSC | Mature; SGs | No SMS over IMS at all |

## Decision

**Option A.** EasyIMS runs VectorCore SMSC as its SMSC and IP-SM-GW. It is pinned to `55bb8b1`, vendored as source, patched, built with the EasyIMS binaries, and managed entirely from the EasyIMS GUI. VectorCore's own web UI is never exposed.

1. **Build and install.**
   - The source (no binaries, no `node_modules`, the committed `web/dist` kept for its embed) is vendored at `packaging/vectorcore-smsc/upstream` by `vendor-upstream.sh <commit>`, which records the pin in `UPSTREAM`.
   - The patches live in `packaging/vectorcore-smsc/patches/`.
   - `make smsc` applies them and builds a static binary (`CGO_ENABLED=0`, modules checked against `go.sum`) into the dist.
   - `install.sh` installs it as `/usr/lib/easyims/bin/vectorcore-smsc` and creates the `vectorcore-smsc` system user. Nothing is downloaded at install time.
2. **The patch set.** Each patch states its reason.
   - 0001–0007 are the open5gs-nms fixes:
     - keep the S-CSCF's Via port;
     - end on ISC transaction timeout;
     - dispatch off the SMPP read loop;
     - send `submit_sm` towards an upstream SMSC;
     - unpacked GSM-7 on SMPP, in both directions.
   - 0008 is new: a registration (third-party REGISTER) or an RP-SMMA wakes that subscriber's waiting messages at once.
   - 0009 is new: `POST /api/v1/messages/queue/{id}/retry` and `GET /api/v1/registrations`.
   - 0010 is new: a retention sweep deletes finished messages, text included, after `retention`.
   - 0011 is new: `-check` validates the config without starting, for the config engine's validator.
   - 0012 is new: every SMS MESSAGE is answered with 202 (Accepted), as TS 24.341 5.3.3.4.1 requires of an IP-SM-GW.
   - 0013 is new: `smsc_delivery_reports_total` counts the delivery reports; upstream registered it but never counted.
   - 0014 (added later): tel URIs (RFC 3966) are kept as they are; the vendored SIP library wrote `tel:+1555…` back as `sip:tel:1555…`, so responses to a MESSAGE for a tel URI carried a different To.
   - 0015 (added later): a failed SIP delivery records why (`sip_response:<code> <reason>`, `sip_timeout`, `sip_error`) instead of `route_lookup`.
   - 0016 and 0017 (added later, [ADR-0031](0031-charging-ocs.md)): online charging of MO SMS over Ro (Immediate Event Charging), and its charging records.
3. **Runtime.**
   - Unit `vectorcore-smsc.service`, rendered with hardening and `StateDirectory=vectorcore-smsc` (SQLite at `/var/lib/vectorcore-smsc/smsc.db`). Config `/etc/vectorcore-smsc/smsc.yaml`, rendered from the IMS site's `smsc` section. Config-engine component `smsc` (validator `yaml`, apply `restart`), with version history and Advanced mode like the other components.
   - **Addresses:**
     - SIP/ISC: `smsc.<domain>` = 127.0.1.5:5060, UDP.
     - REST and metrics: 127.0.0.1:8092. It has no authentication, so it is loopback only and the EasyIMS API proxies it.
     - SMPP server: 127.0.0.1:2775.
     - Diameter: 127.0.1.5:3868. It can't be turned off, so it is bound to loopback with no peers.
   - All four are service-address slots. External SMPP access is a later step (decision 6).
4. **IMS routing.**
   - The S-CSCF relays to the SMSC every MESSAGE that the SMSC did not send itself, judged by source address rather than the From user. This closes the spoofing gap in note 16 F2.
   - The SMSC's MT MESSAGEs (From `smsc`, PAI `sip:smsc@smsc.<domain>`) take the normal terminating path.
   - The iFC template keeps the third-party REGISTER to `smsc.<domain>` (it fills the SMSC's registration cache) and the originating-MESSAGE iFC, which is used in external-SMSC mode.
   - The UE's delivery report is addressed to the PAI, so it reaches the SMSC through the same relay.
5. **Numbers.**
   - Destinations are normalised with the PSTN numbering plan's country code and national length (ADR-0025).
   - An on-net destination is one with an SMS registration, which makes MT delivery possible.
   - The rest wait, then expire; off-net routing is decision 5.
6. **EasyIMS API and GUI** (`/api/v1/sms`, page "SMS"):
   - Status and settings, saved into the site and deployed with it.
   - The message log, filtered by number, state and time. **Text is hidden by default.** Revealing one message's text needs the new permission `sms.content` (admin only) and writes an `sms.content.reveal` audit entry.
   - The queue, with retry and cancel (`sms.manage`), and delivery reports.
   - SMS registrations.
   - **Send test SMS** (`sms.manage`): EasyIMS binds to the SMSC's SMPP server as its own ESME (`easyims`, password in the secret store) and sends `submit_sm`.
   - New permission `sms.read` (operator and viewer).
   - A health card, a Grafana "SMS" dashboard built from the `smsc_*` metrics, and in-app docs.
7. **Call trace.** The S-CSCF already mirrors both ISC legs, so MESSAGE flows show an SMSC column. EasyIMS adds:
   - a Go decoder for `application/vnd.3gpp.sms` (RP type and reference, addresses, causes; TPDU type, MR, OA/DA, PID, DCS, SRR, status, user-data length and UDH);
   - explanation entries for the fields, the 200/202 then RP-ACK pattern, and the MESSAGE responses.
   - Text is masked in the decoded view unless the viewer holds `sms.content`.

## Owner decisions (each built to the recommended pick)

1. **SMSC software:** A, VectorCore pinned and patched *(recommended, built)*; B, own Go IP-SM-GW; C, Kamailio `smsops`.
2. **SMS on by default for new sites:** on, built-in *(recommended; like the PSTN gateway's short codes)*, or off. The site setting offers off, built-in and external.
3. **Message text:** hidden by default and revealed only with `sms.content` plus an audit entry; finished messages kept for 30 days *(recommended; `retention` is configurable, 0 keeps them)*. The alternative is metadata only, never storing text, which VectorCore can't do without a larger patch.
4. **SMS for LTE UEs that don't use SMS over IP:** not in this phase *(recommended)*. Docs tell operators to enable SMS over IP on UEs and to make Open5GS subscribers packet-only. The alternative is an optional osmo-msc + osmo-hlr SGs module bridged to VectorCore over SMPP, as the NMS did (a later phase, ADR to follow).
5. **Off-net SMS to US carriers:** a later phase *(recommended)*. It needs a per-carrier REST or SMPP connector with MSISDN↔DID rewriting, and 10DLC registration by the operator. The alternative is VectorCore's SIP SIMPLE peers now; only VoIP.ms supports that.
6. **External SMPP clients (ESMEs):** loopback only for now *(recommended)*. The later alternative is a service-address slot plus per-account allowed IPs feeding the firewall.
7. **SC address** (RP-OA of MT messages, status reports): `+<country code>5550000000` by default, e.g. `+15550000000` *(recommended; editable)*. Operators should put the same number in their SIMs' SMSP.
8. **Where the binary is built:** with the EasyIMS binaries in `make dist` *(recommended: a static Go binary has no ABI tie to the host)*. The alternative is building on the target at install, which needs a Go toolchain and the module cache there.

5G SMS over NAS has no decision to make: Open5GS has no SMSF, so NR UEs get SMS only over IMS.

## Consequences

- SMS over IMS between subscribers, store-and-forward with immediate delivery on registration, delivery and status reports, and a test tool all come from software the owner has already run, with EasyIMS adding the GUI around it.
- **We maintain a patch set on a one-person project.** Re-pinning means re-running the patches and the SMS tests. If upstream stalls or diverges, Apache-2.0 lets us fork. The codec and forwarder are self-contained enough that option B could start from them.
- **A second database engine (SQLite).** It is only VectorCore's file, so backups must include `/var/lib/vectorcore-smsc`. VectorCore can't use MariaDB.
- **The REST API is unauthenticated.** It must stay on loopback, the firewall must never open port 8092, and EasyIMS is its only client.
- SMPP passwords (VectorCore's accounts, including EasyIMS's own) are stored in VectorCore's SQLite in clear text. EasyIMS keeps its copy in the secret store and never shows it.
- The submit report (RP-ACK) means "accepted by the SMSC", not "delivered", as in VectorCore's design. A sender learns about delivery only through a status report when it asked for one.
- **Registration state:**
  - Expiry and network-initiated de-registration don't reach the SMSC. Kamailio sends no third-party de-REGISTER for them, and VectorCore doesn't subscribe to reg-event.
  - A stale entry makes one MT attempt fail. The message is then retried on the timer schedule (30 s, 5 min, 30 min, then hourly) until the UE registers again, which delivers it at once (patch 0008).
- Unknown destinations wait until `max_queue_lifetime`, by default 7 days, and then expire. The log shows the reason.
- **Revisit if:**
  - upstream releases versions, or changes ownership or licence;
  - the patch set grows past a size we can carry;
  - the owner wants SGs or off-net SMS (decisions 4 and 5);
  - Open5GS gains an SMSF.
