# Online charging guide: Ro to an OCS, or Nchf to a 5G CHF

This guide connects EasyIMS to an online charging system, so that calls and SMS are authorised and
debited in real time: a prepaid subscriber with no credit can't call, and a call is cut off when its
credit runs out.

EasyIMS builds **the IMS half only**. The S-CSCF charges calls and the built-in SMSC charges SMS, as
Diameter Ro clients. The charging system (accounts, balances, tariffs, bills) is yours, exactly as
the packet core and the ePDG are: EasyIMS never installs, configures or provisions it. All settings
are on the **Charging** page of the GUI.

**Status (December 2026):** verified in the lab with simulated phones against SigScale OCS 3.5.0
(Ro), and through EasyIMS's Ro→Nchf gateway against SigScale CHF 1.0.9 and free5GC's CHF (v4.3.0).

## Contents

- [How online charging works](#how-online-charging-works)
- [OCS or CHF](#ocs-or-chf)
- [What is charged](#what-is-charged)
- [Set up an OCS (Diameter Ro)](#set-up-an-ocs-diameter-ro)
- [Set up a CHF (5G, Nchf)](#set-up-a-chf-5g-nchf)
- [Failure policy and out of credit](#failure-policy-and-out-of-credit)
- [Gy in Open5GS: keep the IMS APN out of data charging](#gy-in-open5gs-keep-the-ims-apn-out-of-data-charging)
- [Review, deploy and verify](#review-deploy-and-verify)
- [Troubleshooting](#troubleshooting)

## How online charging works

Ro is the Diameter credit-control application (RFC 4006, application 4), the same one the packet
core uses for data over Gy. One account in the charging system can serve data, voice and SMS.

```mermaid
sequenceDiagram
  autonumber
  participant A as Caller
  participant S as S-CSCF
  participant O as OCS
  participant B as Callee
  A->>S: INVITE (SDP offer)
  S->>O: CCR-Initial: reserve 30 s for this caller and number
  O-->>S: CCA 2001, Granted-Service-Unit
  S->>B: INVITE
  B-->>A: 200 OK
  Note over S,O: 5 s before the grant ends
  S->>O: CCR-Update: used seconds, reserve 30 s more
  O-->>S: CCA 2001 (with Final-Unit-Indication on the last grant)
  A->>S: BYE
  S->>O: CCR-Termination: last seconds used
  O-->>S: CCA 2001
```

| Request | When | What it does |
|---|---|---|
| CCR-Initial | A call is set up | Reserves seconds for this caller and destination |
| CCR-Update | Shortly before the granted time ends | Reports the seconds used and reserves more |
| CCR-Termination | The call ends | Reports the last seconds; the OCS debits and releases the reservation |
| CCR-Event | The SMSC accepts an SMS | Debits one message at once (immediate event charging) |

Each CCR says who pays (`Subscription-Id`), what is charged (`Service-Context-Id`,
`Service-Identifier`, `Rating-Group`) and the dialled number normalised to E.164, which the charging
system rates on. The SIP trace explains every field.

## OCS or CHF

On the **Charging** page, **Charging server type** chooses one:

```mermaid
flowchart LR
  subgraph EIMS["EasyIMS host"]
    S["S-CSCF<br/>(calls)"]
    M["SMSC<br/>(SMS)"]
    G["easyims-chfgw<br/>127.0.1.8:3868"]
  end
  OCS["OCS<br/>Diameter Ro"]
  CHF["5G CHF<br/>Nchf_ConvergedCharging"]
  NRF["NRF<br/>(optional)"]
  S -->|"Ro"| OCS
  M -->|"Ro"| OCS
  S -.->|"Ro, CHF mode"| G
  M -.->|"Ro, CHF mode"| G
  G -->|"HTTP/2"| CHF
  G -.->|"discovery, OAuth2"| NRF
```

- **OCS (Diameter Ro).** The S-CSCF and the SMSC send Ro straight to the OCS. SigScale OCS is the
  reference; other OCSs that speak standard Ro work the same way.
- **CHF (5G, Nchf).** A 5G CHF speaks HTTP (`Nchf_ConvergedCharging`, TS 32.291), not Diameter.
  EasyIMS then runs its own gateway, **easyims-chfgw**, on a loopback address. The S-CSCF and the
  SMSC send Ro to it, and it turns each CCR into an Nchf request to the CHF and the answer back into a
  CCA. It can find the CHF through an NRF and get OAuth2 tokens.

## What is charged

| Traffic | Charged to | Default |
|---|---|---|
| Calls subscribers make | The caller | On |
| Calls subscribers receive | The called subscriber | Off |
| A forwarded call's onward leg | The subscriber who forwarded | On, when MMTel services are on |
| A conference's dial-outs | The conference's creator | On, when MMTel conferences are on |
| SMS subscribers send | The sender, when the SMSC accepts it | On, when the built-in SMSC is on |

Never charged: emergency numbers (refused before charging), the `999` test number, and with **Never
charge short codes** on, `*` and `#` codes and the PSTN gateway's short codes. **More exempt
numbers** adds your own (voicemail, service numbers). Calls to the PSTN are charged like any other
call.

**Subscriber identity.** With **MSISDN (E.164 digits)** (the default) the S-CSCF sends the subscriber's number as
E.164 digits without `+` (`END_USER_E164`), the same identity Open5GS sends over Gy, so one account
serves data, voice and SMS. With **SIP URI** it sends the call's SIP URI. The charging system must
know each subscriber by that identity.

**Service identifiers** (under **Identity and service identifiers**), to match your OCS's offers:

| Field | Default |
|---|---|
| Voice Service-Context-Id | `ext.<MNC>.<MCC>.8.32260@3gpp.org` |
| Service-Identifier, voice and video | `1000`, `1001` |
| Rating-Group, voice and video | `100`, `200` |
| SMS Service-Context-Id | `32274@3gpp.org` |

## Set up an OCS (Diameter Ro)

### Worked example

| What | Value |
|---|---|
| OCS | `198.51.100.60`, port `3868`, TCP |
| OCS Diameter identity | `ocs.epc.mnc001.mcc001.3gppnetwork.org` (its Origin-Host) |
| OCS realm | `epc.mnc001.mcc001.3gppnetwork.org` (the EPC realm, EasyIMS's default) |
| EasyIMS source address | `198.51.100.30` |
| EasyIMS's Ro clients | S-CSCF `scscf.ims.mnc001.mcc001.3gppnetwork.org`, SMSC `smsc.ims.mnc001.mcc001.3gppnetwork.org` |

### On the OCS

1. **List EasyIMS as a Diameter client**, by the source address it connects from. In SigScale:
   **Clients → Add**, the address `198.51.100.30`, protocol DIAMETER. SigScale checks the
   `Host-IP-Address` of the capabilities exchange.
2. **Give the OCS a fixed Diameter identity.** For SigScale, the Diameter listener in its
   `sys.config` (`ocs` application), with the subscribers keyed by MSISDN or IMSI:

   ```erlang
   {diameter,
       [{acct,
           [{{0,0,0,0}, 3868,
               [{'Origin-Host', "ocs.epc.mnc001.mcc001.3gppnetwork.org"},
                {'Origin-Realm', "epc.mnc001.mcc001.3gppnetwork.org"},
                {'Auth-Application-Id', [4]},
                {sub_id_type, [msisdn, imsi]}]}]},
        {auth, []}]}
   ```

3. **Know each subscriber**: a service whose id is the MSISDN in digits, linked to a product.
4. **Give subscribers credit**: a voice offer in seconds (and a message offer for SMS), and a
   balance.
5. **Rate the numbers subscribers dial**: the CCR carries the dialled number in E.164 as
   `Called-Party-Address`.

### In EasyIMS

1. Optionally, **IMS setup → Packet core → Charging (OCS)**: **OCS address** publishes the name
   `ocs.<EPC realm>` in EasyIMS's DNS. It doesn't turn charging on.
2. Open **Charging → Settings**. Turn on **Online charging**, and set **Charging server type** to
   **OCS (Diameter Ro)**.
3. Add the OCS: up to two peers, the first preferred, each with:

   | Field | Example | Notes |
   |---|---|---|
   | Diameter identity | `ocs.epc.mnc001.mcc001.3gppnetwork.org` | Must equal the OCS's Origin-Host; the S-CSCF drops a peer that calls itself something else. |
   | Address, Port | `198.51.100.60`, `3868` | |
   | Transport | TCP | SCTP is possible for the S-CSCF only; the SMSC always uses TCP. |
   | Metric | | The connected peer with the lowest metric gets new calls. |

4. **OCS realm**: leave the EPC realm unless your OCS uses another. It can't be the IMS domain.
5. **Source address**: `198.51.100.30`, so the OCS always sees the client address it lists.
6. **Test connection.** It saves, connects from the source address and exchanges capabilities
   (CER/CEA). It changes nothing and works while charging is still off. A `3010` (unknown peer)
   means the source address isn't in the OCS's client table yet.
7. Optionally, **SigScale OCS API (optional)**: the address, user name and password of SigScale's
   REST API. EasyIMS only reads it, to tick off the **Requirements** tab (client entry, subscribers,
   credit).

## Set up a CHF (5G, Nchf)

In **Charging → Settings**, turn on **Online charging** and set **Charging server type** to **CHF
(5G, Nchf)**. Only the CHF settings are shown; the OCS settings are kept.

| Setting | Default | Notes |
|---|---|---|
| CHF apiRoot | | Up to two, the first preferred, for example `https://chf.5gc.mnc001.mcc001.3gppnetwork.org` |
| Find the CHF through an NRF, NRF apiRoot | Off | With NRF discovery on, the apiRoot list is the fallback |
| HTTP version | auto | HTTP/2 over TLS for `https`, without TLS for `http`; or h2, h2c, http1 |
| Request timeout (ms) | `1500` | How long one Nchf request may take before the backup is tried. Two attempts must fit in Tx. |
| CHF dialect | standard | **standard** (TS 32.291), **sigscale** (SigScale CHF) or **free5gc** (free5GC's CHF). Choose your CHF's: the gateway adapts to each one's differences. |
| TLS server name, CA certificate | | When the CHF's certificate names another host, and to trust only your own CA |
| OAuth2 | Off | Token endpoint, client id, client secret (write-only, stored encrypted), scope `nchf-convergedcharging` |
| Gateway (easyims-chfgw) | | NF instance id (generated when blank), Diameter address `127.0.1.8`, port `3868`, status port `9167` on `127.0.0.1`, log level. The defaults are fine. |

The gateway saves open charging sessions under `/var/lib/easyims-chfgw`, so a restart doesn't stop
charging for calls in progress. It starts, restarts and stops with CHF mode.

With **free5gc**: rate voice and SMS as volume on the rating groups under **Identity and service
identifiers**, and give every subscriber a quota (one with none makes the CHF hang). With OAuth2,
register the gateway's NF instance id in free5GC's NRF as an AF first. Without the free5gc dialect,
every call is refused.

## Failure policy and out of credit

**When the charging system can't be reached** (no connected peer, no answer within Tx, or a 3xxx
error). Refusals such as out of credit are not failures: they always stop the call.

| Setting | Default | Choices |
|---|---|---|
| At call setup | Continue uncharged | **Continue uncharged**: the call goes through, is counted, and is ended after the cap. **Reject the call**: refused with the rejection code. |
| During a call | Continue uncharged | **Continue uncharged** up to the cap, or **End the call** when its reservation runs out |
| Longest uncharged call (minutes) | `60` | |
| Rejection code | `500` | 500, 480 or 403 |

SMS follow the setup policy. A call whose first CCR failed is not charged afterwards: no CCR-Update or
CCR-Termination follows.

**Out of credit.**

- **At call setup** (the OCS answers 4012, or 2001 with no time granted): with **Play an
  announcement before refusing a call** on and the PSTN gateway running, the caller hears an
  announcement as early media (free to the caller), then the call is refused with the **Response
  code**, **402 Payment Required** by default.
- **During a call**: with **Play a warning tone before a call is ended for lack of credit** on, the
  payer hears a tone 15 seconds (**Tone before the cut-off (seconds)**) before the final grant runs
  out; then the S-CSCF ends the call with a BYE carrying `Reason: outofcredit`.
- **A called subscriber out of credit** (terminating charging): the caller gets `480`.
- **SMS**: the phone shows the message as not sent.

The stock announcement is Asterisk's "I'm sorry. Your call cannot be completed as dialed.", since
Asterisk has no stock prompt about credit. To use your own recordings, see
[Replacing the audio](../../web/src/docs/ims/charging.md#replacing-the-audio).

**Timers** (folded on the page):

| Setting | Default |
|---|---|
| Initial reservation | 30 s |
| Update reservation | 30 s |
| Update early by | 5 s |
| Ro session lifetime | 7200 s |
| Wait for an answer (Tx) | 5 s |

> [!WARNING]
> Tx is shared by every Diameter request of the S-CSCF, including its Cx requests to the HSS.
> Keep it at a few seconds: raising it to cure OCS timeouts slows registrations when the HSS is slow.

## Gy in Open5GS: keep the IMS APN out of data charging

> [!CAUTION]
> Once Open5GS's SMF charges data over Gy (`smf.ctf.enabled`), it charges **every APN, the `ims`
> APN included**, and a refused CCR-Initial rejects the session. A subscriber out of data credit then
> loses IMS: registration, calls, everything.

When only voice and SMS are charged, leave Gy off in `/etc/open5gs/smf.yaml`:

```yaml
smf:
  ctf:
    enabled: no
```

If data is charged too, serve the `ims` APN from a second SMF with Gy off, or use an OCS that rates
by APN and never refuses `ims`. With Gy on, the SMF also needs a `ConnectPeer` to the OCS in its
freeDiameter configuration, and the OCS a client entry for the SMF. EasyIMS doesn't read or change
Open5GS.

## Review, deploy and verify

1. **Review** shows the files that change and the restart plan. A charging change **restarts the
   S-CSCF** (and the SMSC when SMS is charged): calls in progress through the S-CSCF drop. Deploy in a
   quiet period.
2. **Deploy.**
3. **Charging → Status**: the S-CSCF's (and the SMSC's, and in CHF mode the gateway's) connections to
   the charging peers are up, with the Diameter applications agreed. Counters in amber deserve a look.
4. Make a call longer than the initial reservation. Start a **SIP trace** with **Packet capture**
   first: the CCR-Initial, the CCR-Updates and the CCR-Termination appear with their result codes.
5. **Charging → Charged calls** lists each charged call leg and SMS, with what was used and the
   result. These records are for operations and troubleshooting: the charging system's own records
   remain the bill.
6. Test the limits: a subscriber with no balance (the announcement, then `402`), and one whose credit
   runs out mid-call (the tone, then the cut-off).

With monitoring on, the **IMS: Charging** Grafana dashboard shows the same counters over time.

## Troubleshooting

The SIP trace shows each CCR and CCA with its result code; the S-CSCF logs a `Charging:` line for
every decision.

| Result | What the caller gets | What to check |
|---|---|---|
| 2001 | The call goes through | 2001 with no time granted counts as out of credit |
| 4010 END_USER_SERVICE_DENIED | `403` | The subscriber's service or product is disabled |
| 4011 CREDIT_CONTROL_NOT_APPLICABLE | The call goes through, uncharged | The OCS doesn't charge this service: compare the Service-Context-Id and Rating-Group with its offers |
| 4012 CREDIT_LIMIT_REACHED | Announcement, then `402` | The subscriber's balance |
| 5030 USER_UNKNOWN | `403` | The OCS has no service for this identity: key it by the MSISDN in digits; check the subscriber has an MSISDN |
| 5031 RATING_FAILED | `403` | No offer or price for this destination or service |
| 3002, 3004 | The failure policy | The OCS realm; in CHF mode, no CHF answered (gateway on the Status tab) |
| No answer | The failure policy | The peer's state on the Status tab, CCR timeouts, Tx |
| 3010 on Test connection | | Add the source address to the OCS's client table |

| Symptom | Cause |
|---|---|
| The S-CSCF never connects; every call follows the failure policy | The source address isn't in the OCS's client table |
| The connection drops right after the capabilities exchange | The **Diameter identity** doesn't match the OCS's Origin-Host: use the one Test connection reports |
| Every call gets 5030 | Subscribers without an MSISDN, or an OCS keyed by IMSI or SIP URI while **Subscriber identity** is MSISDN |
| Subscribers out of data credit lose voice | Gy on in Open5GS without an IMS exception |
| free5GC: every call refused, every SMS fails | The **CHF dialect** isn't free5gc |

The in-app [Charging](../../web/src/docs/ims/charging.md) guide covers every setting, counter and
record field.

## See also

- In-app guides: [Charging](../../web/src/docs/ims/charging.md),
  [SMS over IMS](../../web/src/docs/ims/sms-over-ims.md), [MMTel](../../web/src/docs/ims/mmtel.md)
- Decision record: [ADR-0031 online charging](../decisions/0031-charging-ocs.md)
- The lab that verified it: [test/lab/charging/README.md](../../test/lab/charging/README.md)
