---
title: Test phone
summary: The built-in synthetic phone pair that registers, calls, talks, hangs up and reports which step failed, on a schedule, with no real phone involved.
order: 3.5
routes: [/testphone]
tags: [test phone, synthetic subscriber, probe, test call, monitoring, health, AKA, Milenage, RTP, canary]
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

The test phone proves the IMS core, its media proxy and the SMSC. It does not prove the radio, the packet core's IMS bearer or a handset's behaviour; those still need a real phone.
