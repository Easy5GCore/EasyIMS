# Test phone

The built-in test phone places a real call through your IMS every few minutes and tells you which
step failed. It is two synthetic subscribers, **A** and **B**, run by EasyIMS itself; no handset,
SIM or radio is involved. This guide covers switching it on, reading its results, and what it does
and does not prove. The same text is in the GUI under **Operations → Test phone**.

## What it checks

Each run, in order:

| Step | Passes when |
|---|---|
| Test lines in the HSS | Lines A and B exist in the HSS (they are made on the first run). |
| Register A, Register B | The P-CSCF, I-CSCF, S-CSCF and HSS accept an IMS-AKA registration from each line. |
| Call set-up | A calls B and hears ringing: the S-CSCF found B's registration and the call reached B. |
| Call answered | B answers, A gets the 200 OK and sends the ACK. |
| Audio A to B, B to A | At least 10 of 50 RTP packets arrive each way through the media proxy (rtpengine). |
| Hang up | A's BYE reaches B and is answered. |
| SMS from A to B | Optional. B receives the SMS the SMSC delivered. Needs the built-in SMSC. |
| De-register | Both lines remove their registrations. |

A run takes 6 to 10 seconds. Nothing stays registered between runs.

## Switching it on

1. Open **Test phone** in the navigation (permission `testphone.manage`).
2. Switch **Run the test call on a schedule** on, set the interval (5 minutes by default) and
   **Save**. Press **Run now** to see the first result at once.
3. The first run creates the two lines in the HSS with random keys. The keys are held in the HSS and
   in EasyIMS's secret store; nothing shows or logs them.

It is off by default, and upgrading never switches it on.

## Numbers and addresses

- The default numbers are `99900000001` and `99900000002`: country code 999 is unassigned, so no
  customer can have them. If you choose other numbers, keep them out of your numbering plan. When
  online charging is on, add the new numbers to the **exempt numbers** on the Charging page; the
  defaults are exempt already.
- The lines send from `127.77.0.1` and `127.77.0.2`, addresses on this host that no real phone can
  use. Change them only if you must; they must be IPv4 addresses this host can send from.

## Reading results

- **Overview** and **Health** show "Test call OK 2 min ago", or the step that failed.
- The **Test phone** page lists runs; open one for each step's time and reason and the SIP messages
  both lines sent and received (digest responses are masked). Where the SIP trace was capturing the
  dialog, the step links to it.
- **Dashboards → IMS: Test phone** has the last result, the time since the last passing call and
  each step's time. Prometheus metrics are `easyims_testphone_*`.

## What the test lines are not

They are flagged synthetic. They are left out of the subscriber list, counts, subscriber backups,
charging and usage reports, and they exist only in the HSS, never in the packet core. They register
without IPsec (the P-CSCF accepts that, as it does for phones that do not set up IPsec) and have no
data session, so a run does not prove IPsec SA set-up, the packet core's IMS bearer, per-call QoS
(Rx or N5) or the radio. Test those with a real phone.

## Supplementary services (forwarding)

The **Supplementary services** tab answers "was this subscriber's call forward saved, and does the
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

## When keys and HSS disagree

If **Register** fails with "the HSS holds a different key for this line", the HSS and EasyIMS have
drifted (for example the HSS was restored from an old backup). Press **Reset the test lines**: both
lines and their keys are deleted and the next run makes new ones. **Switch off and remove the
lines** does the same and turns the schedule off.

## API

| Call | Permission |
|---|---|
| `GET /api/v1/testphone` | `testphone.read` |
| `PUT /api/v1/testphone` | `testphone.manage` |
| `POST /api/v1/testphone/run` | `testphone.manage` |
| `GET /api/v1/testphone/runs`, `GET /api/v1/testphone/runs/{id}` | `testphone.read` |
| `POST /api/v1/testphone/reset-lines`, `DELETE /api/v1/testphone/lines` | `testphone.manage` |
| `GET /api/v1/testphone/forwarding/{imsi}`, `GET /api/v1/testphone/services-test` | `testphone.read` and `subscribers.read` |
| `POST /api/v1/testphone/services-test`, `POST /api/v1/testphone/services-test/restore` | `testphone.manage` and `subscribers.write` |
| `POST /api/v1/testphone/services-test/{id}/cancel` | `testphone.manage` |
