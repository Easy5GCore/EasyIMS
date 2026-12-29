---
title: DNS and naming
summary: The 3GPP names EasyIMS derives from your PLMN, the zones its DNS server publishes, and how to let the packet core resolve them.
order: 7
routes: [/ims]
settings: ["subst:NETWORKNAME", "subst:HOSTNAME", "define:NETWORKNAME*", "define:EXTRA_HOME_REALMS", "define:HOME_DOMAINS_RE", "define:EXTRA_DOMAIN_*", "modparam:ims_icscf:cxdx_home_realms", "modparam:ims_auth:cxdx_home_realms", "modparam:ims_registrar_scscf:cxdx_home_realms", "define:HOSTNAME*", "define:URI", "define:ICSCF_URI", "yaml:hss.OriginHost", "yaml:hss.OriginRealm", "yaml:hss.MCC", "yaml:hss.MNC"]
tags: [dns, bind, named, zone, naptr, srv, fqdn, home domain, additional home domain, second plmn, realm, 3gppnetwork.org, mcc, mnc, plmn, hosts, resolved]
---

IMS functions find each other by name: SIP URIs carry domain names, Diameter routes by realm and
host identity, and SIP servers are located with DNS NAPTR and SRV records. EasyIMS derives every
name from your PLMN identity and publishes them with its own DNS server.

![The names EasyIMS publishes](img/ims-dns-names.svg "Three zones derived from the PLMN, each with the records of its functions, served by BIND on the appliance.")

## Concepts

### The home network domain

3GPP TS 23.003 builds network names from the PLMN identity under `3gppnetwork.org`, with the MNC
written as three digits:

| Name | Form | For PLMN 001/01 |
|---|---|---|
| IMS home domain | `ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org` | `ims.mnc001.mcc001.3gppnetwork.org` |
| EPC realm | `epc.mnc<MNC>.mcc<MCC>.3gppnetwork.org` | `epc.mnc001.mcc001.3gppnetwork.org` |
| 5GC domain | `5gc.mnc<MNC>.mcc<MCC>.3gppnetwork.org` | `5gc.mnc001.mcc001.3gppnetwork.org` |

A phone without an ISIM derives its home domain this way from its IMSI, and registers to
`sip:ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org`. That is why the IMS domain normally follows the rule.

### SIP and Diameter in DNS

- **SIP** (RFC 3263) locates the server for a domain with a NAPTR record (which transports are
  offered), then SRV records (which host and port), then A or AAAA records.
- **Diameter** (RFC 6733) uses the realm to route requests, and can locate a realm's servers
  with `_diameter._tcp` SRV records. Each node has a host identity (`Origin-Host`) that its peers
  must know.

## How EasyIMS does it

### Derived names

From MCC and MNC, EasyIMS derives the IMS domain, the EPC realm and the 5GC domain, and from them a
name for every function:

| Name | Function | Address |
|---|---|---|
| `<IMS domain>` | The home domain itself | P-CSCF address |
| `pcscf.<IMS domain>` | P-CSCF; also its Diameter identity | P-CSCF address |
| `icscf.<IMS domain>` | I-CSCF | `127.0.1.1` |
| `scscf.<IMS domain>` | S-CSCF | `127.0.1.2` |
| `hss.<IMS domain>` | HSS; also its Diameter identity | `127.0.1.3` |
| `ims-agw.<IMS domain>` | rtpengine's control interface | `127.0.0.1` |
| `ibcf.<IMS domain>` | PSTN gateway, when PSTN is on | `127.0.1.4` |
| `smsc.<IMS domain>` | SMSC, when SMS over IMS is on (the default) | its address (`127.0.1.5` for the built-in one) |
| `tas.<IMS domain>` | MMTel TAS when MMTel is on, else an external application server when its address is set | `127.0.1.6`, or its address |
| `conf.<IMS domain>` | Conference URIs, when MMTel conferencing is on | the TAS address |
| `xcap.<IMS domain>`, `xcap.ims.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org` | Ut (XCAP root), when MMTel and Ut are on | the Ut address |
| `pcrf.<EPC realm>` (or the identity you set) | PCRF, when Rx is on | PCRF address |
| `ocs.<EPC realm>` | OCS, when its address is set | its address |
| `chfgw.<IMS domain>`, or the OCS peers' names | Online charging: the Ro-to-Nchf gateway, or the OCS peers set on the Charging page | `127.0.1.8`, or each peer's address |
| `scp.<5GC domain>` | SCP, when N5 is on | SCP address |
| `pcf.<5GC domain>` | PCF, when its address is set | its address |

The configurations refer to functions by these names: the P-CSCF sends registrations to
`icscf.<IMS domain>`, the CSCFs peer with `hss.<IMS domain>`, the HSS gives out
`sip:scscf.<IMS domain>:6060`, and so on. Only listen and bind addresses stay numeric.

### Two ways to resolve them

**DNS server (BIND)**, the default. BIND on the appliance is authoritative for the three zones and
nothing else: no recursion and no forwarding. (With MMTel's Ut on it also serves a fourth,
`ims.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org`, the zone of the 3GPP XCAP root name.) It answers on
`127.0.0.1` (and `::1`), plus any address you add. The host's resolver (`systemd-resolved`) sends only these zones to it;
everything else goes to the host's normal DNS servers. Besides the A records, the IMS zone has:

- NAPTR records at the apex for SIP over UDP and TCP, pointing to `_sip._udp` and `_sip._tcp` SRV
  records for the **I-CSCF**, the entry of the home domain;
- SIP SRV records for each SIP function (P-CSCF, I-CSCF, S-CSCF, and the TAS, SMSC, PSTN gateway and
  conference URIs when they are on);
- a `_diameter._tcp` SRV record for the HSS.

The EPC zone has `_diameter._tcp` for the PCRF when the Rx realm is the EPC realm; the 5GC zone has
`_http._tcp.scp` for the SCP. Zone serials change only when the content changes, and BIND checks
the zones before every deploy.

**/etc/hosts.** Every name is written into a managed block of `/etc/hosts` and BIND isn't started.
Nothing outside the host can resolve the names. Use it only when you can't run a DNS server. The block can be read and edited in Advanced mode on the **Hosts file** section of **Configuration → DNS (BIND)**.

In BIND mode, names outside the three zones (for example the Open5GS default PCRF identity
`pcrf.localdomain`) still go into the `/etc/hosts` block, so the P-CSCF can resolve them.

## Options in the interface

These are in **IMS setup, step 1 (Network identity)**.

### Network identity

| Option | Default | What it does |
|---|---|---|
| MCC | `001` | Mobile country code, exactly 3 digits. Also the HSS's MCC. |
| MNC | `01` | Mobile network code, 2 or 3 digits; padded to 3 in names. Also the HSS's MNC. |
| IMS domain | derived | The home domain; used in every SIP URI, the CSCFs' names and Diameter realm, and the subscribers' identities. |
| EPC realm | derived | The packet core's Diameter realm: default PCRF identity and realm, OCS name. |
| 5GC domain | derived | Names of 5G core functions (SCP, PCF). |

The three must all differ. Values are stored in lower case.

### Additional home domains

The packet core may serve SIMs of more than one PLMN (for example 001-01 and 315-010). A SIM
without an ISIM derives its home domain from its own IMSI, so a 315-010 SIM registers as
`sip:<IMSI>@ims.mnc010.mcc315.3gppnetwork.org`. The **Additional Home Domains** card adds one home
domain per further PLMN (at most three):

| Option | Default | What it does |
|---|---|---|
| MCC | none | The PLMN's mobile country code, 3 digits. |
| MNC | none | Its mobile network code, 2 or 3 digits as on the SIM: `01` and `010` are different PLMNs. It decides which IMSIs belong to the domain. |
| Home Domain | derived | `ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org`; set it only when these SIMs' ISIM names another domain. |

The same P-, I- and S-CSCF, HSS and services serve every home domain:

- each domain gets its own zone with the same records as the IMS domain (NAPTR, SIP and
  `_diameter._tcp` SRV, the CSCF, HSS, TAS, SMSC and PSTN gateway names), and with Ut on its pub
  zone with `xcap.<pub zone>`; they are published to EasyDNS with the IMS zone;
- the I-CSCF and S-CSCF send the Cx requests (UAR, LIR, MAR, SAR) about an identity in the domain
  with that domain as Destination-Realm, and IMS AKA uses the realm the phone registers in;
- pyHSS's default iFC gives a subscriber its identities in the home domain of its IMSI's PLMN;
- a number reaches its subscriber from any home domain: the S-CSCF moves the Request-URI to the
  domain the callee registered in.

A PLMN can't be the primary one or another's, and two PLMNs whose IMSIs can't be told apart (such
as 001-01 and 001-010) are refused. The conference focus, voicemail and MMS names stay in the IMS
domain.

On the packet core (EasyOpen5GS), each of these PLMNs must be an **Additional PLMN with IMS on**
(Core setup → Identity → Additional PLMNs), which needs the core's EasyIMS settings on and offers
the PLMN the ims APN (and xcap). The core takes a domain's DNS zones from EasyIMS only while IMS is
on for its PLMN: until then it refuses the publication (`link.dns_zone_foreign`). EasyIMS then publishes again
once without the refused additional zones, so the primary domain's records keep updating; the DNS
page shows "Partly Published" with the zones left out, and the card shows which home domain the
core refused. A refused zone of the primary domain still fails the whole publication. The PLMN's SIMs also need the ims APN in their
subscriber profile on the core.

> [!CAUTION]
> Changing the MCC, MNC or IMS domain after subscribers registered changes their identities and
> every name in the configuration. Phones must re-register, and phones without an ISIM keep
> deriving the domain from their IMSI: keep the derived domain unless you have a reason.

### Name resolution

| Option | Default | What it does |
|---|---|---|
| DNS server (BIND) / /etc/hosts | DNS server (BIND) | How names are published, as described above. |
| Also answer on | none | Extra addresses BIND answers on, comma-separated, for example so the packet core can query the zones. `127.0.0.1` is always used and can't be listed. |
| Record TTL (s) | 3600 (60 to 604800) | The TTL of every record. |

The card shows every name, its address, and where it is published. Functions whose address isn't
set yet (PCRF, SCP, PCF, OCS, SMSC) get their names once you enter the address.

## DNS for the packet core

Phones don't need EasyIMS's zones: they get the P-CSCF address in the PCO, and the SMF gives them
its own DNS servers. The packet core may want them, though, to use `pcscf.<IMS domain>` instead of
an address. The **DNS on the packet core** card of the Packet core page offers:

- **Delegate the zone**: records to add to the parent zone (`mnc<MNC>.mcc<MCC>.3gppnetwork.org`)
  that delegate `ims` to EasyIMS.
- **Forward the zone**: configuration snippets for BIND, dnsmasq and Unbound on the core's server.
- **Copy the records**: the records the core needs, to add to its own zone.

Delegation and forwarding need an **Also answer on** address the core can reach. The I-CSCF,
S-CSCF and HSS listen on loopback addresses inside the host; don't publish them to the core.

## Best practices

- **Keep the derived names.** They match what phones derive from their SIM and what 3GPP tooling
  expects.
- **Use BIND mode.** It gives SIP and Diameter the SRV records they look for, and Health checks
  every name against BIND.
- **Add an "Also answer on" address only when the core needs it**, and only on the network that
  faces the core. The firewall opens DNS on exactly those addresses.
- **Use the same names on both sides of Diameter.** The PCRF identity and realm in EasyIMS must
  equal what the PCRF calls itself.

## Common mistakes

| Symptom | Likely cause |
|---|---|
| Health shows a name with a wrong or missing address | A function's address isn't set yet, or a deploy hasn't run since it changed. |
| The core can't resolve `pcscf.<IMS domain>` | No "Also answer on" address reachable from the core, or the delegation or forwarding isn't in place. |
| Phones register to an unexpected domain | The SIM's ISIM carries another home domain, or the IMS domain was changed from the derived one. |
| Rx peer never connects after changing the PCRF identity | The new identity isn't resolvable; check it appears in the names table. |

## See also

- [IMS architecture](/docs/ims/architecture)
- [Packet core integration](/docs/ims/packet-core-integration)
- [Interfaces and addresses](/docs/network/interfaces-and-addresses)
- [Firewall](/docs/network/firewall)
