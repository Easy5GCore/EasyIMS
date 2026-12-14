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

The decision record is [ADR-0037](../decisions/0037-test-phone.md).
