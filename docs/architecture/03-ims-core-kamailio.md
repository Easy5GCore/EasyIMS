# IMS core: Kamailio deployment architecture

> **Amended (2026-12-14).** Later ADRs change this Phase 0 design; where they disagree, the ADR wins:
> - [ADR-0022](../decisions/0022-align-with-reference-vm103.md):
>   - Ubuntu's Kamailio 6.0.x with the VM 103 routing scripts;
>   - MariaDB;
>   - units `kamailio-pcscf`, `kamailio-icscf` and `kamailio-scscf`;
>   - internal addresses `127.0.1.1` (I-CSCF) and `127.0.1.2` (S-CSCF).
> - [ADR-0024](../decisions/0024-pcscf-modules-from-upstream-master.md): the P-CSCF modules are built from upstream master, and P-CSCF contacts survive restarts. The same host build makes patched copies of other modules (`ims_auth`, `auth`, `cdp`, `nghttp2`, `ims_registrar_scscf`, `ims_usrloc_scscf`, `ims_dialog`, `ims_charging`); the patch list is in `packaging/kamailio/README.md`.
> - [ADR-0029](../decisions/0029-mmtel-tas-ut-own-xcap.md): the `tas` instance is `kamailio-tas`, which asks `easyims-mmtel` for each call's decision; there is no projection table.
> - [ADR-0025](../decisions/0025-pstn-asterisk-gateway.md):
>   - **there is no `sbc` instance**: the S-CSCF is the BGCF and hands PSTN calls to an Asterisk gateway at `ibcf.<domain>` (`127.0.1.4:5060`);
>   - emergency numbers are refused at the S-CSCF;
>   - there is no ENUM.
> - [ADR-0009](../decisions/0009-policy-rx-n5.md#amendment-2026-12-12-n5-as-built): N5 is the P-CSCF script client, with a registration session and an `nghttp2` notification listener.
>
> The `sbc`, N5, authentication and TAS text below is corrected in place.

- **Status:** Phase 0 design, amended as above. Built for the P-, I- and S-CSCF. The `tas` instance is built per [ADR-0029](../decisions/0029-mmtel-tas-ut-own-xcap.md) (`kamailio-tas` on `127.0.1.6:5060`; iFC priorities 30, 40, 45 and 50). Verified on real phones in the dev lab on 2026-12-13 and 14 ([lab baseline](../../test/lab/vms/BASELINE-2026-12-13.md)): registration with IPsec and with AKAv2-MD5, and calls with Rx and N5 QoS. 5G↔5G and the [final acceptance test](../testing/final-acceptance-test.md) are still to run
- **Date:** 2026-12-10
- **Evidence:** research notes 01-kamailio-ims.md, 03-diameter.md and 10-supporting-services.md (local, not published)
- **Decision:** [ADR-0002](../decisions/0002-kamailio-instance-per-role.md)

## 1. Recommendation in one paragraph

Run **one Kamailio 6.1.x process per role**: P-CSCF, I-CSCF, S-CSCF, TAS and SBC. *(As built: Ubuntu's 6.0.x for the P-, I- and S-CSCF. The TAS is built (ADR-0029), and there is no SBC.)* Each runs as its own instance of an EasyIMS-owned systemd template unit, under its own system user, with its own config directory, runtime directory, RPC socket, Diameter identity and memory limits.
- **Packages:** deb.kamailio.org `kamailio61`, mirrored into the EasyIMS APT snapshot. The Ubuntu archive is too old (5.7.4 on noble, 6.0.5 on resolute). *(As built: Ubuntu 26.04's 6.0.5, held, with the modules that needed fixes rebuilt on the host from Ubuntu's source or upstream master; ADR-0022, ADR-0024.)*
- **Routing logic:** native `kamailio.cfg`, not KEMI. The IMS modules export almost nothing to KEMI, and their async Diameter calls resume only into native `route[]` blocks.
- **What EasyIMS manages:** the whole config of each role, kept in its normal location: the main cfg, `listen` sockets, `cdp` XML and DB tables. EasyIMS ships a tested default routing script per role. Every parameter is a GUI setting, and the route code can be edited in Advanced mode. Upgrades three-way merge the admin's edits ([ADR-0014](../decisions/0014-configuration-engine.md)).

Every reference deployment runs separate instances per role: docker_open5gs, Kamailio's `misc/examples/ims` and the Open5GS VoLTE tutorial. The modules make the split hard to avoid anyway: `ims_usrloc_pcscf` and `ims_usrloc_scscf`, and the two registrar modules, are role-specific. The UI presents each role as its own network function regardless.

## 2. Instance layout (defaults; every value comes from the bindings model)

| Instance | SIP sockets | Diameter (cdp) | Identity / realm | DB | Extra privileges |
|---|---|---|---|---|---|
| `pcscf` | **access**: `<access-addr>:5060` UDP+TCP, IPsec client/server ports `5100–5131`/`6100–6131`. **core**: `127.0.10.13:5060` | Acceptor on the Rx binding `:3871`. Peers: the core's PCRF (VoLTE) | `pcscf.<ims-domain>` / `<ims-domain>` | None (`db_mode=0`) | `CAP_NET_ADMIN`, `CAP_NET_RAW` (xfrm/IPsec) |
| `icscf` | `127.0.10.11:4060` | `127.0.10.11:3869` → pyHSS | `icscf.<ims-domain>` | PostgreSQL `kamailio_icscf` (`s_cscf`, `s_cscf_capabilities`, `nds_trusted_domains`) | none |
| `scscf` | `127.0.10.12:6060` | `127.0.10.12:3870` → pyHSS | `scscf.<ims-domain>` | None (`db_mode=0`) | none |
| `tas` | `127.0.10.31:5065` | Optional Sh → pyHSS (Phase 5, if needed) | `tas.<ims-domain>` | PostgreSQL `easyims_tas` (projection of service settings). *As built: none; each initial INVITE asks `easyims-mmtel` (ADR-0029)* | none |
| ~~`sbc`~~ | *Not built (ADR-0025).* PSTN calls leave the S-CSCF through dispatcher set 1 to the Asterisk gateway, `ibcf.<domain>` on `127.0.1.4:5060`. Carriers terminate on the gateway | — | — | — | — |

*As built (ADR-0022): the P-CSCF's and S-CSCF's registrations are written through to MariaDB (`db_mode=1`), so they survive restarts; the I-CSCF reads its tables from MariaDB too.*

Notes:
- **Ports.** The ports are kept distinct (4060/6060/5065/5080) even though each NF has its own loopback address. That way a future "single private address" distributed layout still works, and traces stay easy to read.
- **Address range.** `127.0.10.0/24` avoids systemd-resolved's `127.0.0.53/54` and Debian's `127.0.1.1`. The wizard also checks for collisions with live listeners (`ss`).
- **IPv6.** Every internal NF also gets a ULA /128 on the dummy `ims0` interface. The P-CSCF access leg can be dual-stack. IPv6 behaviour of `ims_ipsec_pcscf` and `ims_qos` must be verified in Phase 3 (risk R-07). *(As built: no `ims0`, and the CSCF addresses are IPv4 only; IMS setup refuses an IPv6 one.)*
- **The P-CSCF is dual-homed.** Its access leg must not be loopback: packets arriving from the UPF tun to 127/8 are martian.
  - The core leg sits on loopback, and the internal `pcscf.<ims-domain>` DNS name resolves to the core leg. UEs never resolve it: they get the access address in PCO.
  - Socket selection uses `force_send_socket()` per direction instead of `mhomed=1`, which costs a route lookup per message.

## 3. Name resolution and routing between CSCFs

- **BIND zone.** The internal BIND serves `<ims-domain>` with A/AAAA records for every internal FQDN (`pcscf`, `icscf`, `scscf`, `hss`, `tas`, `sbc`, `conf-factory`, `xcap`; *as built, `ibcf` with its SRV record replaces `sbc` (ADR-0025), and `smsc`, `conf` and the `xcap` names are added while SMS, MMTel and Ut are on*) and the SIP NAPTR/SRV records for the domain, which point at the I-CSCF. Kamailio resolves through the systemd-resolved stub. Only `~<ims-domain>` is routed to BIND; normal DNS is untouched.
- **P-CSCF → I-CSCF.** The P-CSCF reaches the I-CSCF through the home-domain NAPTR/SRV records, the same way docker_open5gs does. A generated `#!define` fallback holds the I-CSCF URI directly, and the "DNS-less mode" health check uses it.
- **S-CSCF selection.** The I-CSCF takes the S-CSCF name from UAA/LIA (pyHSS returns the configured S-CSCF) and its `s_cscf` capability rows.
- **Diameter peer FQDNs.** `cdp` resolves peer FQDNs with `getaddrinfo`; `<Peer>` has no IP attribute.
  - FQDNs inside the IMS domain go through BIND.
  - Peers outside it, typically `pcrf.localdomain`, which Open5GS uses by default, go in an **EasyIMS-managed block in `/etc/hosts`**. The agent writes it between fixed markers, and it is rendered from the integration model.

## 4. Authentication

- **IMS-AKA.** `ims_auth` with **Digest-AKAv1-MD5**, which the S-CSCF requests explicitly. docker_open5gs falls back to MD5, which pyHSS answers by returning the stored Ki as the "password"; EasyIMS does not allow that.
  - AKAv2 runs through the AKAv1 code path, so it is unsupported. *(As built: a phone that asks for Digest-AKAv2-MD5 (RFC 4169) is challenged with it, using a vector from pyHSS patch 0007; setting `scscf.allow_akav2`, "Accept AKAv2-MD5 phones", on by default. Verified with a Samsung on 2026-12-14.)*
  - SQN resync (AUTS) is handled with `ims_www_resync_auth` and pyHSS's resync.
- **IMPI.** It must be `<IMSI>@<ims-domain>`, a pyHSS constraint (research note 02-hss-pyhss.md, local). This matches what USIM-only UEs derive anyway (TS 23.003 §13.3).
- **SIP-digest clients** (softphones, test tools without AKA) are **disabled by default**. If a later release enables them, it needs separate digest credentials, which means a pyHSS change upstream. They must never reuse Ki.
- **Logging hazard.** `ims_auth` logs the expected response and HA1 at INFO. EasyIMS pins that module's log level to NOTICE through the `debugger` module's per-module levels, and it adds a journald-side redaction check to the diagnostics suite. *(As built: EasyIMS builds `ims_auth` and `auth` with patches 0003 and 0004, which log only the outcome.)*

## 5. IPsec (sec-agree)

- **Default.** IPsec is on for the UE access leg, as IR.92 handsets expect. Integrity protection is mandatory and encryption is optional (TS 33.203).
- **Without IPsec.** "Allow non-IPsec registration" is a P-CSCF setting, off by default. It is needed for SIPp-based diagnostics and some softphones. Diagnostics use a dedicated test-UE source address so the exception stays narrow. *(As built: no such setting. A REGISTER without `Security-Client` is handled as plain SIP even with IPsec on, as on VM 103; some Samsung phones register that way with AKAv2-MD5.)*
- **Restart behaviour.** A P-CSCF restart wipes all SAs in 6.1.x, so every UE must re-register.
  - The UI marks every P-CSCF change that needs a restart as "**disruptive: all UEs re-register**" and lets the admin schedule it.
  - The config engine batches pending P-CSCF changes.
  - *As built (ADR-0024): the modules from upstream master take the stored contacts' tunnels over at start, so UEs stay registered across a P-CSCF restart, and after it the P-CSCF NAT-pings only contacts that are still registered.*
- **No NAT traversal.** The P-CSCF access address must be reached without NAT, which the integration checklist verifies.

## 6. iFC, ISC and the TAS

EasyIMS renders the iFC XML for each **subscriber profile** into pyHSS's Jinja2 template path ([04](04-hss-and-diameter.md), [11](11-subscriber-provisioning.md)). The standard set:

| Priority | Trigger | AS | DefaultHandling |
|---|---|---|---|
| 0 | REGISTER (third-party registration) | `sip:tas.<ims-domain>:5065` | SESSION_CONTINUED |
| 10 | SessionCase 0 (originating), INVITE / MESSAGE | TAS | SESSION_CONTINUED |
| 20 | SessionCase 1 (terminating, registered), INVITE | TAS | SESSION_CONTINUED |
| 30 | SessionCase 2 (terminating, unregistered), INVITE | TAS | SESSION_CONTINUED |

*As built: one site-wide default iFC (`internal/ims/templates/pyhss/default_ifc.xml.tmpl`) for every subscriber. With SMS on: priority 10, REGISTER to the SMSC, and 20, MESSAGE to the SMSC. With MMTel on: 30, REGISTER to the TAS; 40, originating INVITE; 45, SUBSCRIBE or REFER to a conference URI; 50, terminating INVITE, registered and unregistered. All with SESSION_CONTINUED.*

- **Conference factory.** It is a PSI (`sip:conf-factory.<ims-domain>` or `sip:mmtel@conf-factory.<ims-domain>`), routed by the S-CSCF to the conference focus.
- **Known gap.** Kamailio has no "originating after diversion" session case, so a diverted call re-enters as an originating session of the diverting user. The TAS script must handle that, and Phase 5 tests it (risk R-12).

## 7. Policy hooks in the P-CSCF

- **VoLTE.** `ims_qos` sends an Rx AAR to the core's PCRF on INVITE/answer and an STR on teardown. It is optional per deployment.
  - When Rx is down, the UI shows **"VoLTE QoS degraded"**. Calls still proceed on the QCI 5 bearer unless the admin sets "require QoS" to reject them with 503.
  - The SDP the P-CSCF sees after rtpengine has rewritten it must produce correct flow descriptions. This needs pcap verification in Phase 8 (risk R-15). *(Seen working on real phones on 2026-12-13: every 4G leg got its QCI 1 dedicated bearer.)*
- **VoNR.** N5 through upstream `ims_qos_n5` (Kamailio PR #5068). It ships when the module is released, and until then only as a documented patch on an EasyIMS-built package ([ADR-0009](../decisions/0009-policy-rx-n5.md)).
  - *As built (ADR-0022 and the [ADR-0009 amendment](../decisions/0009-policy-rx-n5.md#amendment-2026-12-12-n5-as-built)):* the P-CSCF script sends N5 requests through the SCP.
  - At each REGISTER's 200 OK it creates an application session for the UE's IMS signalling (TS 29.514 §4.2.6.7), kept in htable `n5_reg`, which is persisted across restarts.
  - Every session has its own notifUri, served by Kamailio's `nghttp2` module (h2c) on the N5 notify port.
  - When the PCF terminates a call's session, the call is ended with `Reason: SIP;cause=503`.
  - The P-CSCF's reg-event subscription removes the sessions of UEs the network de-registers.
  - Flow descriptions follow TS 29.214: `permit out` is towards the UE and `permit in` is from the UE. Until `925ae1e` they were reversed, and an iPhone on NR refused the QoS flow; with the fix, the gNB set up the 5QI 1 flow on real 4G↔5G calls (2026-12-13).

## 8. What can change without a restart

*The SBC column is the Phase 0 design: no SBC is built (ADR-0025). Carrier and route changes reload the Asterisk gateway. Changes to its `modules.conf`, `rtp.conf`, `http.conf` or drop-in restart it.*

| Change | P-CSCF | I-CSCF | S-CSCF | TAS | SBC |
|---|---|---|---|---|---|
| Listen addresses/ports, cdp XML, module params | restart (**disruptive** for P; *as built, registrations survive, ADR-0024*) | restart | restart (registrations lost with `db_mode=0`; UEs re-register on their next refresh or via the P-CSCF; *as built, kept in MariaDB, except after a default-iFC change, when the UEs are told to register again*) | restart | restart |
| S-CSCF capability table | — | **restart** (no RPC reload) | — | — | — |
| Dispatcher / carriers, dialplan, uac registrations, permissions | — | — | — | — | RPC reload (`dispatcher.reload`, `dialplan.reload`, `uac.reg_reload`, `permissions.addressReload`) |
| Subscriber service settings | — | — | — | RPC `htable.reload` (*as built: nothing; `easyims-mmtel` reads the current document for each call*) | — |
| Log levels | RPC (`dbg.set_mod_level`, `corex.debug`) | RPC | RPC | RPC | RPC |

Native validation:
- **Before every apply:** `kamailio -c -f <cfg>`. It **does not** run module init or parameter fixups, so it cannot catch Diameter XML, DB or capability errors.
- **After it:** a **canary start**. The new config is started under a throw-away instance name, bound to spare loopback addresses (`127.0.10.2xx`), with no peers. A failed canary blocks the apply.
- **Then:** the real restart, followed by RPC health checks (`core.uptime`, `cdp.list_peers`, `ul*.status`) and rollback on failure.

## 9. Observability per instance

| Interface | How |
|---|---|
| RPC | `jsonrpcs` on a Unix socket `/run/easyims/kamailio-<role>/rpc.sock` (FIFO disabled). Used by easyims-api through the agent's socket ACLs. |
| Metrics | `xhttp_prom` on `127.0.10.<n>:9<port>`, scraped by the in-app collector. |
| Logs | JSON log engine to stderr → journald, with `SYSLOG_IDENTIFIER=kamailio-<role>`. |
| SIP trace | `siptrace` HEPv3 → the in-app collector at `127.0.10.80:9060`, enabled per scope (subscriber, carrier, all) with a time limit. |
| Registrations | `ulpcscf.status`, `ulscscf.showimpu`, `ulscscf.status`. |
| Diameter | `cdp.list_peers`, cdp counters (global and per command). |
| Dialogs / calls | `dlg.list` (TAS/SBC; *no SBC is built, ADR-0025*), `ims_dialog` RPCs (P/S-CSCF). |

*As built (ADR-0022, ADR-0019): `jsonrpcs` on `/var/run/kamailio_<role>/kamailio_rpc.sock`, reached through the agent; `xhttp_prom` on `127.0.0.1` (ports 9161–9163, 9165 for the TAS), scraped by the local Prometheus; logs through syslog to journald, named `pcscf`, `icscf`, `scscf` and `tas`; `siptrace` sends HEP to the collector on `127.0.10.80:9060`.*

## 10. Versions and upgrade path

- **Now:** pin 6.1.x (6.1.6 at the time of writing). IMS development is moving fast on master: IPsec fixes, reg-event for ASs, the N5 module. The 6.1 branch gets few backports.
- **Next:** move to 6.2 in the first EasyIMS release after 6.2.0 ships and passes the e2e suite. CI tests against 6.2 nightlies from Phase 9 onward.
- **Fixes 6.1 lacks:** if a critical fix is missing from 6.1, EasyIMS builds its own Kamailio package from the 6.1 tag plus documented patches (`packaging/kamailio/patches/`, each linked to its upstream PR). It does not fork the routing logic.
- *As built ([ADR-0024](../decisions/0024-pcscf-modules-from-upstream-master.md)): Ubuntu 26.04's Kamailio 6.0.5 packages, held. At install time EasyIMS builds the modules that need fixes from Ubuntu's source package of the installed version, takes the four P-CSCF modules from a pinned upstream master commit, applies its patches `0001`–`0035` and `0040`, and loads the result from `/usr/lib/easyims/kamailio`. Each patch's header says what it fixes and which upstream commit it takes, if any. A Kamailio upgrade is an EasyIMS release step.*
