# Packet core integration: Open5GS first-class, never controlled

- **Status:** Phase 0 design (revised 2026-12-10 after owner clarification). Built:
  - the packet-core profile and the core requirements sheet (`internal/packetcore`), versioned per [ADR-0026](../decisions/0026-confirm-or-rollback-and-version-history.md);
  - the Rx CER probe;
  - the read-only Open5GS import (`internal/open5gs`), without auto-sync;
  - Rx and N5 from the P-CSCF script, with the N5 registration session and PCF notifications ([ADR-0009](../decisions/0009-policy-rx-n5.md#amendment-2026-12-12-n5-as-built));
  - the sheet's Wi-Fi Calling (ePDG) and charging sections ([ADR-0028](../decisions/0028-vowifi.md), [ADR-0031](../decisions/0031-charging-ocs.md)), and its warning to turn off Open5GS's freeDiameter `dbg_msg_dumps` extension.

  Verified against Open5GS 2.8.0 with real phones in the dev lab on 2026-12-13 (lab baseline): Rx gave 4G calls their QCI 1 bearer, and N5 gave the 5G leg of 4G↔5G calls its 5QI 1 flow. 5G↔5G between two VoNR phones is not verified yet
- **Date:** 2026-12-10
- **Evidence:** research note 08-policy-charging-emergency.md; reference-core facts in research note 07-open5gs-integration.md (both local, not published)
- **Decisions:** [ADR-0008](../decisions/0008-packet-core-boundary.md), [ADR-0009](../decisions/0009-policy-rx-n5.md)

## 1. Scope and boundary

**EasyIMS provides only the IMS stack.** The packet core (EPC for VoLTE, 5GC for VoNR) is installed and operated by the user on their own hosts. EasyIMS never controls it.

**Open5GS is the first-class core.**
- **Defaults:** the wizard defaults to it, and its defaults are Open5GS's.
- **Snippets:** the core requirements sheet comes out as exact Open5GS configuration snippets and subscriber field values, for the user to apply.
- **Testing:** CI and device tests run against it.
- **Guides:** the step-by-step Open5GS guide is [docs/guides/open5gs-integration.md](../guides/open5gs-integration.md).

Other EPC/5GC implementations are supported in a **generic** mode: a plain, standards-based requirements sheet, marked untested until validated.

| EasyIMS does | EasyIMS does not |
|---|---|
| Expose standard interfaces to the core: **Gm** (UE SIP to the P-CSCF, carried over the core's PGW/UPF), **Rx** (P-CSCF to PCRF) and **N5** (P-CSCF as AF to PCF) | Install or configure any core network function, read its config files, or **write** to its database. The only optional exception is the **read-only** Open5GS subscriber import connector (§8) |
| Manage **its own** host routing toward the core's UE IMS pools | Provision subscribers in the core's HSS/UDM/UDR |
| Tell the admin exactly what the core must provide, as an exportable "core requirements" sheet | Run on the same host as the core (not a supported deployment) |
| Verify the core-facing interfaces from its own side: routes, Diameter CER/CEA, N5 reachability, runtime evidence | Depend on any vendor-specific core API |

## 2. What the core must provide

This list becomes the **core requirements sheet** that EasyIMS generates for the core operator, filled in with this installation's addresses and identities. With the **Open5GS** core type (the default), every row is rendered as the exact Open5GS setting (§2.1). With **Generic**, it is rendered as the standards-level requirement shown here.

| # | Requirement | Needed for | Why |
|---|---|---|---|
| 1 | An IMS APN/DNN (normally `ims`) with a QCI/5QI 5 default bearer or QoS flow, in the profile of each voice subscriber | VoLTE / VoNR | IMS signalling runs on it |
| 2 | The PGW/SMF hands out the **EasyIMS P-CSCF access address** in PCO/ePCO | VoLTE / VoNR | That is how the UE finds the P-CSCF; no DNS needed |
| 3 | IP routing between the UE IMS pool(s) and the EasyIMS access and media addresses, **without NAT** | VoLTE / VoNR | IPsec, the Rx Framed-IP-Address and media all break under NAT |
| 4 | MME/AMF advertise "IMS voice over PS supported" | VoLTE / VoNR | Without it, UEs won't attempt IMS voice |
| 5 | RAN support for a QCI 1 / 5QI 1 voice bearer | VoLTE / VoNR QoS | Dedicated voice bearer |
| 6 | **PCRF with Rx** that accepts the EasyIMS P-CSCF as a Diameter peer (identity, realm, IP and port from the sheet), plus subscriber policy that allows a QCI 1 (and QCI 2 for video) bearer | VoLTE QoS (recommended) | Without it, calls still connect on QCI 5, but some handsets drop calls after about 8 s |
| 7 | **PCF with N5** (`Npcf_PolicyAuthorization`) reachable from EasyIMS, either directly or by discovery through the NRF/BSF | VoNR QoS (recommended) | Same reason, for 5QI 1 |
| 8 | The same **SIM credentials** (K, OPc/OP, AMF) for each subscriber in the core's HSS/UDM *and* in EasyIMS | IMS-AKA with a USIM | Without an ISIM, the UE uses its USIM for IMS-AKA, so the IMS HSS needs the same keys. Each side keeps its own SQN |

**Not required from the core:**
- Cx support in its HSS: EasyIMS has its own IMS HSS.
- IMS DNS for UEs.
- Any change to its subscriber database beyond its normal APN/DNN and QoS provisioning.

### 2.1 Open5GS rendering of the sheet (first-class)

For Open5GS 2.7.x and 2.8.x, EasyIMS renders each requirement as copy-ready snippets. The user applies them; EasyIMS never writes Open5GS files. Values are filled in from this installation.

| Requirement | Open5GS rendering |
|---|---|
| 1. IMS APN/DNN | Subscriber `ims` session (WebUI or `open5gs-dbctl`) with QCI/5QI 5, ARP priority 1. It must be **after** `internet` in the first slice, because the HSS takes the APN list from `slice[0]` and the first entry becomes the default APN |
| 2. P-CSCF in PCO | `smf.yaml`: `smf.p-cscf: [<EasyIMS access address>]`. The list is global and handed out round-robin |
| 3. Routing without NAT | `smf.yaml`/`upf.yaml` `session[]` pool for `ims` (DNN, subnet, dev). No MASQUERADE on the UPF host for traffic from the IMS pool to the EasyIMS addresses; a route on the UPF side if needed |
| 4. IMS voice over PS | Default behaviour. The sheet warns if `global.parameter.no_ims` is set |
| 6. Rx (VoLTE QoS) | `/etc/freeDiameter/pcrf.conf`: `ConnectPeer = "pcscf.<ims-domain>" { ConnectTo = "<rx-addr>"; Port = 3871; No_TLS; };`. Open5GS's freeDiameter rejects unknown peers. The subscriber's `ims` session also needs a **QCI 1 PCC rule template without flows** (plus QCI 2 for video), or the PCRF rejects the AAR. The sheet warns that a YAML `policy` in `pcrf.yaml` silently overrides database values |
| 7. N5 (VoNR QoS) | The Open5GS PCF has **N5 only, no Rx**. It is discovered through the NRF/SCP; the PCF registers bindings in the BSF; `pcf.qos_profiles` (v2.8.0). Open5GS has no N26, so there is **no EPS fallback** |
| Reliability (*added as built*) | Comment out `LoadExtension = "dbg_msg_dumps.fdx"` in Open5GS's freeDiameter configs (`hss.conf`, `mme.conf`, `pcrf.conf`, `smf.conf`). The extension can leave a lock held when a peer drops (an EasyIMS restart on Rx, an ePDG AAA restart), and the PCRF or HSS then stops answering Diameter until it is restarted; seen in the lab (`15d2b30`) |
| 8. SIM credentials | The subscriber's K/OPc/AMF in Open5GS must equal what was entered in EasyIMS. The subscriber page shows the field values for the Open5GS WebUI form |

The sheet includes the Open5GS version it was rendered for, because the snippet syntax and known capabilities differ between 2.7.x and 2.8.x. These facts are documented in research note 07-open5gs-integration.md (local) and kept current with each supported Open5GS release. The step-by-step guide is written in Phase 4. *(As built: the sheet is on the Packet core page, with copy and Markdown download; user guides are in `docs/guides/`.)*

## 3. "Core connection" wizard (EasyIMS side only)

1. **Core type and access types:** **Open5GS** (default; choose 2.7.x or 2.8.x) or **Generic EPC/5GC**; then VoLTE, VoNR or both. The Open5GS choice pre-fills Open5GS defaults: PCRF identity `pcrf.localdomain`, realm `localdomain`, Diameter port 3868, NRF/SCP on port 7777. The admin changes them to match their deployment.
2. **PLMN:** MCC and MNC, entered by the admin. EasyIMS derives the IMS domain `ims.mnc<MNC3>.mcc<MCC>.3gppnetwork.org` (TS 23.003 §13.2; the MNC is zero-padded to three digits). The admin may override it.
3. **UE IMS pool(s):** IPv4 and/or IPv6 prefixes, and the next hop on the EasyIMS side that reaches them, for example the core's SGi/N6 router. EasyIMS adds **its own** route through the network transaction engine.
4. **P-CSCF access address and media address:** chosen in the [service bindings](10-service-bindings.md) picker. They must be routable from the UE pools.
5. **Rx (VoLTE QoS):** PCRF IP or FQDN, port, transport, its Origin-Host and realm. This also sets EasyIMS's own Rx identity.
6. **N5 (VoNR QoS):** the PCF API root, or the NRF/BSF for discovery, plus TLS settings. N5 is experimental until the upstream module ships ([ADR-0009](../decisions/0009-policy-rx-n5.md)).
7. **QoS policy:** "best effort", where calls proceed without Rx/N5 and the UI shows "QoS degraded"; or "require QoS", where calls are rejected with 503 when the policy server refuses.
8. **Output:** the **core requirements sheet** (§2), rendered as Open5GS snippets (§2.1) or generic requirements, filled in with this installation's values. It can be exported as PDF or Markdown for whoever runs the core.

*As built: no separate wizard. The **Packet core** page holds the profile (Open5GS 2.7 or 2.8, or generic; VoLTE, VoNR and Wi-Fi Calling with the ePDG type), the checks and the manual acknowledgements, and renders the sheet, which can be copied or downloaded as Markdown. The PLMN, the UE pools, Rx and N5 are set in IMS setup and Network. A UE pool's route is static by default, or learned over OSPF or BGP, for example from a direct BGP session in which the core announces only its pools to EasyIMS ([ADR-0023](../decisions/0023-dynamic-routing-frr.md)). Rx defaults to `pcrf.<EPC realm>` on port 3868 (the sheet says to match Open5GS's `pcrf.localdomain` on one side or the other); N5 goes through the SCP on port 7777 and is off by default. There is no "require QoS" setting: without a policy server, calls proceed and the status says QoS is degraded.*

## 4. Verification from the EasyIMS side

| Check | How | When |
|---|---|---|
| Route to each UE IMS pool | `ip route get <pool address>`; the next hop answers ARP/ND | Wizard, health check |
| PCRF Rx peer | cdp peer state, plus a go-diameter CER probe. The answer is classified: CEA OK, `DIAMETER_UNKNOWN_PEER` (for Open5GS: "add the `ConnectPeer` line from the sheet to `pcrf.conf`"), realm mismatch, or connection refused | Wizard, health check, continuous |
| PCF N5 reachability | HTTP/2 connection and `Npcf_PolicyAuthorization` API-root check, or a read-only NRF discovery GET | Wizard, health check |
| UE traffic without NAT | The REGISTER source address falls inside a declared UE pool | Runtime (first registration) |
| Rx/N5 success | AAA/N5 result codes per call; QoS success rate on the dashboard. For Open5GS, an AAR rejected because no QCI 1 PCC template exists is explained as "add the QCI 1 template to the subscriber's `ims` session" | Runtime |
| P-CSCF delivered by the core | A UE's REGISTER arrives at the P-CSCF access address | Runtime |
| Requirements 4, 5 and 8 | Cannot be checked from the IMS side | Manual acknowledgement in the wizard |

"Ready" requires every machine-checkable item to pass and the manual items to be acknowledged. If the policy server is missing, the status is "Ready, QoS degraded", never a false "Ready".

## 5. Policy: VoLTE vs VoNR

| | VoLTE (EPC) | VoNR (5GC) |
|---|---|---|
| Interface | Rx (Diameter), P-CSCF to PCRF | N5 (HTTP/2 SBI), P-CSCF as AF to PCF |
| Kamailio support | `ims_qos` (released) | None in a release. Upstream `ims_qos_n5` (PR #5068) is under maintainer review. *As built: an N5 client in the P-CSCF script (`http_client` over h2c through the SCP) and `nghttp2` for the PCF's notifications ([ADR-0009](../decisions/0009-policy-rx-n5.md#amendment-2026-12-12-n5-as-built))* |
| Without it | Calls work on QCI 5. Some UEs drop after about 8 s | Same class of risk on 5QI 5 |
| EasyIMS default | On, once the peer is up; "QoS degraded" otherwise | Off or experimental until the module is proven. *As built: off by default; verified with real phones on 4G↔5G calls (2026-12-13)* |

## 6. Identity and data ownership

| Item | Owned by | Notes |
|---|---|---|
| EPC/5GC subscription (APN/DNN, QoS, slices) | **User's core** | Provisioned by the user in their core |
| SIM credentials (K, OPc/OP, AMF) | **Both**, entered independently | EasyIMS stores its copy encrypted (*as built: only in pyHSS; EasyIMS's own database never holds them*). Each AuC keeps its own SQN, and a mismatch is resolved by AUTS resync (R-09) |
| IMSI | Both (key) | The IMS side derives the IMPI from it |
| MSISDN | Both | Must match what the core provides to the UE, for consistent caller ID |
| IMS subscription (IMPI, IMPUs, iFC, S-CSCF, barring) | **EasyIMS** (pyHSS) | — |
| Supplementary services | **EasyIMS** | — |
| P-CSCF address in PCO, UE pools, PCRF/PCF config | **User's core** | EasyIMS supplies the values in the requirements sheet |

## 7. Supported cores

The compatibility matrix lives in the user guides from Phase 4:

| Core | Status |
|---|---|
| **Open5GS 2.7.x / 2.8.x** | **First-class.** Wizard preset, rendered snippets, guides, CI labs (Docker, test only) and device tests every release. New Open5GS releases are validated and added. *As built: the sheet renders 2.7 or 2.8; the real-radio dev lab runs Open5GS 2.8.0 on VMs with a real eNodeB and gNodeB* |
| Others (e.g. free5GC, OAI, commercial EPC/5GC) | Generic mode: standard Gm/Rx/N5 with a generic requirements sheet. Listed as "untested" until someone validates them |

## 8. Optional: Open5GS subscriber import connector (read-only)

This keeps the door open for pulling subscribers **from** an Open5GS instance and creating them in IMS automatically, without ever writing to Open5GS.

| Aspect | Design |
|---|---|
| Connection | The MongoDB URI of the Open5GS database, ideally a MongoDB user with the `read` role only. Credentials are stored encrypted ([13](13-security.md)). It is optional and off by default |
| What it reads | From the `subscribers` collection: `imsi`, `msisdn[]`, `security.{k, opc or op, amf}`, and the APN/DNN list (to tell whether the subscriber has an `ims` session). Nothing else is used. Reads are typed and version-aware: Open5GS uses `schema_version: 1`, and the field types come from research note 07-open5gs-integration.md §A2 (local). A document that doesn't parse is skipped and reported, never guessed at |
| One-shot import (wizard) | List the Open5GS subscribers, with filters such as "has `ims` APN/DNN", "has MSISDN" and "not yet in IMS". Preview, pick an IMS profile (or map APN/DNN to a profile), then run the **normal provisioning saga** per subscriber ([11 §4](11-subscriber-provisioning.md)). The admin never retypes SIM keys |
| Auto-sync (after v1, per Q9) | Poll, or use a MongoDB change stream when Open5GS runs a replica set, so that **new** subscribers matching a rule are created in IMS automatically with the mapped profile. Changes to MSISDN or keys produce an update job. **Deletions are never automatic:** they are flagged for the admin. (open5gs-nms deletes IMS subscribers that are missing from MongoDB; EasyIMS deliberately doesn't) |
| Conflicts | When an IMSI already exists in IMS with different keys or MSISDN, the import reports a conflict, and the admin chooses which side wins *for the IMS record*. Open5GS is never modified |
| SQN | Never copied. Each AuC keeps its own |
| Audit | Every import or sync run is a job with per-subscriber results in the audit log. Keys never appear in logs |
| Scope | Open5GS only (first-class). The connector sits behind a `SubscriberSource` interface, so other cores' sources (for example a CSV feed or another vendor's API) could be added later |
