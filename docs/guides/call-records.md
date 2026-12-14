# Call records and usage reports guide

This guide shows how to see every call the IMS handled, export the list, and read usage reports.
Everything is on the **Call records** page of the GUI. The design is
[ADR-0036](../decisions/0036-call-records.md).

## What is recorded

One record per call: when it started, was answered and ended, the setup time, the talk time, the
calling and called numbers, whether it was between subscribers or through the PSTN gateway (and
which carrier), each side's access (VoLTE, VoNR or VoWiFi), the result and SIP code, a forwarded-to
number, voicemail and video. A call appears when it is answered or has failed, and gets its end
when the hang-up is seen.

Results:

| Result | Meaning |
|---|---|
| Answered | 200 OK |
| Busy | 486 or 600 |
| No answer | 408: rang, nobody answered in time |
| Cancelled | 487: the caller hung up first |
| Declined | 603: the called party rejected it |
| Unreachable | 480: the called subscriber has no registered phone |
| Failed | anything else (the SIP code says what) |

The records come from the S-CSCF's own accounting, so they are written whether or not a SIP trace
session is running. They are kept for 365 days by default (**Retention** card on the page; the CSV
export is the way to keep them longer). Calls made before the feature was installed are not
recorded.

## Finding calls

On **Call records, Records**: filter by number (part of the calling, called or forwarded-to
number), date range (inclusive), result, direction (between subscribers, PSTN out, PSTN in, PBX,
service), access network (either side) and carrier. Click a row for every field. **Open SIP trace**
appears while the SIP trace still holds the call (it records only during a trace session, and keeps
a few days); **Charging record** appears for a charged call.

**Export CSV** downloads the calls matching the filter, newest first, at most 100,000. It needs the
`cdr.export` permission and every download is audited. A cell that a spreadsheet would read as a
formula is quoted with a leading apostrophe.

## Usage reports

**Usage reports** adds up the calls started in a period (the last 7, 30 or 90 days, or dates you
choose; days are UTC days): totals (calls, answered, talk time, video, forwarded, voicemail), calls
per day as a chart, the ten top callers, each number's calls placed and received, and PSTN calls and
minutes per carrier. The built-in test phone's calls are left out.

## PSTN carrier

The PSTN gateway always keeps its own call detail file for this purpose. The **PSTN, Call detail
records** setting is unchanged: it only controls Asterisk's separate CSV file.

## Permissions

| Permission | Allows | Built-in roles |
|---|---|---|
| `cdr.read` | the list, a record and the usage reports | admin, operator, viewer |
| `cdr.export` | the CSV download | admin, operator |
| `system.write` | changing the retention | admin |

## If no calls appear

- The S-CSCF has to run the configuration that writes the accounting extras: deploy the IMS
  configuration once after an upgrade.
- **Collect now** reads the accounting immediately. The retention card shows when the collector
  last ran and why it could not.
- A call between two phones is recorded when it is answered or fails, so a call still ringing is
  not listed yet.
