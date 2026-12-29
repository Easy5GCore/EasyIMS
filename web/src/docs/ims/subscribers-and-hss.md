---
title: Subscribers and the HSS
summary: What the HSS stores for a subscriber, how identities and SIM keys are handled, and every field of the Subscribers pages.
order: 5
routes: [/subscribers, /subscribers/$imsi]
settings: ["yaml:hss.*", "yaml:database.*", "yaml:redis.*"]
tags: [easyopen5gs, corelink, pairing, force-overwrite, hss, pyhss, subscriber, imsi, msisdn, impi, impu, ki, opc, op, amf, sqn, milenage, ifc, sh, import, open5gs, mongodump, dump, bson, backup, iccid, sim, deregister, de-register, RTR, reg-event, deactivated, rejected]
---

The HSS is the subscriber database of the IMS. Every registration and every call between your
subscribers involves it. EasyIMS uses pyHSS and manages it entirely from the **Subscribers** pages.

![What the HSS stores for a subscriber](img/ims-hss-data-model.svg "The AuC holds the SIM keys, the subscriber holds IMSI, MSISDN and APNs, the IMS subscriber holds identities and the service profile.")

## Concepts

### Identities

A subscriber has two kinds of IMS identity (3GPP TS 23.003):

- One **private identity** (IMPI), used only to authenticate. It looks like an e-mail address. A
  phone whose SIM has no ISIM derives it from the IMSI: `<IMSI>@ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org`.
- One or more **public identities** (IMPU), the addresses others call: a SIP URI such as
  `sip:<MSISDN>@<IMS domain>` or a telephone URI such as `tel:<MSISDN>`.

Public identities registered together form the **implicit registration set**: registering one
registers all of them, and the 200 OK lists them in `P-Associated-URI`.

### Keys and the AuC

The authentication centre (AuC) part of the HSS holds the same secrets as the SIM:

| Value | What it is |
|---|---|
| K (Ki) | The subscriber key, 128 bits, unique per SIM. Never leaves the SIM or the HSS. |
| OPc | The operator variant, derived from the operator key OP and K. Many SIM vendors give OPc directly. |
| AMF | Authentication management field; `8000` for most SIMs. |
| SQN | The sequence number that makes every challenge fresh. The SIM rejects old values. |

The HSS runs Milenage with these to produce authentication vectors for the S-CSCF (see
[Registration and security](/docs/ims/registration-and-security#ims-aka-authentication-with-the-sim)).

### Service profile and filter criteria

At registration, the S-CSCF downloads the user's **service profile** (Diameter SAR/SAA on Cx). It
contains the public identities and the **initial filter criteria** (iFC): rules saying which SIP
requests must be sent to which application server, in priority order. An iFC matches on the method,
headers, the session case (originating or terminating) and so on.

### S-CSCF assignment

The HSS remembers which S-CSCF serves each user. The I-CSCF asks it on registration (UAR) and when
a call comes in (LIR); the S-CSCF records itself with SAR.

## How EasyIMS does it

- **pyHSS** runs as three services on `127.0.1.3` with Diameter on port 3868, named
  `hss.<IMS domain>`. Only the I-CSCF and S-CSCF talk to it.
- **Reads** come straight from the HSS database and never include key columns. **Writes** go
  through pyHSS's provisioning API on `127.0.0.1:8080` with a key kept in the secret store.
- **Keys are write-only.** EasyIMS sends K, OPc and the SIM secrets to the HSS and never stores,
  shows or logs them; the pages only say whether each one is set. The HSS is configured not to
  return keys through its API either.
- **Identities are fixed by the IMSI and MSISDN.** The private identity is `<IMSI>@<IMS domain>`.
  The public identities are `sip:<MSISDN>@<IMS domain>`, `tel:<MSISDN>` and
  `sip:<IMSI>@<IMS domain>`, then the number in global form, `sip:+<MSISDN>@<IMS domain>` and
  `tel:+<MSISDN>`, for phones that register with the `+` (some Samsung phones do). Each additional
  MSISDN follows in the same four forms (`sip:`, `tel:`, each with and without `+`), in the same
  implicit registration set, so a call to any of the subscriber's numbers reaches the phone. The
  first, `sip:<MSISDN>@<IMS domain>`, is the default public identity.
  <!-- verify: internal/ims/templates/pyhss/default_ifc.xml.tmpl loops over msisdn_list; pyHSS patch 0008 finds a subscriber by an additional MSISDN (LIR, SAR, Sh, REST) -->
- **With additional home domains** ([DNS and naming](/docs/ims/dns-and-naming#additional-home-domains)),
  `<IMS domain>` above is the home domain of the subscriber's own PLMN: a subscriber whose IMSI
  starts with 315010 gets `<IMSI>@ims.mnc010.mcc315.3gppnetwork.org` and the public identities in
  that domain. Nothing else changes for it: add it with its IMSI, keys and MSISDN as any other.
  <!-- verify: internal/ims/homedomains.go IFCJinjaDomains; default_ifc.xml.tmpl and default_sh_user_data.xml.tmpl use IFCDomain -->
- **One S-CSCF.** pyHSS's S-CSCF pool holds the single S-CSCF, `sip:scscf.<IMS domain>:6060`.
- **The default service profile's filter criteria** depend on what is turned on; with nothing on
  it has none. With MMTel on, three send REGISTERs (priority 30) and originating and terminating
  INVITEs (40 and 50) to the TAS ([MMTel](/docs/ims/mmtel#how-easyims-does-it)).
  With SMS over IMS on, it gains two: a third-party REGISTER to the SMSC (priority 10), and
  originating `MESSAGE` requests to the SMSC (priority 20).
- **Every subscriber gets the `ims` APN** in the HSS, created on first use with QCI 5.

Subscriber operations need the IMS core deployed first; before that, they fail with "the HSS is
not set up yet".

## The Subscribers page

The list shows IMSI, MSISDN (with the number of extra MSISDNs), ICCID, status, and IMS
registration ("registered" with the time, when the HSS has an S-CSCF for the user). The search box
matches IMSI, MSISDN, extra MSISDNs and ICCID.

### Add subscriber

A three-step dialog.

**Identity**

| Field | Rule | Notes |
|---|---|---|
| IMSI | 15 digits | Should start with your network's MCC and MNC; the dialog warns if it doesn't. |
| MSISDN | 1 to 14 digits, international format | A leading `+` is removed. This becomes the main phone number. |
| Additional MSISDNs | optional, comma-separated | Extra numbers that also reach this subscriber: they're public identities in the same implicit set, and the HSS finds the subscriber by any of them. A phone that is registered when you add a number answers on it from its next registration. |
| ICCID | optional, 18 to 20 digits, optional trailing `F` | The SIM card's serial number. |

**SIM keys**

| Field | Rule | Notes |
|---|---|---|
| K (Ki) | 32 hex characters | Masked; never shown again. |
| OPc / OP | choose one | Most SIM vendors supply OPc. |
| OPc, or OP | 32 hex characters | With OP, EasyIMS derives OPc from K and OP; OP itself is not sent to the HSS. |
| AMF | 4 hex characters, default `8000` | |

SQN starts at 1. **Review** shows the identities that will be created and reminds you to add the
same subscriber, with the same keys and the `ims` APN, to the packet core.

### Import from an EasyOpen5GS core

When the packet core is **EasyOpen5GS**, EasyIMS imports its subscribers over the core's API, with
no database access and no dump file, and creates the IMS profile for each one.

**Link the core once.** On EasyOpen5GS open IMS, Pair with EasyIMS, tick **Let EasyIMS copy SIM
keys**, and copy the pairing link. On EasyIMS open Packet core, **Link an EasyOpen5GS core**, paste
the link and press **Connect**. EasyIMS checks the core's certificate authority against the pin in
the link, exchanges the one-time code for a link token and stores it encrypted. The pairing only
reads subscribers: the core's IMS settings stay editable on the core. What the link may do is fixed
when the pairing link is made: if **Let EasyIMS copy SIM keys** was not ticked, the preview works
but an import does not, and the only fix is a new pairing link, **Unlink** here and **Connect**
again.

**A high-availability core.** When the core is an active/standby pair, link it once, with a pairing
link made on either node. Its manifest lists both nodes, each with its API address and certificate
authority, and the link card shows them under **Core nodes**. Only the active node answers the link:
EasyIMS tries the node that answered last, and moves to the other node when a node says it is the
standby or can't be reached. A switchover needs no new pairing.

**Import in one click.** Once linked, the Subscribers page shows "EasyOpen5GS has N subscribers
not in EasyIMS" with **Import N**, and an **Import from core** button. Both open a preview before
anything is written:

| In the preview | Meaning |
|---|---|
| will be added | Not in EasyIMS yet. The import creates it: AuC record with its keys, subscriber with the `ims` APN, IMS subscription with the default iFC and Sh templates, and its MMTel services. |
| skipped (already there) | Already in EasyIMS. An import never changes it. |
| no MSISDN | The core has no phone number for the SIM (tablets, data-only devices). IMS has no number to give it, so it is not an IMS subscriber and is not imported. |
| number in use | A phone number belongs to a different EasyIMS subscriber. It is named; neither the import nor a force overwrite takes another subscriber's number. |
| no keys, bad IMSI, bad MSISDN | The core holds no OPc or OP for it, or an identity is malformed. |

**Also give them IMS access on the core** (on by default) adds the `ims` and `xcap` sessions to
the imported subscribers on the core, because VoLTE needs both halves. Phones re-attach (toggle
airplane mode) to get the new APN.

**Force overwrite** replaces subscribers that already exist. It sits behind a confirmation that
lists what it replaces and what it keeps, and you choose the subscribers (those the core changed
since the last import are chosen already). It replaces the SIM keys, the AMF and the phone numbers
with the core's, and re-checks the IMS profile (`ims` APN, IMS subscription, default iFC and Sh
where missing). It keeps enabled or disabled, the ICCID, SIM secrets, custom iFC, Sh and XCAP data,
call forwarding and other call settings, voicemail (messages follow a changed number) and the SQN.
Subscribers only in EasyIMS are never touched or deleted.

The import runs as a job, so the dialog can be closed and the result found under Jobs. The summary
counts created, overwritten, skipped and failed subscribers, with a reason for each failure; one
subscriber failing never stops the others. SIM keys are fetched from the core 100 at a time and go
to the HSS on the server: they are in no log, job result, audit entry or API answer. The core
audits every subscriber whose keys it hands out; EasyIMS audits `subscriber.import`,
`subscriber.import.overwrite` and `corelink.keys_read`.

The same steps by API: `GET /packet-core/link`, `POST /packet-core/link/pair`,
`GET /packet-core/link/subscribers/preview`, `POST /packet-core/link/subscribers/import`
(`overwrite` needs the list of `imsis`), `DELETE /packet-core/link`.

### Import from Open5GS

**Import from Open5GS** reads the Open5GS subscriber database (MongoDB) and copies subscribers with
their keys into the HSS. Nothing in Open5GS is changed, and the keys go from Open5GS to the HSS on
the server without being shown. It reads either the live database or a dump file.

**MongoDB connection**, when EasyIMS can reach Open5GS's MongoDB:

| Field | Notes |
|---|---|
| MongoDB URI | As in Open5GS's `hss.yaml` `db_uri`, for example `mongodb://198.51.100.20/open5gs`. MongoDB must accept connections from EasyIMS. |
| Remember this connection | Stores the URI encrypted, so the next import doesn't ask again. |

**From a dump file**, when it can't (MongoDB listens on loopback only, or the core is elsewhere):
make a dump on the Open5GS side and upload it. EasyIMS reads `mongodump --archive` files (gzipped
or not), a `subscribers.bson` or `subscribers.bson.gz`, or a tar, tar.gz or zip of a dump
directory. The file is read in memory on the server, never written to disk, and forgotten after the
import, when the dialog closes, or after 30 minutes. If the dump holds several databases with a
`subscribers` collection, pick Open5GS's (`open5gs` unless its `db_uri` names another). Each of
these commands only reads:

```sh
# Open5GS installed from packages, on its host
mongodump --db open5gs --collection subscribers --archive=open5gs-subscribers.archive.gz --gzip

# MongoDB in Docker
docker exec <mongo container> mongodump --db open5gs --collection subscribers --archive --gzip > open5gs-subscribers.archive.gz

# a remote MongoDB with a password: mongodump asks for it, so it stays out of the shell history
mongodump --uri "mongodb://USER@MONGO-HOST:27017/open5gs?authSource=admin" --collection subscribers --archive=open5gs-subscribers.archive.gz --gzip

# MongoDB in Kubernetes
kubectl exec -n <namespace> <mongodb pod> -- mongodump --db open5gs --collection subscribers --archive --gzip > open5gs-subscribers.archive.gz

# a dump directory: upload dump/open5gs/subscribers.bson (or a tar or zip of ./dump)
mongodump --db open5gs --collection subscribers --out ./dump
```

> [!WARNING]
> A dump holds every subscriber's keys. Move it like a secret (`scp`, not e-mail or chat) and
> delete it once imported.

The scan lists each subscriber with its status:

- **ready**: it can be imported;
- **already in HSS**: it is skipped;
- **a problem**, which blocks the import: the IMSI isn't 15 digits, there is no K/OPc, there is no
  MSISDN (IMS needs a phone number), or there is no `ims` APN/DNN.

The first MSISDN becomes the main number and the rest additional ones. SQN and ICCID are not
imported. Existing subscribers are never overwritten.

### Backups

**Backups** makes and restores subscriber-only backups, with the keys, encrypted with a passphrase:
to move subscribers between EasyIMS hosts or keep a copy before bulk changes. A restore compares the
backup with this host and adds the missing subscribers, also updates the ones that differ, or
replaces them all. See [Backup and restore](/docs/operations/backup-and-restore#subscriber-backups).

### The subscriber's page

| Section | What you can do |
|---|---|
| Overview | Identity (IMSI, MSISDNs, ICCID, SIM, whether keys are set, the private identity) and status: HSS access, IMS registration, serving S-CSCF and P-CSCF, serving MME, PDN sessions. Also the PSTN numbers (DIDs) that ring this subscriber. |
| SIM & authentication | SIM card details (ICCID, vendor, batch, eSIM, activation code), AMF, SQN and the 2G algorithm; set, replace or clear the keys and SIM secrets (PINs, PUKs, ADM1 and others). |
| Packet core | The values this HSS would answer over S6a and Gx: APN list and default APN, UE-AMBR, network access mode, periodic TAU timer, roaming. Open5GS keeps its own copy; these don't change it. |
| IMS | Public identities (MSISDN and additional MSISDNs), the iFC and Sh templates, the XCAP profile, and the registration as last reported over Cx and Rx. |
| Advanced | Every column the HSS stores for the subscriber, read-only. |

The header has **De-register** (below), **Disable** (the HSS refuses its registrations and
authentications; a phone registered now stays registered until it registers again), **Replace SIM
keys** (for a SIM swap; change the core too) and **Delete** (removes the subscriber from the HSS;
nothing changes in the packet core).

The Overview section's **Registration at the S-CSCF** card is the S-CSCF's live view: the public
identity it holds, its state, and each phone bound to it with its expiry and User-Agent.

### De-register

**De-register** ends the phone's IMS registration from the network side. The HSS sends the
serving S-CSCF a Cx Registration-Termination-Request (TS 29.228 6.1.3), and the S-CSCF tells the
phone in a reg-event NOTIFY (TS 24.229 5.4.1.5). The P-CSCF drops the registration and its IPsec
security associations. Only the IMS registration ends: nothing is sent to the packet core, and the
phone keeps its data connection. You choose what the phone does next:

| Choice | RTR reason | NOTIFY contact event | What the phone does |
|---|---|---|---|
| **De-register; the phone registers again** (recommended) | `SERVER_CHANGE` | `deactivated` | Starts a new registration at once (TS 24.229 5.1.1.7), which loads the current service profile. Use it to clear a stuck registration or to make one phone pick up a changed iFC. |
| **De-register and block** | `PERMANENT_TERMINATION` | `rejected` | Ends its IMS calls and doesn't register again on its own. EasyIMS disables the subscriber first, so any REGISTER it still sends is refused until you **Enable** it. |

The HSS and the S-CSCF can disagree, for example after a database failure or restore. EasyIMS
asks the S-CSCF first, and when either side has the subscriber registered it clears both:

| HSS | S-CSCF | What happens |
|---|---|---|
| S-CSCF recorded | phone registered | The HSS sends the RTR, as above. |
| S-CSCF recorded | nothing | The HSS sends the RTR and clears its out-of-date record; the card says so. |
| nothing recorded, or its S-CSCF isn't connected | phone registered | No RTR can reach the S-CSCF, so EasyIMS ends the registration there directly, for each identity registered together (`regscscf.deactivate_impu`): the NOTIFYs say `deactivated`, the P-CSCF drops the registration and the phone registers again. With **block** that registration is refused, as the subscriber is disabled. |
| nothing recorded | nothing | Nothing is sent. |

A call in progress may drop. After the request the card shows where the RTR went, or what was ended
at the S-CSCF, and follows the outcome every 2 s for a minute and a half: "registered again at …"
or "de-registered". Each de-registration is in the audit log (`subscriber.deregister`, with the
choice, the S-CSCF the RTR went to, and the identities ended at the S-CSCF directly). It needs the
`subscribers.deregister` permission; blocking also needs `subscribers.write`.

> [!WARNING]
> Change **SQN** by hand only to recover a SIM or after moving subscribers from another HSS. pyHSS
> advances it by itself and resynchronises when a SIM reports it out of range.

## The device behind a subscriber

Next to a subscriber, wherever a table shows one, the GUI names the phone: vendor, model and operating system (for example "Samsung Galaxy S24 (SM-S921B) · Android 14" or "iPhone · iOS 17.4"). These tables show it: Subscribers, a subscriber's page, Call records (caller and called), SMS and MMS lists, the SIP trace list and the Wi-Fi Calling and Health registration lists. Hover the text to see the raw User-Agent and when the device was last seen.

The device is read from the **User-Agent** of the phone's SIP REGISTER. The P-CSCF records it (htable `ue_dev`) when the registration succeeds, and EasyIMS keeps the last device it saw for each identity (IMSI or MSISDN) in its own database. A phone that is not registered keeps its last device, shown dimmed with "last seen". A subscriber that never registered shows nothing, or "never seen registering" on its own page.

The names come from a small built-in mapping of common vendors and model codes (Samsung "SM-" codes, Pixel, iPhone and iPad, Motorola, OnePlus, Xiaomi, Huawei, Sony, Nokia and common softphones). A User-Agent the mapping does not know is shown as sent. EasyIMS does **not** look up the IMEI's TAC in a model database: no TAC list that may be bundled offline was verified, so the model comes from the User-Agent only. The Contact's +sip.instance does carry the IMEI, and its TAC (first 8 digits, never the serial number) is kept with the device. When an EasyOpen5GS core is linked, EasyIMS reports each subscriber's device name and TAC to it (about once a minute, only when they change), so the core's Subscribers page shows the same names, also for other SIMs in the same phone model. A P-CSCF deployed before this release reports no TAC until the next IMS deploy. Some phones put no model in their User-Agent; those show the vendor or the raw text.

## Best practices

- **Import from Open5GS** whenever the core already has the subscriber. It guarantees identical
  keys and checks the `ims` APN for you.
- **Use international MSISDNs without `+`**, up to 14 digits, consistently. They are the numbers
  other subscribers dial and the numbers the PSTN breakout presents.
- **Keep SIM keys out of tickets and chats.** EasyIMS never shows them again, so record them once,
  in a secure store, when the SIMs are programmed.
- **Disable rather than delete** a subscriber you may need again: deleting loses its settings and
  its DID mappings.
- **Every change is audited** with who and when, but never with key values.

## Common mistakes

| Symptom | Likely cause |
|---|---|
| Import shows "no ims APN/DNN in Open5GS" | Add the `ims` session to the subscriber in Open5GS first. |
| Attach works, IMS registration fails at the 401 | Keys differ between Open5GS, the SIM and the HSS. |
| "can't register" warning on the subscriber page | The subscriber has no IMS record; delete and add it again. |
| Calls to a subscriber's second number fail | The number wasn't added as an additional MSISDN. |
| A number of 15 or 16 digits | pyHSS reads it as an IMSI; MSISDNs are limited to 14 digits. |

## See also

- [Registration and security](/docs/ims/registration-and-security)
- [Packet core integration](/docs/ims/packet-core-integration)
- [DIDs](/docs/pstn/dids)
- [Users, roles and tokens](/docs/operations/users-roles-and-tokens)
- [Backup and restore](/docs/operations/backup-and-restore)
