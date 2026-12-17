---
title: MMS (picture and group messages)
summary: How phones send and fetch picture and group messages through the MMSC EasyIMS runs, how the MMS phone gateway (MM1) knows who sends, and what phones and the packet core need.
order: 18
routes: [/mms]
settings: ["yaml:mm1.*", "yaml:mm3.*", "yaml:mm4.*", "yaml:mm7.*", "yaml:store.*", "yaml:adapt.*", "yaml:billing.*", "yaml:identity.*", "yaml:limits.*", "yaml:upstream"]
tags: [mms, mmsc, mm1, picture message, group message, wap push, m-send-req, m-notification-ind, m-retrieve-conf, apn, mobileconfig, vectorcore, ts 23.140, oma mms]
---

MMS carries pictures, video, longer text and group conversations between phones. Stock iPhones and
Android phones use it whenever iMessage or RCS can't, and every group thread with an Android member
is MMS. EasyIMS runs an MMSC on the IMS host and an **MMS** page to follow messages and set up phones.

## Concepts

### Three steps, two networks

MMS (OMA MMS, 3GPP TS 23.140) is not carried in SIP. A message takes three steps:

1. **Send.** The sender's phone posts the message, an `m-send-req`, over HTTP on its **data** APN
   (normally `internet`) to the MMSC URL in its settings. This interface is called **MM1**. The
   MMSC answers `m-send-conf`, and the phone shows the message as sent.
2. **Notify.** The MMSC stores the message and sends each recipient an `m-notification-ind`: a short
   binary SMS, a WAP Push to application port 2948. On a VoLTE network that SMS travels as SMS over
   IMS.
3. **Fetch.** The recipient's phone reads the URL in the notification and fetches the message
   (`m-retrieve-conf`) over its own data APN, then confirms it (`m-notifyresp-ind`).

So MMS needs both a working data session to the MMSC and working SMS over IMS to the recipient.

### Phones don't authenticate

Nothing in MM1 proves who the sender is. Phones put their own number in `From`, or nothing at all
(iPhones send an "insert my address" token). An operator's MMSC normally learns the sender from the
packet core (a header added by a proxy, or the phone's address). EasyIMS supports three ways, see
[Who sends](#who-sends).

## How EasyIMS does it

### The parts

| Part | What it is |
|---|---|
| `vectorcore-mmsc` | **VectorCore MMSC** (Apache-2.0), pinned to one version and patched by EasyIMS (group MMS to every recipient, a trusted sender header, fixes for real phones, a pure-Go SQLite build). It stores messages in SQLite and their content in a file store under `/var/lib/vectorcore-mmsc`. Everything it listens on is on `127.0.0.1`. |
| `easyims-mm1` | EasyIMS's **MMS phone gateway (MM1)**: the only part phones reach. It works out the sender, removes any sender header the phone sent, checks recipients and limits, and hands the message to the MMSC. |
| The built-in SMSC | Carries the notifications. The MMSC binds to it over SMPP (account `mmsc`, password in the secret store) and the SMSC delivers each WAP Push as SMS over IMS. |

The MMS phone gateway (MM1) listens on the **MM1 address** (default: the P-CSCF address, port 8002). EasyIMS's
firewall admits the sources in **Network → Firewall → UE pools**, like the P-CSCF's rule; an empty
list admits any address, so fill it in. Once MMS is deployed, the address changes on
**Network → Service addresses**, where the change is confirmed or rolled back like the others.

The front refuses, with an `m-send-conf` the phone understands:

- a message whose sender it can't identify (`sending-address-unresolved`);
- a recipient that is not a subscriber with an MSISDN, or an e-mail address (also
  `sending-address-unresolved`);
- more recipients than allowed (`service-denied`), a sender over its hourly limit (a transient
  failure, so the phone retries later), or a message over the size limit (`content-not-accepted`).

EasyIMS keeps the front's list of subscribers in step with the HSS every minute, and checks the
MMSC's SMPP link to the SMSC at the same time.

### Who sends

| Mode | How the sender is known | What phones need |
|---|---|---|
| **Personal link (token)**, default | Each subscriber's MMSC URL ends with a secret token: `http://<MM1 address>:8002/mms/<token>`. | Its own URL, from the MMS page. |
| **Fixed address** (`static_ip`) | The phone's address on the data APN, which must be fixed per subscriber in the core. | The common URL. |
| **Header from a trusted proxy** (`trusted_header`) | A proxy or UPF in front of EasyIMS adds the number in a header (default `X-MSISDN`), believed only from the listed addresses. | The common URL. |

Tokens are stored hashed: EasyIMS shows a link once, when it is issued. Issuing a new link replaces
the old one at once. Fetching a message needs no token: the notification's URL names the message by a
random identifier. So in token mode a fetched group message lists the phone's own number among the
members; the fixed-address and trusted-header modes leave it out.

### Privacy

The message log shows numbers, sizes and states, never subjects or content. Users with the
`mms.content` permission can open a message's subject and content; each reveal is written to the
audit log, without the content. Full backups leave the content store out unless **Back up message
content** is on.

## Setting up phones

No carrier bundle brings MMS settings for a private PLMN: each phone needs them by hand or by
profile. **MMS → Phones → Phone settings** shows a subscriber's values, a QR code of the URL and an
iPhone profile.

### Android

Edit the data APN (the one named in **Data APN**, normally `internet`):

| Field | Value |
|---|---|
| APN | the data APN, e.g. `internet` |
| APN type | `default,supl,mms` |
| MMSC | the subscriber's MMSC URL |
| MMS proxy | blank |
| MMS port | blank |
| MCC / MNC | the network's, e.g. `001` / `01` |

### iPhone

Download the profile from **Phone settings** and install it, or enter the values under
**Settings → Cellular → Cellular Data Network → MMS** where the network lets you edit them. The
profile sets the data APN with the MMSC URL.

> [!NOTE]
> The profile's MMS keys are not in Apple's published schema. They are known to work on real
> iPhones, but check that the MMS fields took; if not, enter them by hand.

## What the packet core must do

EasyIMS never changes the core. The **Packet core** page lists, with snippets for Open5GS:

- the data APN's pool must reach the MM1 address **without address translation**: the front and the
  firewall need the phone's own address. Open5GS installs masquerade the UE pools toward the internet,
  so add an exception for the MM1 address before that rule;
- the pool must be declared in EasyIMS under **Network → Routes → UE pool routing**, which routes
  the replies back through the core, and listed under **Network → Firewall → UE pools**, which lets
  it reach MM1 (and only it, once the list is filled in);
- SMS over IMS must work for the recipients, since notifications are SMS.

## The MMS page

### Overview

The MMSC's state and version, messages waiting to be fetched, delivered and failed, and the SMPP link
that carries notifications. Below, the MMS phone gateway's counters since it started (sent, refused, failed,
fetched), its last error reaching the MMSC, the number of subscribers it knows, and its newest
requests: address, request type, sender and how it was identified, and the result with the reason
for a refusal. Personal links are never shown.

### Messages

The newest 200 messages with filters by number and state. **Waiting** messages are stored and their
recipients notified; **Fetching** means a phone downloaded it and has not confirmed yet. Opening a
message shows its recipients (Cc, and a count of hidden Bcc), its history, and the WAP Push SMS sent
for it, with the SMSC's message id. With `mms.manage`, a waiting message can be notified again or
deleted.

### Phones

Every subscriber with an MSISDN: whether a personal link was issued (its first characters, when and
by whom), the fixed address in `static_ip` mode, when the phone last used MM1 and from where, and how
many messages it sent and had refused. **Phone settings** shows the values above; with `mms.manage`
it issues or revokes a link, or sets the fixed address.

### Send a test MMS

Sends a message from any number to one or more subscribers (two or more make a group message), with
an optional test picture. EasyIMS hands it to the MMSC as a phone would; follow it in **Messages** and
the notification on the **SMS** page, where it shows as "MMS notification".

### Settings

| Setting | Default | Meaning |
|---|---|---|
| MMS | off | Runs the MMSC and the MMS phone gateway (MM1). Needs SMS over IMS on the built-in SMSC. |
| MM1 address and port | P-CSCF address, 8002 | Where phones reach MM1; part of the MMSC URL. |
| The MMSC URL names | the address | The address, or `mms.<domain>` (the data APN's DNS must then resolve the IMS zone). |
| Data APN | `internet` | The APN phones use for MMS; used in phone settings and the core requirements. |
| Who sends | personal link | See [Who sends](#who-sends); trusted proxies and the header for the proxy mode. |
| Largest message | 1024 KB | Larger messages are refused; phones are told this size. |
| Messages per hour per sender | 60 | Over it the front answers with a transient failure. |
| Recipients per message | 20 | Over it the message is refused. |
| Expiry | 168 hours | How long a message waits to be fetched when the phone set no expiry. |
| Delete after | 168 hours | Messages are deleted after this, whatever their expiry. |
| Delivery reports | when the phone asks | Reports to the sender that a message was fetched. |
| Back up message content | off | Includes the content store in full backups. |
| Local ports | 18002, 8093, 9168, MM3 2026, MM4 2025, MM7 8007 | All on `127.0.0.1`; MM3, MM4 and MM7 are not used yet. |

### Permissions

| Permission | Allows |
|---|---|
| `mms.read` | The overview, the message log without content, phones and their settings without tokens. |
| `mms.manage` | Notifying again and deleting waiting messages, issuing and revoking links, fixed addresses, test messages. |
| `mms.content` | Subjects and content of messages (audited). |
| `config.write` | Changing the settings and deploying. |

## Best practices

- Keep the **personal link** mode unless the core can give fixed addresses or a trusted header: it
  needs nothing from the core beyond the route.
- Test SMS over IMS first. A message that shows as sent but never arrives usually means the
  notification SMS did not reach the recipient: check the SMS page.
- A phone that shows "sending failed" at once usually can't reach MM1: check the route from its pool,
  the NAT exception, and that the pool is declared.
- Revoke a lost phone's link; issue a new one after a phone is replaced.

## See also

- [SMS over IMS](/docs/ims/sms-over-ims)
- [Packet core integration](/docs/ims/packet-core-integration)
- [Service addresses](/docs/network/service-addresses)
- [Backup and restore](/docs/operations/backup-and-restore)
