---
title: IMS architecture
summary: The IMS functions, the interfaces between them, and the services, addresses and ports EasyIMS runs them on.
order: 1
routes: [/ims]
settings: ["core:listen", "core:alias", "define:TCP_PROCESSES", "define:DB_URL", "define:SQLOPS_DBURL", "ini:mysqld.*"]
tags: [cscf, p-cscf, i-cscf, s-cscf, hss, reference points, gm, mw, cx, kamailio, pyhss, services, ports]
---

IMS splits a voice service into a handful of functions with well-defined interfaces between them.
Knowing which function does what makes every other page, and every SIP trace, easier to read.

![The IMS functions in EasyIMS and their neighbours](img/ims-architecture.svg "Phones reach the P-CSCF through the packet core; the CSCFs, the HSS, rtpengine and the PSTN gateway run on the appliance.")

## The functions

### P-CSCF: the phone's first hop

The Proxy-CSCF is the only IMS function a phone talks to. The packet core tells the phone its
address. The P-CSCF:

- terminates the **Gm** interface: SIP from the phone, protected by IPsec security associations
  that it sets up during registration;
- asserts the caller's identity (`P-Asserted-Identity`) so the rest of the network can trust it;
- anchors the call's media through the media relay, rewriting the SDP;
- asks the packet core's policy function for a voice bearer for each call, over **Rx** (to a PCRF)
  or **N5** (to a PCF);
- notices when a phone disappears, through the policy function or its own keep-alives.

### I-CSCF: the door of the home domain

The Interrogating-CSCF is where SIP for the home domain enters. On a REGISTER it asks the HSS which
S-CSCF should serve the user (**UAR**); on a call to a user it asks which S-CSCF serves them now
(**LIR**). It holds no per-user state.

### S-CSCF: registrar and router

The Serving-CSCF is the heart of the core. It:

- authenticates registrations with IMS AKA, using vectors from the HSS (**MAR**);
- downloads the user's profile at registration (**SAR**) and keeps the registration;
- applies the user's **initial filter criteria** (iFC), which send matching requests to application
  servers over **ISC**;
- routes calls: to the callee's S-CSCF through the I-CSCF, or off-net to the PSTN gateway, acting as
  the breakout control function (BGCF).

### HSS: who the subscribers are

The Home Subscriber Server holds the subscriber's identities, SIM keys and service profile, and
answers the CSCFs over the Diameter **Cx** interface. It can also serve application servers over
**Sh**. See [Subscribers and the HSS](/docs/ims/subscribers-and-hss).

### TAS: supplementary services

The telephony application server gets the registrations and calls that the S-CSCF's filter
criteria send it over **ISC**, and applies the subscriber's supplementary services: forwarding,
barring, caller ID, Do Not Disturb. Phones change their settings over **Ut** (XCAP). EasyIMS's own
TAS runs when MMTel is turned on; see [MMTel supplementary services and Ut](/docs/ims/mmtel).

### Media relay, PSTN gateway

Media does not pass through the CSCFs. The P-CSCF steers it through **rtpengine**, which relays RTP
between the parties (see [Calls and media](/docs/ims/calls-and-media)). Calls to and from the public
network go through an **Asterisk** gateway that plays the roles of the interconnection and media
gateway functions (IBCF, MGCF) toward SIP carriers (see the [PSTN overview](/docs/pstn/overview)).

## Reference points

| Name | Between | Protocol | In EasyIMS |
|---|---|---|---|
| Gm | Phone and P-CSCF | SIP over UDP or TCP, in IPsec | P-CSCF address, port 5060; protected ports from 5100 and 6100 |
| Mw | CSCF and CSCF | SIP | Loopback addresses inside the host |
| Cx | I-CSCF or S-CSCF and HSS | Diameter | `hss.<domain>`, port 3868, inside the host |
| Rx | P-CSCF and PCRF | Diameter | From `pcscf.<domain>` port 3871 to the PCRF |
| N5 | P-CSCF and PCF | HTTP/2 (Npcf_PolicyAuthorization) | Through the SCP, port 7777 |
| ISC | S-CSCF and application server | SIP | Toward the MMTel TAS (`tas.<domain>`) when MMTel is on, and the SMSC (`smsc.<domain>`, built-in or external) when SMS over IMS is on |
| Sh | Application server and HSS | Diameter | Supported by pyHSS; nothing in EasyIMS uses it |
| Ro | S-CSCF (and the built-in SMSC) and OCS | Diameter | Toward your OCS, or EasyIMS's Ro-to-Nchf gateway for a CHF, when online charging is on (see [Charging](/docs/ims/charging)) |
| ng | P-CSCF and rtpengine | rtpengine control protocol | `127.0.0.1:2223` |

## How EasyIMS runs them

Each function is a separate systemd service with its own configuration, database and log. Only the
P-CSCF, the media relay and the PSTN gateway's carrier side face the network; the I-CSCF, S-CSCF
and HSS listen on loopback addresses inside the host.

| Service | Function | Listens on (defaults) |
|---|---|---|
| `kamailio-pcscf` | P-CSCF | The P-CSCF address: SIP 5060 UDP and TCP, IPsec ports, Diameter 3871 |
| `kamailio-icscf` | I-CSCF | `127.0.1.1`: SIP 4060, Diameter 3869 |
| `kamailio-scscf` | S-CSCF | `127.0.1.2`: SIP 6060, Diameter 3870 |
| `pyhss-hss`, `pyhss-diameter`, `pyhss-api` | HSS | `127.0.1.3`: Diameter 3868; provisioning API on `127.0.0.1:8080` |
| `rtpengine-daemon` | Media relay | The media address: UDP 20000 to 30000; control on `127.0.0.1:2223` |
| `asterisk` | PSTN gateway | `127.0.1.4` toward the IMS; each carrier's own address and port |
| `kamailio-tas` | MMTel TAS (when on) | `127.0.1.6`: SIP 5060 |
| `easyims-mmtel` | MMTel service logic and Ut (when on) | `127.0.0.1:9166`; Ut on the P-CSCF address, HTTP 80 |
| `asterisk-conference` | Conference focus (when conferencing is on) | `127.0.1.7`: SIP 5060; ARI on `127.0.0.1:8089` |
| `vectorcore-smsc` | Built-in SMSC (when SMS over IMS uses it; on by default) | `127.0.1.5`: SIP 5060, Diameter 3868; API and SMPP on `127.0.0.1` |
| `easyims-chfgw` | Ro-to-Nchf charging gateway (when charging uses a CHF) | `127.0.1.8`: Diameter 3868; status on `127.0.0.1:9167` |
| `asterisk-voicemail` | Voicemail (when voicemail is on) | `127.0.1.9`: SIP 5060; easyims-mmtel's message-waiting listener on `127.0.1.9:5062` |
| `named` | DNS | `127.0.0.1:53`, plus any address you add |
| `mariadb`, `redis-server` | State | Local only |

The Kamailio instances (three, four with the MMTel TAS) run from the same Kamailio packages with a
configuration per role. The three CSCFs also load IMS modules that EasyIMS compiles at install time:
the P-CSCF's from upstream source, and patched builds of some of the packaged ones (see
[Registration and security](/docs/ims/registration-and-security#why-easyims-builds-its-own-p-cscf-modules)).

**State.** MariaDB holds one database per CSCF (registrations, dialogs, the I-CSCF's S-CSCF list),
the HSS database and EasyIMS's own database. Redis carries pyHSS's internal messages. Neither listens
beyond the host.

**Names.** Every function has a DNS name under the IMS domain (`pcscf.`, `icscf.`, `scscf.`,
`hss.` and so on) and the configurations refer to each other by name. Only listen addresses stay
numeric. See [DNS and naming](/docs/ims/dns-and-naming).

**Management.** The API serves this interface on HTTPS, runs jobs and keeps the audit log; a small
privileged agent applies files, network changes and service actions on its behalf. Metrics go to a
local Prometheus and Grafana, logs to the system journal.

## Options in the interface

These live in **IMS setup**. Each is written into the component configurations; under
Configuration they show a "wizard" badge, meaning the next run of the wizard writes the wizard's
value back.

### Internal addresses (step 2)

The I-CSCF, S-CSCF and HSS addresses and ports. Defaults are in the table above.

| Option | Default | When to change |
|---|---|---|
| I-CSCF address, SIP port, Diameter port | `127.0.1.1`, 4060, 3869 | Only to avoid a clash with something else on the host. |
| S-CSCF address, SIP port, Diameter port | `127.0.1.2`, 6060, 3870 | Same. |
| HSS address, Diameter port | `127.0.1.3`, 3868 | Same. |
| P-CSCF Diameter port | 3871 | If your PCRF expects another port; it appears in the PCRF peer snippet. |

The wizard refuses two services on the same address and port.

> [!NOTE]
> The P-CSCF sends every REGISTER to `icscf.<IMS domain>` on the I-CSCF SIP port, and the site's DNS
> resolves that name to the I-CSCF address, so a changed I-CSCF address or port takes effect at the
> next deploy.
> <!-- verify: P-CSCF route[REGISTER_CONTINUE] sets $du = ICSCF_URI, sip:icscf.<domain>:<ICSCF.Port> (pcscf.cfg.tmpl, register.cfg) -->

### Database (step 1)

| Option | Default | What it does |
|---|---|---|
| Connection limit | 1000 (200 to 100000) | MariaDB `max_connections`. The P-CSCF alone uses about 110 connections. Raised live on deploy, without a restart. |

### Registration workers (step 4)

| Option | Default | What it does |
|---|---|---|
| P-CSCF TCP workers | 8 (1 to 64) | Processes reading SIP over TCP at the P-CSCF. |
| S-CSCF TCP workers | 3 (1 to 64) | The same for the S-CSCF. |

Raise the P-CSCF value when many phones use TCP, which most VoLTE phones do once a SIP message
exceeds the UDP size limit.

### Application server (step 4)

| Option | Default | What it does |
|---|---|---|
| AS address | empty | Publishes the name `tas.<domain>` for an external telephony application server. |
| AS port | 5060 | Its SIP port. |

> [!NOTE]
> These fields only publish the DNS name of an external server (and label it in the SIP trace).
> EasyIMS's default filter criteria send nothing to it; only an iFC that names `sip:tas.<domain>`
> would. For supplementary services turn on the built-in TAS on the [MMTel services](/mmtel) page
> instead, which needs these fields empty.
> <!-- verify: AS fields only create tas.<domain> (dns.go); MMTel validation refuses them when on -->

## Best practices

- **Leave the internal addresses alone.** The loopback design keeps the I-CSCF, S-CSCF and HSS
  unreachable from outside, which is both simpler and safer.
- **Give the P-CSCF and media addresses to an interface on the path from the UPF**, not to the
  management network. See [Service addresses](/docs/network/service-addresses).
- **Change values in the wizard, not by hand,** when the wizard owns them. Hand edits under
  Configuration are kept and merged, but the wizard's next run writes its own value back for the
  settings marked "wizard".
- **Watch Health after every deploy.** It checks each service, the DNS names and the Diameter peers.

## Common mistakes

- **Expecting call forwarding without MMTel**: supplementary services need the TAS turned on and
  deployed, and the phones registered again (see [MMTel](/docs/ims/mmtel)).
- **Exposing the HSS or S-CSCF** by moving them to a real interface "for monitoring": use the
  metrics and logs instead.
- **Reading a ladder with one CSCF per function as two machines.** In EasyIMS the originating and
  terminating S-CSCF of a call between two of your subscribers are the same service.

## See also

- [Registration and security](/docs/ims/registration-and-security)
- [Calls and media](/docs/ims/calls-and-media)
- [DNS and naming](/docs/ims/dns-and-naming)
- [Observability](/docs/operations/observability)
