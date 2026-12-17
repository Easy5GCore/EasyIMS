# MMS guide: picture and group messages

This guide turns on MMS: picture, video and group messages from the phones' own messaging apps.
EasyIMS runs the MMSC, VectorCore MMSC with EasyIMS's patches, behind its own MMS phone gateway (MM1),
`easyims-mm1`. Notifications to recipients go through the built-in SMSC as SMS over IMS. The packet
core only has to carry the phones' HTTP traffic to the MM1 address. All settings are on the **MMS**
page of the GUI. The design is [ADR-0030](../decisions/0030-mms.md).

**Status (December 2026):** built; tested end to end in the dev lab with simulated phones: sending
from the `internet` data session, the notification as SMS over IMS, fetching, a group message (see
[What has been tested](#what-has-been-tested)). Real iPhones and Android phones are still to be
tested.

## Contents

- [How MMS works](#how-mms-works)
- [Before you start](#before-you-start)
- [Turn MMS on](#turn-mms-on)
- [How the sender is known](#how-the-sender-is-known)
- [The packet core: a route without NAT](#the-packet-core-a-route-without-nat)
- [Set up the phones](#set-up-the-phones)
- [Messages, privacy and backups](#messages-privacy-and-backups)
- [Send a test MMS](#send-a-test-mms)
- [What has been tested](#what-has-been-tested)
- [Troubleshooting](#troubleshooting)

## How MMS works

A picture message never travels inside SIP. The phone sends it over HTTP on its **data** session
(usually the `internet` APN), and the recipient fetches it the same way after an SMS tells it to.

```mermaid
sequenceDiagram
  autonumber
  participant A as Sender's phone
  participant F as easyims-mm1 (MMS phone gateway)
  participant M as MMSC
  participant S as SMSC
  participant B as Recipient's phone
  A->>F: HTTP POST /mms/<token>: m-send-req (data APN)
  F->>F: who is it? (token, fixed address or trusted header)<br/>are the recipients subscribers? limits
  F->>M: POST with X-MSISDN: +sender
  M-->>A: m-send-conf (OK, message id)
  M->>S: SMPP submit_sm: WAP Push to port 2948 (m-notification-ind)
  S->>B: SIP MESSAGE (SMS over IMS)
  B->>F: HTTP GET /mms/retrieve?id=…
  F->>M: GET
  M-->>B: m-retrieve-conf (the content)
  B->>F: m-notifyresp-ind (retrieved)
```

| Part | What it is | Listens on |
|---|---|---|
| `easyims-mm1` | EasyIMS's MMS phone gateway (MM1): identifies the sender, strips headers phones could forge, checks recipients and limits, logs every request | The MM1 address, port 8002 (phones); 127.0.0.1:9168 (status and metrics) |
| `vectorcore-mmsc` | The MMSC: stores messages, sends notifications, serves retrievals, expires messages | Loopback only: MM1 18002, API and metrics 8093, MM3 2026, MM4 2025, MM7 8007 |
| The built-in SMSC | Delivers the notification (a binary SMS) over IMS, with its store and forward | Loopback SMPP 2775 for the MMSC |

The MMSC's API has no authentication. It listens on loopback only, and the EasyIMS API, with its
permissions, is the only way to it.

## Before you start

- **SMS over IMS on the built-in SMSC.** The notification is an SMS. A phone that can't receive SMS
  over IMS can't receive MMS either.
- **The UE pool of the data APN declared** under **Network → Routes → UE pool routing** (EasyIMS
  routes the replies through the core) and listed under **Network → Firewall → UE pools**. MM1's
  firewall rule admits that list, like the P-CSCF's; an empty list admits any address, and the MMS
  page warns about it.
- **Subscribers with an MSISDN.** The front accepts senders and recipients from the subscriber
  list; it refreshes that list from the HSS every minute.

## Turn MMS on

On the **MMS** page, under **Settings**:

| Setting | Default | What it does |
|---|---|---|
| MMS | Off | Runs the MMSC and the front |
| Sender identity | Token | How the front knows the sender (below) |
| URL host | IP address | The MMSC URL phones get names the MM1 address, or `mms.<domain>` (only if the data APN's DNS resolves the IMS zone) |
| Largest message | 1024 KB | Bigger messages are refused with "content not accepted" |
| Messages per hour | 60 per subscriber | More are refused with a temporary error; the phone retries later |
| Most recipients | 20 | More are refused |
| Expiry, retention | 168 hours each | How long a message waits to be fetched; when it is deleted whatever the phone asked |
| Delivery reports | When the phone asks | Or also on every failure, or never |
| Include stored messages in full backups | Off | See [backups](#messages-privacy-and-backups) |
| APN/DNN | `internet` | The data network phones send MMS on; the requirements sheet and the phone settings use it |

The MM1 address is the P-CSCF's by default. Change it on **Network → Service addresses**, where the
change is confirmed or rolled back like the other service addresses.

**Deploy** writes the configuration and starts `vectorcore-mmsc` and `easyims-mm1`. Within a minute
EasyIMS creates the MMSC's SMPP account on the SMSC and its connection to it. **Status** shows the
SMPP link as bound once that is done.

## How the sender is known

Phones don't say who they are: an iPhone sends no usable `From`, and anything a phone sends can be
forged. The front removes every identity header a request carries, then sets its own from one of
three sources:

| Mode | How | Use when |
|---|---|---|
| **Token** (default) | Each subscriber gets a personal MMSC URL, `http://<MM1>:8002/mms/<token>`. The token is 26 random characters, stored only as a hash. It is shown once, when issued; issuing a new one stops the old one | Any core. Works with Open5GS as it is |
| **Fixed address** (`static_ip`) | Each subscriber's phone has a fixed address on the data APN, entered on the MMS page | The core gives fixed addresses (Open5GS: the subscriber's static IP) |
| **Trusted header** | A header (default `X-MSISDN`) set by a proxy or UPF that enriches headers, believed only from the listed addresses | Cores with header enrichment |

A message from a phone the front can't identify is refused with "sending address unresolved", and
so is a message to a number that isn't a subscriber (MMS to other networks needs MM4, not built).

## The packet core: a route without NAT

The **Packet core → Requirements** sheet has an **MMS** section. For Open5GS:

1. **Route the data pool to MM1.** If the UPF host's default route doesn't reach the IMS host, add a
   route on it:

   ```sh
   ip route add <MM1 address>/32 via <next hop toward the IMS host>
   ```

2. **No NAT toward MM1.** Open5GS's install guide masquerades the UE pools. Insert an exception
   before that rule, for each pool that carries MMS:

   ```sh
   iptables -t nat -I POSTROUTING -s 10.45.0.0/16 -d <MM1 address>/32 -j ACCEPT
   ```

   With NAT, MM1 sees the core's address: once the firewall's UE pools list is filled in, EasyIMS's
   firewall drops it (it isn't a UE pool), and the fixed-address mode can't work in any case.

3. **Replies:** declaring the pool under UE pool routing makes EasyIMS route the replies back through
   the core.

Open5GS has no header enrichment and no RADIUS accounting, so the trusted-header mode needs a proxy
of your own. EasyIMS never configures the core.

## Set up the phones

No carrier bundle brings MMS settings for a private PLMN: each phone needs them by hand or by
profile. **MMS → Phones** lists the subscribers. **Phone settings** shows a phone's values; in token
mode, **Issue new link** shows the complete URL once, with a QR code, the Android values and an
iPhone profile to download.

**Android** (Settings → Network → SIMs → Access point names; edit the data APN):

| Field | Value |
|---|---|
| APN | `internet` (the APN/DNN setting) |
| APN type | `default,supl,mms` |
| MMSC | The phone's MMSC URL, e.g. `http://192.0.2.10:8002/mms/<token>` |
| MMS proxy, MMS port | Blank |
| MCC, MNC | Your PLMN |

**iPhone:** Settings → Cellular → Cellular Data Network → MMS: APN, MMSC, MMS Max Message Size;
leave MMS Proxy blank. iOS shows these fields only where the carrier allows editing. The **iPhone
profile** (`.mobileconfig`) sets the data APN and the MMS keys. Apple doesn't document the MMS keys
in its profile schema, so check on the phone that the settings took; enter them by hand if not.

Group messages: Android sends group MMS by default (Messages → Settings → Group messages). iPhones
use MMS for groups with non-iMessage members when **MMS Messaging** and **Group Messaging** are on.

## Messages, privacy and backups

- **Messages** lists each message with its sender, recipients, size and state (waiting, delivered,
  expired, rejected). Its detail shows its history and each WAP Push SMS the MMSC handed the SMSC,
  with the SMSC's id to find it on the SMS page, where it is labelled "MMS notification".
- **Subjects and content are hidden.** Viewing them needs the `mms.content` permission, and every
  reveal is written to the audit log (without the content).
- `mms.read` shows the log, status and phones; `mms.manage` resends or deletes waiting messages,
  issues and revokes phones' links, and sends test messages.
- **Backups:** a full backup always holds the MMSC's database. The content store (subscribers'
  pictures) is left out unless **Include stored messages in full backups** is on. After restoring a
  backup without it, waiting messages can't be fetched.

## Send a test MMS

**MMS → Test** sends a message as a phone would, from any number to one or more subscribers (two or
more make a group message), with a text and an optional test picture. The result shows the MMSC's
answer and links to the message, where you can follow the notification.

## What has been tested

In the dev lab (2026-12-14), with two simulated phones: UERANSIM UEs with an `internet` and an
`ims` session each, and a SIPp IMS client with IPsec on each UE's `ims` session. EasyIMS had MMS
turned on from the MMS page's API; turning it on reloaded BIND and started the MMSC and the front,
and restarted no CSCF.

- **Sending:** the first phone posted an `m-send-req` (text and a PNG) to its token URL from its
  `internet` session and got `m-send-conf` OK. A sender header naming the other phone, added to
  the request, was removed: the front took the sender from the token. Sending over the `ims`
  session works the same way.
- **Notification:** the MMSC bound to the built-in SMSC as `mmsc` within a minute of the deployment
  and submitted the WAP Push in two segments. The second phone received both as SMS over IMS
  through the S-CSCF and P-CSCF (8-bit data, class 1, port 2948, concatenated), and they decode to an
  `m-notification-ind` with the subject, size and the MM1 Content-Location. The SMS page lists them
  as "MMS notification". A phone that registers later gets its waiting notifications.
- **Fetching:** the second phone fetched the Content-Location from its `internet` session and got
  the `m-retrieve-conf` with the text and the PNG intact. Its `m-notifyresp-ind` set the message to
  delivered, and the sender received an `m-delivery-ind` by WAP Push.
- **Group message:** To the second phone and Cc the first; both got the notification and fetched the
  message with the whole group listed (in token mode the fetching phone also sees its own number).
- **Refusals,** each an `m-send-conf` the phone shows: no token, a wrong token, a forged sender
  header without a token (sending address unresolved); a recipient that isn't a subscriber
  (address unresolved, with the number); 1100 KB against the 1024 KB limit (content not accepted).
  Not an MMS PDU: HTTP 415; other methods: 405.
- **The MMS page's actions** through the API: the test MMS, the audited content reveal, requeue,
  delete (refused for a delivered message), phones' links. Prometheus scrapes both daemons.

What the dev lab's packet core does differently from the recommended set-up: it masquerades the
`internet` pool toward the IMS host and routes it over its management link, so MM1 saw the core's
address, not the phone's. Token mode doesn't need the phone's address, so the tests passed, but
the fixed-address mode can't work that way, and once the firewall's UE pools list is filled in the
core's address is refused. The core needs the NAT exception and route of
[The packet core](#the-packet-core-a-route-without-nat).

Still to test with real phones: an iPhone with the profile and by hand, an Android phone with the
APN edits, sending and receiving one to one and in groups, PNG, JPEG and video, a phone that is off
when the message arrives.

## Troubleshooting

| Symptom | Where to look |
|---|---|
| The phone says it can't send | MMS → Status → recent requests: refused, and why (no token, unknown recipient, limit). No request at all: the route or NAT in the core, the firewall (is the pool declared?), the phone's MMSC URL |
| Sent, but the recipient gets nothing | The message's notifications: a failed SMPP submission means the MMSC isn't bound to the SMSC (Status). Submitted: find the notification on the SMS page; "no route" means the recipient has no SMS over IMS registration |
| The recipient is notified but can't download | The recipient's MMSC settings and its data APN's route to MM1; the message may have expired |
| Group replies go to one person | Android: group messaging off. iPhone: Group Messaging off |
| Status shows the SMPP link down | The SMSC must be running; EasyIMS re-creates the account and the link within a minute |
