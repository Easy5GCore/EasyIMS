---
title: Carriers (SIP trunks)
summary: Connecting SIP trunk carriers with registration or IP authentication, and the codec, DTMF, NAT, TLS and keepalive settings that make them interoperate.
order: 2
routes: [/pstn]
settings: ["pstn.carriers.*"]
tags: [SIP trunk, carrier, registration, IP authentication, digest, NAT, external address, TLS, SRTP, SDES, DTMF, RFC 4733, OPTIONS, qualify, keepalive, codecs, G.711, G.722, allow-list]
---

A carrier is a provider that connects your calls to the telephone network over SIP. EasyIMS works with any SIP trunk carrier, whichever of the two common ways it authenticates you. You can configure several carriers and choose per route which ones carry which numbers.

## Concepts

### What a SIP trunk is

A SIP trunk is an agreement and a pair of addresses. The carrier runs SIP servers, usually a session border controller (SBC). You send it INVITEs for numbers you want to reach, and it sends you INVITEs for your numbers (DIDs). Media (RTP) flows between your gateway and the carrier's media servers. Those media servers are often at different addresses from the signalling servers.

Toward the carrier, EasyIMS behaves like an ordinary SIP PBX. The IMS details (IPsec, AMR, P-CSCF headers, private identities) stay inside. The carrier sees one SIP endpoint: the gateway's trunk address.

### Two ways a carrier recognises you

![Registration versus IP authentication](img/pstn-carrier-auth.svg "Registration trunks sign in with a username and password; IP-authenticated trunks trust each other's addresses")

**Registration.** The carrier gave you a username, a password and a server (the registrar). The gateway registers, answering the carrier's digest challenge (`401`), and keeps the registration fresh before it expires. The carrier then sends your calls to the registered contact, and challenges your outgoing calls with the same credentials. Most retail SIP trunk accounts work this way. It also works when your public address changes or is behind NAT.

**IP authentication.** Nothing is signed in. You tell the carrier your trunk's public address, and it accepts calls from that address. The carrier tells you the addresses of its servers, and the gateway accepts calls only from those. Wholesale and enterprise trunks usually work this way. It needs a fixed public address.

## How EasyIMS does it

Each carrier becomes one trunk definition in the gateway's configuration (`pjsip_wizard.conf`), named `carrier-<id>`, with its own inbound context. Some details:

- **Its own transport.** The trunk binds one of the host's addresses on its own port, `5080` by default (`5081` for TLS). It may share the P-CSCF's address on another port, or use a separate interface. Carriers that share an address, port and protocol share one transport, so they must have the same NAT settings.
- **Inbound matching.** Calls are recognised as coming from a carrier by their source address: the carrier's hosts plus any extra source addresses you list. For a registration trunk, calls to the registered contact are also tied to that registration. Many registration carriers send calls to your account name rather than the DID; the gateway then reads the dialled number from the `To` header.
- **Calls go to subscribers only.** A carrier's calls land in a context that can only reach your subscribers. A call from a carrier can never be routed back out to another carrier.
- **Per-leg SIP features.** Each trunk uses reliable provisional responses (100rel) when the carrier supports them, session timers, symmetric RTP, `rport` and Contact rewriting for NAT, and no direct media. The caller's identity is sent as `P-Asserted-Identity`.
- **Passwords** are write-only in the GUI and the API. They are stored encrypted in the secret store and written only into a file that only `root` and the `asterisk` group can read. The configuration shown in the GUI contains a placeholder, never the password.
- **The firewall** opens each trunk's SIP port only to that carrier's addresses (the `@carriers` set). Host names are resolved when the firewall ruleset is built. The gateway's RTP ports on the trunk address are open to any source, because carriers' media servers are rarely listed; Asterisk's strict RTP handling protects them. See [Firewall](/docs/network/firewall).

## Carrier settings

Open **Carriers** on the [PSTN Breakout](/pstn) page and add or edit a carrier. The table shows each carrier's sign-in mode, local address, hosts, codecs, live state and an **Enabled** switch.

### Identity

| Setting | What it does | Default | Notes |
|---|---|---|---|
| **Display name** | The name shown in the GUI, logs and the call trace | | 1 to 64 characters |
| **ID** | The trunk's name in the generated configuration (`carrier-<id>`) and in routes | | Starts with a letter; lower-case letters, digits and `-`; at most 31 characters. **It can't change once created** |
| **Enabled** | A disabled carrier stays configured but takes no calls; routes skip it, and its addresses leave the firewall's carrier set | On | Use it to take a trunk out of service without losing its settings |

### How the carrier recognises the gateway

| Setting | What it does | Default |
|---|---|---|
| **Registration (username and password)** | The gateway registers with the carrier | Selected for a new carrier |
| **IP authentication** | Nothing is registered; the carrier allow-lists your address | |

With IP authentication the editor shows the address to give the carrier: the **Public address** if you set one, else the **Local address**, with the port and protocol.

### This side of the trunk

| Setting | What it does | Default | When to change it |
|---|---|---|---|
| **Transport** | UDP, TCP or TLS | UDP | TLS when the carrier offers it, and always for SRTP |
| **Local address** | The host address this trunk uses toward the carrier | The first usable host address | Pick the carrier-facing interface. It can't be loopback or "any address" |
| **Local port** | The trunk's SIP port | `5080` (`5081` for TLS) | It can't be the P-CSCF's address and port |
| **Public address** | The public address when the trunk address is behind NAT; the gateway puts it in its SIP headers and SDP | Blank (no NAT) | Set it whenever the local address is private and the carrier is on the internet |
| **Local networks** | Networks (CIDR) reached without NAT, used with the public address | None | The networks behind the same NAT, so the gateway doesn't send them the public address |

### The carrier's side

| Setting | What it does | Default | Notes |
|---|---|---|---|
| **Carrier hosts** | The carrier's SIP servers, `host` or `host:port` | | At least one. Calls are accepted from them. For registration, the first is the registrar unless **Registrar** is set |
| **Extra source addresses** | Further addresses (CIDR) calls from this carrier may come from | None | For carriers that send calls from more servers than they register you to |
| **Keepalive interval (s)** | Seconds between SIP OPTIONS keepalives, which show reachability | `60` in the editor | `0` turns them off, for carriers that don't answer OPTIONS. Range 0 to 3600 |

### Account (registration only)

| Setting | What it does | Default | Notes |
|---|---|---|---|
| **Username** | The account name. Also used in the From header of outgoing calls | | Required for registration |
| **Password** | The account password | | Write-only: stored encrypted and never shown again. Required for registration |
| **Registrar** | Registrar URI when it differs from the first host, such as `sip:reg.example.com` | Blank | `sip:` or `sips:`, optionally with `;transport=` |
| **Auth username** | A different user for authentication, when the carrier asks for one | The username | |
| **Realm** | The authentication realm | Blank: answer any realm the carrier challenges with | Set it only if the carrier insists |
| **Contact user** | The user part of the registered Contact | Blank | Some carriers want the account number or the main DID here |
| **Registration expiry (s)** | How long each registration lasts | `600` | 60 to 86400 |

A rejected registration is retried every 300 seconds; other failures every 60 seconds.

### Calls and media

| Setting | What it does | Default | Notes |
|---|---|---|---|
| **Codecs, in preference order** | The codecs offered to and accepted from this carrier | `ulaw`, `alaw` | Also `g722`. `g729` and `opus` are accepted, but the gateway has no G.729 transcoder |
| **DTMF** | How key presses are sent: **RFC 4733 (telephone-event)**, **In-band audio** or **SIP INFO** | RFC 4733 | Match what the carrier uses |
| **Number format** | How called and calling numbers are written: E.164 (`+15125550100`), international digits (`15125550100`) or national (`5125550100`) | E.164 | See [Numbering and routes](/docs/pstn/numbering-and-routes#number-formats) |
| **Tech prefix** | Digits put in front of every number sent to this carrier | Blank | Up to 8 digits, `*` or `#`. Not added to the caller ID |
| **Channel limit** | The most simultaneous calls out through this carrier | `0` (no limit) | 0 to 10000. When it is reached, the route tries its next carrier |
| **SRTP (encrypted media)** | Encrypts media with SDES-SRTP | Off | Needs the TLS transport, because the keys travel in the SDP |
| **Trusted identity** | Sends the caller's identity, marked private, on calls that withhold it | Off | Only for carriers that honour privacy. Without it the identity is removed from withheld calls |

## Carrier status

The **Overview** section shows, for each carrier:

- **Registration** (registration trunks): Registered, Unregistered, Rejected and so on. IP trunks have none.
- **Reachability**, from the OPTIONS keepalives: reachable (with the round-trip time), not answering, keepalives off, or unknown.
- **Channels** in use and the trunk's state.

The same data, over time, is on the Grafana dashboard **IMS: PSTN breakout** (trunk state, trunk registration, channels per trunk). See [Observability](/docs/operations/observability).

## Best practices for carrier interop

- **Codecs.** Offer `ulaw` first in the US and `alaw` first in most other countries. Add `g722` if the carrier supports HD voice: AMR-WB to G.722 keeps the call wideband. Avoid `g729`, which the gateway can't transcode, and only list `opus` if the carrier asks for it.
- **DTMF.** Use RFC 4733 (`telephone-event`) unless the carrier says otherwise. In-band DTMF is distorted by compression and transcoding, and SIP INFO is rare on trunks. The IMS side always uses RFC 4733.
- **SRTP only over TLS.** SDES puts the media keys in the SDP, so the signalling must be encrypted. EasyIMS refuses SRTP on UDP or TCP. Note that SRTP protects the trunk leg only; inside the IMS the phone's media is protected by the radio network and IPsec protects only signalling.
- **TLS** uses TLS 1.2 and verifies the carrier's certificate against the system's trusted CAs. Use the carrier's host name (not an IP address) so the certificate matches.
- **Keep the OPTIONS keepalive on.** It shows reachability on the Overview and in Grafana, keeps NAT bindings open, and lets you see a dead trunk before users do. Turn it off only for carriers that don't answer OPTIONS (they show "not answering" while calls work).
- **NAT and external addresses.** If the trunk address is private and the carrier is on the internet, set the **Public address** and the **Local networks**. Without them the gateway advertises its private address in SIP and SDP, and you get one-way audio or calls that drop after about 30 seconds. Forward the trunk's SIP port and the gateway's RTP range (`32000`–`35999` by default) on the NAT device.
- **Allow-list the trunk address with the carrier.** For IP authentication this is mandatory; many registration carriers also offer it as extra protection. Give them the public address and port the editor shows. If your public address changes, calls stop.
- **List every carrier source address.** Carriers often send calls from more servers than you register to. Ask for their full list of signalling addresses, and put the extra ones in **Extra source addresses**. Calls from an address that isn't listed are dropped by the firewall before the gateway sees them.
- **Use the carrier's static addresses where possible.** Host names are resolved only when the firewall is rebuilt (an IMS deployment, a network change or a firewall refresh). If the carrier moves its servers, its calls are dropped until the next rebuild. A name that doesn't resolve is left out of the carrier set.
- **Set a channel limit** equal to the number of channels you bought. It caps the damage of any abuse, and when it is reached the call moves to the route's next carrier.
- **Give each carrier its own ID and keep it.** Routes and the generated configuration refer to the ID, and it can't change.

## Common mistakes

| Symptom | Likely cause |
|---|---|
| Registration "Rejected" | Wrong username, password or auth username; a realm set that the carrier doesn't use; registrar URI wrong |
| Registered, but inbound calls never arrive | The carrier sends from an address not in **Carrier hosts** or **Extra source addresses**, so the firewall drops it; or NAT isn't forwarding the trunk port |
| Outbound calls get `403` or `401` loops from the carrier | IP trunk: the carrier hasn't allow-listed your public address. Registration trunk: the carrier wants a different auth username or from user |
| One-way audio, or calls drop after about 30 seconds | Missing **Public address** behind NAT; RTP range not forwarded; DTMF or codec mismatch on early media |
| "SRTP needs the TLS transport" when saving | SRTP is on with UDP or TCP |
| Calls fail when a handset uses AMR and transcoding is off | No shared codec; turn **AMR transcoding** back on |
| Inbound calls reach the gateway but are refused | The DID is not mapped and isn't any subscriber's MSISDN. See [DIDs](/docs/pstn/dids) |

## See also

- [Numbering and routes](/docs/pstn/numbering-and-routes): which numbers go to which carrier
- [DIDs](/docs/pstn/dids): inbound numbers and caller ID
- [Firewall](/docs/network/firewall): the `@carriers` set
- [Service addresses](/docs/network/service-addresses): which interface faces carriers
- [Troubleshooting](/docs/operations/troubleshooting#pstn-calls-fail)
