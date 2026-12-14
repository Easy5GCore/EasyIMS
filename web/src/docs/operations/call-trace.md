---
title: Call trace
summary: Capturing SIP (and optionally Diameter) from the CSCFs and the PSTN gateway, reading the ladder diagram, the explain panel, MO and MT tags, subscriber lookup, and exporting pcap.
order: 2
routes: [/trace, /trace/$id]
tags: [SIP trace, HEP, siptrace, ladder, sequence diagram, explain, MO, MT, originating, terminating, Call-ID, pcap, packet capture, Diameter, sngrep, Homer, retention]
---

The **SIP trace** page records the signalling of registrations, calls and messages as the IMS sees it, and draws each conversation as a ladder diagram with the components as columns. It is the first place to look when something fails, and it explains every message as you read it.

![The call trace pipeline](img/operations-trace-pipeline.svg "Sources mirror SIP to the HEP collector; the store groups messages into dialogs; the page draws and explains them")

## Concepts

### Why a built-in trace

A VoLTE call crosses several SIP hops inside one host (P-CSCF, I-CSCF, S-CSCF, the PSTN gateway) and the signalling between the phone and the P-CSCF is IPsec-encrypted. A packet capture on the network interface sees encrypted ESP on the phone side and nothing at all of the loopback hops unless you capture `lo` too. So EasyIMS asks the components themselves to copy every message they send and receive, already decrypted, to a collector.

### HEP

**HEP** (Homer Encapsulation Protocol) is the de-facto standard for this: each SIP message is wrapped with its original addresses, ports, protocol and timestamp, and a **capture id** naming the node that saw it. Kamailio produces it with its `siptrace` module and Asterisk with `res_hep_pjsip`. EasyIMS runs its own collector, so no Homer server is needed.

### Dialogs, MO and MT

A **dialog** is one SIP conversation, identified by its Call-ID: a REGISTER and its challenge, an INVITE with its provisional responses, ACK, BYE. In IMS terms the caller's side of a call is **mobile originating (MO)**, handled by the caller's P-CSCF and S-CSCF; the callee's side is **mobile terminating (MT)**. On one appliance both sides run through the same CSCFs, so in a call between two of your subscribers the S-CSCF handles the INVITE twice: once for the originating side and once for the terminating side.

## How EasyIMS does it

- **Capture ids.** P-CSCF 101, I-CSCF 102, S-CSCF 103, PSTN gateway 104, MMTel TAS 105.
- **The collector** runs inside `easyims-api` on `127.0.10.80:9060` (UDP) and accepts packets only from the host's own addresses.
- **Switching on and off without restarts.** Kamailio always starts with tracing off. Starting a trace switches `siptrace` on at runtime on the selected CSCFs (and the MMTel TAS, also a Kamailio), through their RPC interface; stopping switches it off. Nothing restarts and registered phones are not affected. While a trace runs, EasyIMS checks every 20 seconds and switches a CSCF back on if it restarted.
- **The PSTN gateway** can't be switched at runtime, so it always sends its HEP copies over loopback, and the collector simply drops them unless a trace is running with the gateway selected. Asterisk reports a guess for its own address; the collector corrects it from the trunk addresses so the gateway and carrier legs land in the right columns.
- **N5.** The P-CSCF also reports its N5 (HTTP) requests to the PCF, drawn between the P-CSCF and the PCF.
- **Secrets are masked before storage**: SIP `ck`, `ik`, `response`, `rspauth` and `auts` values, and Diameter authentication vectors.
- **Duplicates** (the same message seen twice within 200 ms) are dropped.
- **IPsec.** Messages are copied from inside the P-CSCF, so IPsec-protected SIP appears in clear. A raw packet capture, by contrast, sees only ESP on the protected ports.
- **Storage**: messages and dialogs are stored in the EasyIMS database and pruned every minute by age and count.

## Starting a trace

**Start tracing** opens a dialog:

| Option | What it does | Default |
|---|---|---|
| **Mirrored SIP** | `siptrace` on the selected nodes: **P-CSCF**, **I-CSCF**, **S-CSCF**, **PSTN GW**, **AS/TAS** | On, all nodes. PSTN GW and AS/TAS show an error if the gateway or MMTel is off |
| **Packet capture** | Captures SIP and Diameter (Cx, Rx, Sh, Ro) on chosen interfaces, downloadable as pcap. Suggested interfaces have an **IMS** badge | Off |
| **Only** | Everything; a user (number, IMSI or IMPU); an IP address; or one Call-ID | Everything |
| **For** | 15 minutes, 1 hour, 4 hours, 24 hours, or Until stopped | 15 minutes |

Packet capture is limited to 8 interfaces, 60 minutes and 64 MiB per capture file; captures restart for as long as the trace lasts, and the agent keeps the last five (listed under **Packet captures**). With capture only and no duration, the trace ends after an hour.

The status strip shows whether a trace is running and until when, `siptrace` per node, and the collector's counters (received, duplicates, dropped). **Stop tracing** keeps what was collected.

## Reading traces

### The list

Search by number, IMPU, IMSI, IP or Call-ID. Filter by kind (Call, Registration, Message, Subscription, Other, Diameter), by method (by default **Any method but OPTIONS**, which hides keepalives), and by outcome (Failed, No final response, Succeeded, or a specific code). Each row shows the time, kind, from, to, result, message count and duration. **Why?** opens a diagnosis of a failed dialog.

### The ladder

Open a dialog to see its ladder. Columns, left to right: **UE**, **P-CSCF**, **I-CSCF**, **S-CSCF**, **PSTN GW**, **Carrier**, **AS/TAS**, **SMSC**, **HSS**, **PCRF**, **PCF**, **OCS**, then unknown addresses and other phones.

- Roles come from the saved IMS site addresses and ports, and for Diameter from the Origin-Host.
- The PCF column carries the SCP's address (headed **PCF** with **via the SCP** under it, and named "PCF (via the SCP)" in each arrow's description): the P-CSCF reaches the PCF through the SCP, and a PCF behind NAT on the SCP's host sends its notifications from that address too.
- A phone is labelled UE1, UE2…, with its +MSISDN (or IMSI, or IP) underneath.
- The far side of the PSTN gateway is labelled with the carrier's name when the address matches one of its hosts.
- The party that sent the dialog-creating INVITE or MESSAGE is tagged **MO**; the party it reached is tagged **MT**. CSCFs are never tagged.
- Arrows are coloured by kind: registration, call setup, in-dialog, keepalive, messaging, subscription; responses by class, with an expected `401` challenge shown in amber (normal) rather than red. Diameter is dashed. Rows with errors have a red tint.
- Up to 2,000 messages are drawn. Arrow keys or `j`/`k` move between messages; Home and End jump to the ends.

The ladder and the message panel sit side by side with a draggable divider (they stack on narrow screens). **Path & logs** switches to the list of hops with the journal lines of every component involved, from 5 seconds before to 5 seconds after the dialog; **Only lines about this dialog** filters them.

### Subscriber lookup

The identities in each phone's messages (the REGISTER's To and username; P-Preferred-Identity, P-Asserted-Identity or From on outgoing calls; P-Called-Party-ID, To or the Request-URI on incoming ones) are looked up in the HSS. Hovering a UE column shows its IMSI, MSISDN and IMPU, or "Not found in the HSS: identity from the messages".

### The explain panel

Click a message, a column header, or any header, SDP line, Diameter AVP or log field in the message panel to see what it means. An explanation shows a severity (Success, Normal step, Routine, Worth a look, Problem), what it is, **What to check**, and facts such as transport and whether the message was IPsec-protected. Failed dialogs open **Why? Root cause and what to check** automatically.

The explanations are built into the web UI, so they work offline.

### Diameter

With packet capture on, Diameter conversations appear with kind **Diameter**, and on a SIP ladder the related Diameter messages (same user identity or UE address, within 3 seconds) are added: the UAR, MAR and SAR of a registration, the LIR of a call, the AAR of a call's QoS.

## Exporting

- **pcap** on a dialog rebuilds a capture file from the stored, masked messages (SIP as UDP or TCP, Diameter as TCP), for Wireshark or sngrep.
- Raw packet captures download from the **Packet captures** table.

## Retention

**Retention** sets **Keep at most (messages)** (default 100,000; 1,000 to 2,000,000) and **Keep for (hours)** (default 72; 1 to 720). **Delete everything** removes all stored messages; packet captures held by the agent are not affected.

## Permissions

| Action | Permission |
|---|---|
| View traces, flows, analyses, pcaps | `logs.read` |
| Start and stop tracing | `services.control` |
| Change retention, delete everything | `system.write` |

## Best practices

- **Narrow the trace** to one user or Call-ID when reproducing a problem on a busy system. It keeps the list readable and the store small.
- **Keep the default 15 minutes.** "Until stopped" mirrors every message indefinitely; retention still applies, but busy systems fill the store fast.
- **Select the PSTN gateway** whenever a PSTN call is involved, so both B2BUA legs and the carrier appear.
- **Turn on packet capture** for registration or QoS problems: the Cx, Rx and N5 exchanges explain most of them.
- **Compare with a short code.** A call to `*998` (echo) produces a clean, known-good ladder to compare a failing call against.
- **Treat exports as sensitive.** Secrets are masked, but traces still contain subscriber identities and numbers.

## See also

- [Troubleshooting](/docs/operations/troubleshooting): what to look for in the ladder, per symptom
- [Registration and security](/docs/ims/registration-and-security): what a normal registration looks like
- [Calls and media](/docs/ims/calls-and-media): what a normal call looks like
- [Logs](/docs/operations/logs)
