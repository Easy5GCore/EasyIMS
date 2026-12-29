---
title: Call records and usage reports
summary: Every call the IMS handled, with its result, access, carrier and timings; filters, CSV export, retention and usage reports per day, subscriber, caller and PSTN carrier.
order: 9
routes: [/calls]
tags: [CDR, call detail record, call records, usage, report, CSV, export, carrier, minutes, busy, no answer, cancelled, forwarded, voicemail, video, retention, acc]
---

The **Call records** page lists every call the IMS handled, newest first, and adds them up in usage reports. Unlike the [SIP trace](/docs/operations/call-trace), which records only while a trace session runs and forgets after a few days, call records are written for every call and kept for a year by default.

## Where the records come from

The S-CSCF writes an accounting row for each call, and EasyIMS adds a few facts to it: the caller's and the answering side's access network, whether the offer and answer carry video, the History-Info (forwarding, voicemail) and whether the call went through the PSTN gateway. The PSTN gateway also keeps its own call detail file, which names the carrier. easyims-api reads both every 20 seconds and builds one record per call, keyed by the call's SIP Call-ID.

A call appears when it is answered or has failed, and gets its end when the hang-up is seen. An answered call whose hang-up never arrives is closed after six hours without an end. Times have one-second resolution.

## Results

| Result | Meaning |
|---|---|
| Answered | The call was answered (200 OK). |
| Busy | 486 or 600: the called party was on another call. |
| No answer | 408: it rang and nobody answered in time. |
| Cancelled | 487: the caller hung up before the answer. |
| Declined | 603: the called party rejected the call. |
| Unreachable | 480: the called subscriber has no registered phone. |
| Failed | Anything else; the SIP code and reason say why. |

A call the HSS did not know is first refused with 604 and then sent to the PSTN gateway: the record shows the gateway's result, not the 604.

## Directions

On-net (between two subscribers), PSTN out and PSTN in (through the gateway and a carrier), PBX (reserved for linked PBXs) and Service (a short code the gateway answers, such as the `999` test number).

## Finding and exporting calls

Filter by number, dates, result, direction, access network (VoLTE, VoNR, VoWiFi, either side) and carrier. A row opens to show every field. The Access column shows the same VoLTE, VoNR and VoWiFi badges as the SIP trace, caller side then answering side, and the caller and called numbers show the phone model when it is known (see [Subscribers and the HSS](/docs/ims/subscribers-and-hss)). **Open SIP trace** appears while the trace still holds the call; **Charging record** appears when the call was charged (see [Charging](/docs/ims/charging)).

**Export CSV** downloads the calls matching the filter, at most 100,000, newest first. It needs `cdr.export`, and every download is written to the [audit log](/docs/operations/audit). Cells a spreadsheet would read as formulas are defused with a leading apostrophe.

## Usage reports

The **Usage reports** section adds up the calls started in a period: totals (calls, answered, talk time, video, forwarded, voicemail), calls per day, the ten top callers, each number's calls placed and received, and PSTN calls and minutes per carrier. Days are UTC days. The built-in test phone's calls are left out.

## Retention

Records are kept for 365 days by default (1 to 3,650). Older records are removed every hour and when the setting is saved; the setting has a version history. Changing it needs `system.write`.

> [!NOTE]
> Reading call records needs `cdr.read`, because they name callers and the numbers they called. See [Users, roles and tokens](/docs/operations/users-roles-and-tokens).

Under the caller and the called number the table shows the phone model, read from its last registration. It needs only `cdr.read`: the page gets the devices of the numbers shown, not the device list, which stays with `subscribers.read`.

## If no calls appear

Deploy the IMS configuration once after an upgrade, so the S-CSCF runs the configuration that writes the extras. **Collect now** reads the accounting immediately, and the Retention card shows when the collector last ran and why it could not.
