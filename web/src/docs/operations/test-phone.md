---
title: Test phone
summary: The built-in synthetic phone pair that registers, calls, talks, hangs up and reports which step failed, on a schedule; and that calls a real phone on demand and measures the audio both ways.
order: 3.5
routes: [/testphone]
tags: [test phone, supplementary services, call forwarding, CFU, XCAP, Ut, simservs, History-Info, Diversion, supplementary services, call forwarding, CFU, XCAP, Ut, simservs, History-Info, Diversion, synthetic subscriber, probe, test call, call a phone, monitoring, health, AKA, Milenage, RTP, RTCP, jitter, packet loss, AMR-WB, PRACK, canary]
---

A VoLTE outage is usually noticed by a customer. The **Test phone** finds it first: two synthetic IMS lines, **A** and **B**, run inside EasyIMS and place a real call between themselves through the same P-CSCF, S-CSCF and media proxy a customer's phone uses, every few minutes. When a step fails it says which one.

## What a run does

1. **Test lines in the HSS.** The two lines are made in the HSS (pyHSS) the first time they are needed, with random keys. They are never created in the packet core.
2. **Register A and B.** Each line sends a REGISTER to the P-CSCF, answers the IMS-AKA challenge like a SIM would (Milenage, Digest AKAv1-MD5), and registers.
3. **Call set-up.** A calls B. The step passes when A hears ringing.
4. **Call answered.** B answers; A gets the 200 OK and sends the ACK.
5. **Audio A to B and B to A.** Each line sends 50 packets of G.711 A-law audio (one second) to the address the call negotiated, which is the media proxy (rtpengine). The steps pass when at least 10 packets arrive in each direction, so a media proxy that accepts a call but relays nothing is caught.
6. **Hang up.** A sends BYE and B answers.
7. **SMS from A to B** (only when you switch it on and the site has the built-in SMSC). A sends an SMS-SUBMIT to the SMSC inside a SIP MESSAGE; the run passes when B receives the SMS-DELIVER and acknowledges it.
8. **De-register.** Both lines remove their registrations.

Every step has its own time. A run takes about 6 to 10 seconds; nothing stays registered between runs.

## Reading a failure

The run list shows a red badge with the step that failed, such as **Failed: Call answered**. Open the run for the steps with their times and reasons, and for the SIP messages the two lines sent and received (digest responses are masked). Common causes:

| Failed step | Usually means |
|---|---|
| Test lines in the HSS | The HSS (pyHSS) is down or refuses the lines. |
| Register A / B | The P-CSCF, I-CSCF, S-CSCF or HSS is down; or the HSS holds other keys for the line (use **Reset the test lines**). |
| Call set-up | The S-CSCF or the TAS did not route the call, or B's registration was not found. |
| Call answered | The call rang but never completed: look at the SIP trace for the failing response. |
| Audio from A to B / B to A | The media proxy is not relaying: rtpengine is down, or the host firewall drops its UDP ports. |
| Hang up | A mid-dialog request was not routed. |
| SMS | The SMSC or the S-CSCF's SMS routing. |

Where the SIP trace was capturing during the run, the step links to the dialog there.

## Call a phone

The **Call a phone** section places a call from a test line to any phone, on demand, to check a subscriber's calls and audio without a second handset. It works while the schedule is off, and it needs the `testphone.manage` permission.

### Options

- **Who to call.** **Subscriber** searches the HSS by number, IMSI, ICCID, or a pasted IMPU such as `sip:+15550001234@ims.example` or `tel:+15550001234` (the search uses its number). The list shows whether each subscriber is IMS-registered now. **Number or URI** takes a number as a phone would dial it (digits, `*` and `#`, an optional leading `+`, spaces and dashes ignored) or a `sip:`, `sips:` or `tel:` URI. A number is sent as `sip:<number>@<IMS domain>`, the way the test lines call each other; a URI is sent as given.
- **Calling line.** A or B. Its number is the caller ID the phone shows.
- **Seconds connected** (5 to 600, 20 by default). The line hangs up after this.
- **Seconds to wait for the answer** (5 to 120, 45 by default). If nobody answers by then, the line cancels the call.

Emergency numbers (the ones set on the PSTN page) and `urn:service:sos` are refused, and so are the test lines' own numbers. Only one test runs at a time: **Call** is refused while the scheduled test runs, and **Run now** while a call is up; a scheduled run that falls due during a call starts after it.

### What the call does

1. **Test lines in the HSS** and **Register A** (or B), as in a scheduled run. Only the calling line registers.
2. **Call set-up.** The line sends the INVITE to the P-CSCF as a VoLTE phone does. It advertises the MMTel service and reliable provisional responses (100rel). The SDP offer lists AMR-WB, AMR, PCMA and PCMU. AMR-WB and AMR are each offered in both payload formats (bandwidth-efficient and octet-aligned), and DTMF events are offered as well. When the phone sends 183 Session Progress or 180 Ringing reliably, the line answers each with a PRACK. The step passes at the first 183 or 180, or at the answer itself when a phone answers without ringing.
3. **Call answered.** The phone answers with 200 OK and the line sends the ACK. The section shows who answered: the identity the network asserted (P-Asserted-Identity), the phone's software (User-Agent), and **forwarded** when the network says the call was diverted, for example to voicemail.
4. **Tone to the callee.** The line plays a beep every second: 1 kHz for 0.4 s, at a comfortable level. It uses the codec the phone chose. For AMR-WB and AMR it uses the phone's payload format and the highest rate the phone's mode-set allows, up to 12.65 kbit/s (AMR-WB) or 12.2 kbit/s (AMR). It follows the phone's codec mode requests (CMR) when the answer allows mode changes. The step reports how many packets were sent. When the phone sends RTCP reports, the step also reports what the phone received, lost, its jitter and the round trip. A phone that reports it received nothing fails the step.
5. **Audio from the callee.** The line measures what the phone sends, from the RTP sequence numbers and timestamps (RFC 3550): packets, packets lost, jitter, the first packet's time after the answer, and the longest gap. For AMR it also counts speech and silence (SID) frames. The step fails when nothing arrives.
6. **Hang up.** The line sends BYE when the time is up or you press **Hang up**. If the phone hangs up first, the line answers its BYE.
7. **De-register.**

If the phone changes the session mid-call (an UPDATE or re-INVITE with a new SDP offer), the line answers it and carries on. Preconditions are not needed: the P-CSCF removes them on the way to the phone and handles them itself.

### Live progress

While the call is up, the section shows it as it happens:

- each SIP message sent and received: the INVITE, 100 Trying, 183 or 180, PRACK, 200 OK, ACK, BYE;
- the call's state;
- the codec;
- the audio counters both ways, refreshed every second;
- a **Hang up** button.

A failed call shows the SIP code, the reason the network gave (its Reason header, often with a Q.850 cause) and a hint, such as "INVITE answered 486 Busy Here: the callee is busy" or "INVITE answered 480 Temporarily Unavailable: the callee is not registered (phone off, no IMS registration) or not reachable". A call nobody answers in time is cancelled and fails at **Call answered**.

### Reading the audio

| Measure | Tone to the callee | Audio from the callee |
|---|---|---|
| Packets | Sent by the line; received, from the phone's RTCP | Received by the line; sent, from the phone's RTCP |
| Loss and jitter | From the phone's RTCP reports | Measured by the line |
| First packet | | Time after the answer; "before the answer" means early media |
| Round trip | From the line's sender reports echoed by the phone | |

Many phones send no RTCP. Then what the phone received is not known; listen on the phone for the beep. A phone also sends few packets while its microphone hears silence, so low packet counts with SID frames are normal.

### Who sees what

Calls are kept in the **Runs** section with the scheduled runs. They are marked **Call to** with the number, and you can filter by **Self-tests** or **Calls to phones**. They follow the same retention. A call to a phone never changes the test phone's state, its Health card, its metrics or the 24-hour pass count: those describe the scheduled test of the IMS core only.

A call names a subscriber, and its SIP messages carry the phone's identity. So the number called, who answered and the SIP messages are shown only to users who also have `subscribers.read`; others see "Call to a phone". Every call is written to the [audit log](/docs/operations/audit) once, as `testphone.call` with the line, the number (masked to its last four digits) and the times; pressing **Hang up** adds `testphone.call.hangup`.

### Not supported

- **EVS.** EasyIMS has no EVS encoder. A phone that accepts only EVS refuses the call with 488 Not Acceptable Here. Phones on VoLTE, VoNR and Wi-Fi calling also accept AMR-WB.
- **Spoken announcements and video.** The line plays the beep and sends audio only.
- **Calls to the test lines.** A test line takes no calls: it is registered only while it runs a test, and a call that reaches it then is refused with 486 Busy Here.

## Supplementary services (forwarding)

The **Supplementary services** section answers "was this subscriber's call forward saved, and does the
network apply it?" in one click. Pick a subscriber (it needs `subscribers.read`, because it names a
real person's number).

**Show settings** only reads. It shows what the Ut (XCAP) server holds for the subscriber, rule by
rule (CFU, CFB, CFNRy, CFNRc, CFNL), and whether each rule is *in force*: the rule is on, holds a
number, the subscriber's forwarding service is on, and MMTel is on in this IMS. It also says who last
saved the document (a phone over XCAP, or EasyIMS), whether any phone has ever used Ut for this
subscriber, the last saved versions, and the result of a real XCAP GET sent from this host. A number
that is stored but not in force is the usual cause of "I set forwarding on the iPhone and it does
nothing": the phone saved the number but the forwarding service itself is off. If no phone has ever
used Ut, the handset's setting never reached EasyIMS. A refusal (HTTP 401 or 403) to the GET from this
host is normal: the Ut server serves only the subscriber's own registered phone, a Ut password or a
trusted subnet. Nothing is changed and nobody is called.

**Run test** needs `testphone.manage` and `subscribers.write`. Steps, in order:

| Step | Passes when |
|---|---|
| Read and keep the current settings | The subscriber's document is read and a copy is kept in the database (so even a restart of easyims-api still restores it). |
| Test lines in the HSS, Register A, Register B | As in the scheduled test. |
| Set forward-all (CFU) to test line B | CFU is on to line B's number and the forwarding service is on. |
| Setting stored (read back) | The stored document holds the forward; an XCAP GET to the Ut server is added as detail. |
| Call the subscriber from line A | The network took the INVITE (provisional answers are listed). If forwarding does not work, the subscriber's own phone rings until the ring time ends, then the call is cancelled. |
| Evidence of the diversion | Any one of: a `181 Call Is Being Forwarded` to line A; a `Diversion` header naming the subscriber; a `History-Info` entry with a diversion cause (302) on the INVITE line B received. |
| Call reached the forward target | Line B received the forwarded INVITE and answered. |
| Hang up, De-register | As in the scheduled test. |
| Restore the original settings | The original document is back (or, if there was none, the one the test made is removed). This step runs after a failure, a cancel and an unexpected error. |

The forward is set through EasyIMS's own store, the one the Ut server serves, and not by an XCAP
PUT: a phone's XCAP PUT must come from the subscriber's own registered address or carry the
subscriber's Ut password, which a test cannot have. The settings are therefore the same ones a
phone's PUT would change, but the PUT itself is not exercised. Everything after that, the call, is
real SIP through the P-CSCF, I-CSCF, S-CSCF and the TAS.

The test never overwrites a change made while it ran (a phone saved a different forward, or an
administrator edited the settings): it then fails the restore step, leaves the newer settings and
tells you. **Restore settings** (shown when a restore is outstanding) retries. CFB, CFNR, CFNRc and
call waiting are not tested: they need a busy, silent or unregistered subscriber, and the two test
lines cannot be caller, that subscriber and the forward target at once. Show settings still reports
those rules.
The run is kept in **Runs** (kind *Services tests*) with the SIP messages both lines saw and a link
to the SIP trace.

## Where it shows

- **Overview** and **Health** show it: the Overview's **Test phone** tile has the state, the runs that passed in 24 hours and when the last one finished; Health has a card: "Test call OK 2 min ago", or the failed step.
- **Prometheus** has `easyims_testphone_*` metrics (last result, per-step time and result, run counters, state), and the **Dashboards** page has a Test phone panel.
- Runs are kept for the number of days you set (14 by default).

## Settings

All of it is on the Test phone page. It is **off by default**.

- **Schedule** and **minutes between runs** (5 by default).
- **SMS check.**
- **Numbers of A and B.** The defaults are in country code 999, which the ITU keeps unassigned, so they cannot be a real subscriber's number. If you change them and charging is on, add the new numbers to the charging exempt list.
- **Source addresses.** The addresses the lines send from; the P-CSCF sees a phone there. The defaults are loopback addresses, which no real phone can use. The P-CSCF treats a REGISTER without IPsec as it does for a phone that does not set up IPsec, so the test lines need no IPsec.

## What the test lines are not

They are flagged **synthetic**: they are left out of the subscriber list, subscriber counts, subscriber backups, charging and usage reports. They never appear in the packet core, so they have no data session; the per-call QoS (Rx and N5) of the P-CSCF is therefore not exercised by them. Their keys are generated on the host, held in the HSS and EasyIMS's secret store, and are never shown or logged.

## Needs real phones

The scheduled test proves the IMS core, its media proxy and the SMSC. It does not prove the radio, the packet core's IMS bearer or a handset's behaviour. **Call a phone** reaches those from one side: it exercises the phone's terminating leg, including the phone's dedicated bearer and its QoS set-up, and the radio. The calling side is still a test line with no data session.
