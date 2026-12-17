# Final acceptance test (FAT)

- **Status:** Plan, ready to run once the product is feature-complete (roadmap Phase 8 exit). Not run yet (2026-12-14). The dev lab has since run a first set of real-phone checks on real radios (working baseline); the FAT repeats them on its own host.
- **Where:** a separate Proxmox host with the full packet core, every external NF, real radio and real handsets. Nothing here runs on the dev lab.
- **Who runs it:** an operator working from the docs only (README, in-app docs, the Packet core page). Every place the docs fall short is a finding (§2.3).
- **Related:** [test strategy](../implementation/test-strategy.md), [roadmap Phase 8](../implementation/roadmap.md), [risks](../implementation/risks-and-open-questions.md).

How to use it: build the topology (§1), install from zero (§2), run the cases in §3 in order, check the deferred list (§4), then fill in the results (§5). Every case has an ID, a pass rule and the evidence to keep.

## 0. Conventions

**Case IDs.** `<GROUP>-<nn>`, for example `REG-03`. They never change once the plan is in use. New cases get new numbers.

**Gate column.** `R` = release gate: a failure blocks the release (§5.1). `-` = must be run and recorded, but a failure can ship as a known issue with the owner's sign-off.

**Evidence codes** (keep everything under `fat-<date>/<case-id>/`):

| Code | What to keep |
|---|---|
| T | SIP trace: the `/trace/<id>` link and a screenshot of the ladder; the trace's pcap export when the case is about bytes on the wire |
| J | Job ID (`/jobs/<id>`) and its final status |
| S | Screenshot of the named page or card |
| G | Grafana panel export (PNG plus the time range) |
| A | Audit record(s): action name and record ID from `/audit` |
| P | pcap taken outside EasyIMS (core side, Wi-Fi side, carrier side). **Never capture SWm or SWx**: they carry CK/IK and the EAP MSK |
| L | Log export from `/logs` (.jsonl) filtered to the case |
| C | Command output (shell on a test VM, `dig`, `nmap`, `curl`, `vtysh`) |
| H | Handset evidence: a screen recording or photo of the phone, plus its model and OS build |

**Severity of a finding.** S1: data loss, security exposure, no service, or an emergency number reaching a carrier. S2: a feature fails with no workaround. S3: a feature fails with a workaround, or wrong status in the UI. S4: cosmetic or a doc gap.

**Placeholders.** This plan never names real addresses. Choose values for the test host and write them once in the results file (§5.2).

| Placeholder | Meaning | Example (documentation ranges) |
|---|---|---|
| `<MCC>` / `<MNC>` | Test PLMN | `001` / `01` |
| `<IMS_DOMAIN>` | IMS domain | `ims.mnc001.mcc001.3gppnetwork.org` |
| `<MGMT_NET>`, `<EASYIMS_MGMT_IP>` | Management VLAN, EasyIMS web UI and SSH | `198.51.100.0/26`, `198.51.100.10` |
| `<SIG_NET>` | IMS ↔ core: Gm from the UPF (N6/SGi), Rx, N5 | `198.51.100.64/26` |
| `<EASYIMS_PCSCF_IP>` | P-CSCF and media address | `198.51.100.70` |
| `<CORE_IP>` | Open5GS signalling (PCRF, SCP) and UPF N6 next hop | `198.51.100.80` |
| `<UE_POOL_IMS>` / `<UE_POOL_INTERNET>` | Open5GS `ims` and `internet` DNN pools (no NAT on `ims`) | `10.46.0.0/16` / `10.45.0.0/16` |
| `<RAN_NET>` | eNB/gNB backhaul (S1, NG, N3) | `192.0.2.0/26` |
| `<TRUNK_NET>`, `<EASYIMS_TRUNK_IP>`, `<CARRIER_IP>` | PSTN trunk VLAN | `192.0.2.64/26`, `.70`, `.80` |
| `<WIFI_LAN>`, `<WIFI_DNS_IP>` | Wi-Fi client LAN and its resolver | `192.0.2.128/26`, `.130` |
| `<EPDG_VC_IP>`, `<EPDG_OSMO_IP>` | IKE (SWu) addresses of the two ePDGs | `192.0.2.140`, `.141` |
| `<ROUTE_NET>` | OSPF/BGP transit VLAN | `192.0.2.192/27` |
| `<OCS_IP>`, `<LOGSINK_IP>` | OCS, SSH log sink | any address on `<SIG_NET>` / `<MGMT_NET>` |

## 1. Target topology

### 1.1 Hosts and VMs

One Proxmox host is enough if the radios are physical units or SDRs on passed-through USB/PCIe. Give each VM a snapshot before the run.

| VM / device | Role | OS | Size (min) | NICs |
|---|---|---|---|---|
| `fat-ims` | EasyIMS under test | Ubuntu 26.04 LTS amd64, GA kernel, fresh | 8 vCPU, 16 GB, 60 GB (product minimum 4 / 8 / 40) | mgmt, sig, trunk, (route) |
| `fat-core` | Open5GS EPC + 5GC, MongoDB, WebUI | Ubuntu (Open5GS packages or source) | 4 vCPU, 8 GB | mgmt, sig, ran, (route) |
| `fat-epdg-vc` | vectorcore-ePDG + vectorcore-aaa | Linux, kernel ≥ 5.15 with XDP, root | 2 vCPU, 4 GB | wifi-side, sig |
| `fat-epdg-osmo` | osmo-epdg + strongswan-epdg (the community branches below) | Debian 12 / Ubuntu with the kernel `gtp` module | 2 vCPU, 4 GB | wifi-side, sig |
| `fat-ocs` | OCS for Ro (optional, §1.6) | per product | 2 vCPU, 4 GB | sig |
| `fat-carrier` | PSTN carrier: a real trunk's edge or a simulator (§1.7) | Ubuntu | 2 vCPU, 4 GB | trunk |
| `fat-wifi` | Wi-Fi router: DHCP, DNS with the ePDG record (§1.5), NAT to the ePDGs | any (OpenWrt, Ubuntu + dnsmasq) | 1 vCPU, 1 GB | wifi, wifi-side |
| `fat-ran4g` / `fat-ran5g` | eNB / gNB (§1.4) | per RAN | per RAN | ran |
| `fat-tools` | Workstation browser, Wireshark, test tools (sipp_ipsec, a software SWu UE), FRR routers r1/r2 in containers | Ubuntu | 4 vCPU, 8 GB | mgmt, sig, route, wifi-side |
| `fat-logsink` | Syslog receiver for log shipping (rsyslog or syslog-ng: UDP, TCP and TLS listeners) | Ubuntu | 1 vCPU, 1 GB | mgmt |
| Wi-Fi AP | Physical access point bridged to `<WIFI_LAN>` | - | - | - |

### 1.2 Versions (record the exact build of each in §5.2)

| Component | Required | Notes |
|---|---|---|
| EasyIMS | The release candidate tarball from `make dist` (`VERSION` file and commit) | Also keep N-1 for UPG cases |
| Host OS | Ubuntu 26.04 LTS amd64 | 24.04 HWE is secondary and unbuilt: run INS-02 only |
| Open5GS | ≥ 2.7.7, EPC + 5GC | 2.7.7 adds registration-time Rx on Wi-Fi; the dev lab and its real-radio baseline ran 2.8.0. HSS SWx and SMF S6b/S2b are needed for VoWiFi |
| vectorcore-ePDG / vectorcore-aaa | dev lab ran @29ce207 / @397507d; use those or newer | Leave the ePDG's SWm `destination_host` unset (vectorcore-aaa STR bug) |
| osmo-epdg / strongswan-epdg | Branches `fix_vowifi_qos_provisioning` @73959fc / `fix_dns_parse` @46c8c53 of https://github.com/herlesupreeth/osmo-epdg and https://github.com/herlesupreeth/strongswan-epdg | `master` mishandles Open5GS Create Bearer; `fix_dns_parse` takes P-CSCF and DNS from APCO |
| RAN | srsRAN 4G, srsRAN Project, OAI, or a commercial small cell | Must carry QCI 1 / 5QI 1 |
| FRR (test routers) | 10.x | Only for RTE cases |
| sipp_ipsec | carstenbock/sipp_ipsec @3be5416 | For load and negative SIP cases |
| Handsets | Model, OS build, baseband | iPhone, Pixel (CoIMS), optionally Samsung (§1.8) |

### 1.3 Networks and VLANs

| VLAN | Carries | Members |
|---|---|---|
| mgmt `<MGMT_NET>` | Web UI 8443, SSH, Grafana via `/grafana/`, log shipping (syslog) | fat-ims, fat-core, fat-tools, fat-logsink |
| sig `<SIG_NET>` | Gm from the UPF, RTP, Rx (3868), N5 (SCP 7777, P-CSCF notifications 7777), S2b/S6b/SWx between ePDG/AAA and core, Ro | fat-ims, fat-core, ePDGs, fat-ocs, fat-tools |
| ran `<RAN_NET>` | S1-MME, S1-U, N2, N3 | fat-core, RAN |
| trunk `<TRUNK_NET>` | SIP 5080/5081 and RTP 32000-35999 to the carrier | fat-ims, fat-carrier |
| wifi `<WIFI_LAN>` | Handsets on Wi-Fi, DHCP, DNS | AP, fat-wifi |
| wifi-side | SWu (UDP 500/4500) from the Wi-Fi router to the ePDGs | fat-wifi, ePDGs, fat-tools |
| route `<ROUTE_NET>` | OSPF/BGP transit (RTE cases only) | fat-ims, r1, r2; fat-core for RTE-18 to RTE-21 |

UE pools live on the core. `fat-ims` reaches them through **Network → Routes → UE pool routing** (`<UE_POOL_IMS>` via `<CORE_IP>`); RTE-18 to RTE-21 also learn it over BGP from fat-core. The UPF must not NAT the `ims` pool.

```
 handsets ──radio── eNB/gNB ──ran── fat-core (Open5GS) ──sig── fat-ims (EasyIMS) ──trunk── fat-carrier
     │                                  │   │  ▲ Rx/N5/Gm         │                         (PSTN)
     └──Wi-Fi── AP ── fat-wifi ──wifi-side── ePDG (vc | osmo) ─S2b/S6b/SWx┘          mgmt: browser, logsink
                       (DNS: ePDG FQDN)                                   route: r1, r2 (FRR)
```

### 1.4 Radio

Pick at least one LTE cell (VoLTE, LTE↔Wi-Fi handover) and one 5G SA cell (VoNR). Whatever the choice, it must set up a QCI 1 E-RAB (LTE) and a 5QI 1 QoS flow (NR).

| Option | Needs | Notes |
|---|---|---|
| srsRAN 4G (srsENB) on an SDR (USRP B210/X310, bladeRF 2.0) | AVX2 CPU with spare cores, USB 3 or 10 GbE passed through (or bare metal), a GPSDO or 10 MHz reference, attenuators or a shielded box, a band the handsets support, a `qci_config` entry for QCI 1 in `rr.conf` | The simplest LTE path. Without the QCI 1 config the voice bearer can't be set up, and VoLTE calls fail or drop |
| srsRAN Project (gNB, 5G SA) on an SDR (X310 preferred, B210 for narrow channels) | Stronger CPU (8+ cores, AVX2/AVX-512), precise clock (GPSDO), a TDD band the handsets support (n78/n41), a 5QI 1 entry in the gNB QoS config | Not every handset camps on SA on a test PLMN; Pixel with carrier config is the most likely |
| OAI eNB / gNB on SDRs | As above, more CPU | Alternative if srsRAN fails with a given handset |
| Commercial small cell (LTE or 5G) | S1/NGAP to a third-party core, configurable PLMN `<MCC>-<MNC>`, QCI 1 / 5QI 1, a timing source (GPS or PTP). In the US CBRS band a SAS registration | Most stable; record model and firmware |

Respect spectrum rules. Use test PLMN `<MCC>-<MNC>` = 001-01 unless licensed otherwise.

### 1.5 Packet core setup (done from the Packet core page, not from memory)

Apply only what EasyIMS renders on **Packet core → Core requirements** (this is tested in CORE-02). It covers at least: the `ims` DNN (IPv4-only, QCI 5 / ARP 1, pool `<UE_POOL_IMS>`, no SNAT), PCC rules QCI 1/2, `smf.p-cscf` = `<EASYIMS_PCSCF_IP>`, the `pcrf.conf` ConnectPeer for the P-CSCF, the SCP for N5, freeDiameter's `dbg_msg_dumps.fdx` extension turned off in `hss.conf`, `mme.conf`, `pcrf.conf` and `smf.conf` (it can deadlock those functions when a Diameter peer drops), and the "Wi-Fi calling (ePDG)" section: HSS SWx ConnectPeer and SMF S6b ConnectPeer for each AAA.

**ePDG DNS record on the Wi-Fi LAN.** Phones look up `epdg.epc.mnc<MNC 3 digits>.mcc<MCC>.pub.3gppnetwork.org` (for 001-01: `epdg.epc.mnc001.mcc001.pub.3gppnetwork.org`). Public DNS sinkholes the 001-01 names to `127.0.0.1`, so the Wi-Fi LAN's resolver must answer it:

```
# dnsmasq on fat-wifi
address=/epdg.epc.mnc001.mcc001.pub.3gppnetwork.org/<EPDG_VC_IP>
# Unbound
local-data: "epdg.epc.mnc001.mcc001.pub.3gppnetwork.org. 300 IN A <EPDG_VC_IP>"
```

Switch the record to `<EPDG_OSMO_IP>` for the osmo runs. Android ignores EF_ePDGId; CoIMS can also set a static ePDG address on Pixel.

### 1.6 OCS for Ro (optional)

Online charging is built (ADR-0031) and off by default: **Charging** page, mode **OCS** (Diameter Ro from the S-CSCF, and IEC for MO SMS from the SMSC) or **CHF** (EasyIMS's Ro→Nchf gateway `easyims-chfgw` in front of a 5G CHF, with a dialect per CHF). Bring the charging system the operator will use; the dev lab tested these:

- **SigScale OCS** 3.5 (Erlang): Diameter Ro/Gy, prepaid buckets, REST provisioning. The reference OCS.
- **SigScale CHF** 1.0.9 (dialect `sigscale`) and **free5GC's CHF** 1.2 from v4.3.0 (dialect `free5gc`), for CHF mode.
- **CGRateS** (Go) works over Diameter with operator-written templates; it was not tested.

Without any of them, a Diameter responder that answers CCR with fixed grants (like the dev lab's OCS stub) proves the signalling, not the billing.

### 1.7 PSTN carrier

Preferred: a real US SIP trunk with at least two DIDs (one registration-auth account, one IP-auth trunk if the carrier offers both). Otherwise, simulate two carriers on `fat-carrier`:

- carrier A: Asterisk or Kamailio with registration auth, DIDs, an echo or IVR target;
- carrier B: IP-auth trunk for failover tests, able to answer 503 or time out on demand;
- a SIPp UAS/UAC pair for scripted inbound calls and codec checks (G.711 µ/A-law, G.722).

### 1.8 SIMs and handsets

- Programmable USIM/ISIM cards (for example sysmoISIM-SJA2/SJA5) written with pySim: PLMN `<MCC>-<MNC>`, known K/OPc, and an ARA-M rule for CoIMS on the Pixel's card.
- **iPhone:** VoLTE and Wi-Fi Calling are offered on 001-01 (not on 999-xx or 315-010, where iOS treats the network as data-only).
- **Pixel / AOSP:** VoLTE, VoNR and Wi-Fi Calling are off for unknown carriers. Enable them with CoIMS through the ARA-M rule on the SIM, or root.
- **Samsung:** IMS only on PLMNs it recognises. Include one only if it registers; record the result either way.
- At least 3 handsets: two for calls between handsets, one for conference and PSTN in parallel.

## 2. Install from zero

Do this exactly as a new operator would: only the top-level README, the installer's output and the in-app docs (**/docs**). Log every doc gap in §2.3 as you go.

### 2.1 Steps

| # | Step | Done when | Evidence |
|---|---|---|---|
| 1 | Build the release: `make dist` on a build machine; record version and commit | `easyims-<ver>-linux-amd64.tar.gz` exists | C |
| 2 | Create `fat-ims` from the Ubuntu 26.04 cloud image or ISO, NICs on mgmt/sig/trunk | VM boots, SSH works | C |
| 3 | Copy and extract the tarball, run `sudo ./install.sh --listen <EASYIMS_MGMT_IP>`; time it | Prints URL, setup token, log path; exit 0 | C (installer output with the token redacted), install time |
| 4 | Open the URL, **Welcome to EasyIMS**: setup token, first admin | Signed in; token file gone | S, A `setup.admin` |
| 5 | Enrol two-factor (`/security-setup` or **Profile**) | Second factor works at next sign-in | S |
| 6 | **Network**: take over the host network (netplan → networkd), set the sig and trunk addresses, confirm | Change kept; History shows *kept* | S, A |
| 7 | **IMS setup** wizard: Network identity → Addresses → Packet core → Services → Review → Deploy, with the emergency acknowledgement | Deploy job succeeds; Health all green | J, S of Review and Health, A `ims.emergency_ack` |
| 8 | **Packet core** page: choose Open5GS release, VoLTE + VoNR (+ Wi-Fi calling), copy the requirements and apply them on `fat-core`; set up the core DNS forward or delegation | **Run checks** = Ready (or "Ready, QoS degraded" with a reason) | S, the copied Markdown |
| 9 | **Network → Routes → UE pool routing** for `<UE_POOL_IMS>` via `<CORE_IP>`; **Firewall → @ue → Use the UE pool routes** | Route and set shown; Exposure card correct | S |
| 10 | Provision subscribers: **Subscribers → Import from Open5GS** (and one manual **Add subscriber**) | Imported count matches; problems listed | S, A `subscriber.import` |
| 11 | Start a **SIP trace**, attach a handset, register, call a second handset | REGISTER → 401 → REGISTER → 200; call 180/200 with two-way audio | T, H |

### 2.2 Install pass rule

Steps 1-11 done with no shell on `fat-ims` after step 3, and no undocumented step. Install time and every doc gap recorded.

### 2.3 Doc gap log (template)

| # | Step / case | Doc page | What was missing or wrong | Workaround used | Severity | Issue |
|---|---|---|---|---|---|---|
| 1 | | | | | | |

## 3. Test cases

Run the groups in order: later groups assume the earlier state. Turn on **SIP trace** (all nodes, packet capture where useful) for every call, registration and SMS case, and keep the trace ID.

### 3.1 INS: installer and IMS setup wizard

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| INS-01 | R | Install from zero (§2) | §2.2 met | §2 evidence, install time |
| INS-02 | - | Platform refusals: 24.04 without `--force-os`, < 4 GB RAM, < 8 GB free, `--listen 0.0.0.0` | Each refused with a clear message; nothing half-installed | C |
| INS-03 | R | Installer output and log hold no secrets | Setup token is the only secret printed; `/var/log/easyims-install.log` has no passwords or keys (canary grep) | C |
| INS-04 | - | Setup token is single-use | A second `/setup` with the same token is refused | S |
| INS-05 | R | No listener on all addresses after install | `ss -lntup` shows the web UI only on `--listen`; IMS services installed but not running | C |
| INS-06 | - | Wizard validation | IMS domain / EPC realm / 5GC domain must differ; duplicate address:port refused; **Save draft** keeps a half-filled wizard across sign-out | S |
| INS-07 | R | Review step | Every file rendered and validated (`kamailio -c`, `named-checkconf`, `promtool`), tagged new/changed/unchanged, diffs open, restart plan listed | S |
| INS-08 | R | Emergency acknowledgement gate | Deploy refused (UI and `POST` through the API) until "I understand that this system provides no emergency calling" is ticked; ack stored with user and time, shown read-only later | S, A `ims.emergency_ack` |
| INS-09 | R | Deploy job | Steps run in order, 15 s stay-up check, "The IMS core is running."; Health green | J, S |
| INS-10 | - | Failed deploy restores | Force a failure (for example stop a dependency mid-deploy, or an Advanced edit that fails at start): "The deployment failed; the previous configuration was restored." Services back as before | J, S |
| INS-11 | - | Re-run the same installer | In-place, idempotent: config, DB, key and deployed IMS kept; registrations recover | C, S |

### 3.2 NET: network, firewall, service bindings, static routing, DNS

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| NET-01 | R | Netplan takeover | `05-easyims-*` networkd files written, netplan moved aside with its pointer README, cloud-init networking off, addresses unchanged | S, C |
| NET-02 | - | Interface kinds: VLAN, bond (if 2 NICs), bridge, dummy; MTU; DHCP vs static; per-link DNS | Each applies and survives reboot (REC-01) | S, C `networkctl` |
| NET-03 | - | Refusals | Gateway outside the subnet and an address on a bond member are refused | S |
| NET-04 | R | Confirm window, kept | Change applied, confirmed over a fresh connection (**Keep the new settings**), History = kept | S, A `network.apply`/`network.confirm` |
| NET-05 | R | Confirm window, expired | Let the deadline pass: automatic revert, History = reverted, UI reachable again | S, A `network.revert` |
| NET-06 | R | Lock-out guard | Removing the address the browser uses shows the risk warnings; applying anyway and not confirming reverts | S |
| NET-07 | R | Reboot inside the window | `easyims-net-guard` restores the old config at boot | C, S |
| NET-08 | R | Firewall appliance mode | Policy drop; ufw/firewalld disabled; **Exposure** card matches an `nmap` scan from mgmt, sig, trunk and wifi-side | S, C nmap per VLAN |
| NET-09 | - | Scoped mode and Off | Scoped: only EasyIMS ports dropped; Off: warning shown; back to Appliance | S |
| NET-10 | - | Address sets | `@mgmt` limits the web UI and SSH; `@ue` from UE pool routes; `@core` "Added from IMS setup"; `@carriers` read-only from PSTN carriers, **empty = nobody** | S, C |
| NET-11 | - | Custom rule and drop logging | A custom Allow rule works; **Log dropped packets** shows `easyims-drop:` lines under Logs → Firewall | S, L |
| NET-12 | R | Service addresses: move the P-CSCF to another address | Review shows file changes, firewall changes, restarts and the warning that the core's P-CSCF list must change; **Keep the new addresses** works; a second move left unconfirmed rolls back | S, J, A `ims.addresses.*` |
| NET-13 | - | Service addresses: move the trunk address | Warning that the carrier must allow-list the new address; carrier calls work after the carrier is updated | S |
| NET-14 | R | UE pool routing | Route per pool; Packet core checks show "Route per pool" OK; removing it turns the check red | S |
| NET-15 | - | Static routes | Add, metric, table, on-link; only one default per family per table | S, C `ip route` |
| NET-16 | R | BIND names | Health "DNS names" all resolve as expected; `dig` NAPTR/SRV/A for P/I/S-CSCF, `xcap.`, `smsc.`; no recursion for outsiders | S, C dig |
| NET-17 | - | `/etc/hosts` mode | Switch name resolution to `/etc/hosts`, deploy, registrations and calls still work; switch back | J |

### 3.3 RTE: dynamic routing, OSPF and BGP (ADR-0023)

Run if the release contains the routing module; otherwise record every case N/A with "not in release". Setup: r1 and r2 (FRR 10.x) on `<ROUTE_NET>`, OSPF area with HMAC auth, eBGP with MD5. The owner's choices apply: import everything (the guard stays on), host-only (no forwarding), management link allowed as transit with a warning.

RTE-18 to RTE-21 cover the UE pools learned from the core alone (see the Open5GS guide's [Dynamic routing (OSPF or BGP)](../guides/open5gs-integration.md#dynamic-routing-ospf-or-bgp)). Setup: fat-core joins `<ROUTE_NET>` and runs FRR with an eBGP session to fat-ims, BFD on, that announces only the declared UE pools and accepts nothing; r1 announces `<UE_POOL_IMS>` into OSPF, standing in for another core with the same pool subnet. On fat-ims: the fat-core neighbor with **Its own import policy** on and **UE pools only**; the host's policy with **Never learn the UE pools** on; each UE pool's **Route source** **Learned, static fallback**.

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| RTE-01 | R | Wizard set-up: transit, OSPF, BGP to r1 and r2 | Transaction confirmed; OSPF Full and BGP Established within 60 s; UI neighbour table matches `vtysh` on r1/r2 | S, C |
| RTE-02 | R | Advertise the ticked prefixes only | r1/r2 receive exactly the ticked prefixes (UE pools are never advertised); reachability from r1 | C |
| RTE-03 | - | Withdraw a prefix | Gone from r1/r2 within 5 s, no session reset | C |
| RTE-04 | R | Guard | Learned routes covering management sources, connected subnets, own prefixes, 127/8, 169.254/16, 224/4, 0/8 are filtered with a reason; a hijack prefix inside `<MGMT_NET>` never reaches the kernel table | S, C `ip route` |
| RTE-05 | - | Static vs learned default | Static default stays in use unless "prefer learned" is set; UI explains which is used; UI stays reachable | S |
| RTE-06 | - | Hitless edits | Description, timers, prefix changes reset no session; a password change is labelled "resets session" | S, C |
| RTE-07 | - | Max-prefix | r1 floods prefixes: session Idle (PfxCt), reason shown, retries after the set time, r2 unaffected | S |
| RTE-08 | - | Auth mismatch | Wrong BGP password / OSPF key: no session, with the hint shown | S |
| RTE-09 | - | BFD | Loss on r2's link drops BGP in < 1 s with BFD on | C |
| RTE-10 | R | Not a transit | r1 never routes through fat-ims (`max-metric`, forwarding off) | C |
| RTE-11 | R | Firewall | An unconfigured r3 can't open TCP 179 or form OSPF | C nft counters |
| RTE-12 | R | Lock-out rollback | A change that breaks the admin's path, unconfirmed, rolls back with old `frr.conf` and sessions | S |
| RTE-13 | R | Reboot inside the window | Old `frr.conf` at boot (guard before `frr.service`) | C |
| RTE-14 | - | Drift | A `vtysh` change on fat-ims shows the drift banner; apply needs acknowledgement; "Capture into Advanced" gives a draft | S |
| RTE-15 | - | Disable routing | FRR stopped; learned routes and routing firewall rules gone; static routes and management untouched | C |
| RTE-16 | - | networkd interplay | `networkctl reload` on the transit keeps learned routes | C |
| RTE-17 | - | Metrics | Prometheus target `frr` up; dashboard shows peers | G |
| RTE-18 | - | UE pools over BGP from the core: the session | Transaction confirmed; the fat-core session Established with BFD Up; the neighbor row shows "accepts: UE pools only" | S, C |
| RTE-19 | - | UE pools over BGP from the core: exactly the pools | fat-core's **Accepted** view holds exactly the declared UE pools; the UE pool card shows them learned over BGP; `ip route get` to a pool address on fat-ims goes via fat-core | S, C |
| RTE-20 | - | UE pools over BGP from the core: never over OSPF | r1's `<UE_POOL_IMS>` is filtered by the import policy on the Learned routes card; fat-ims has no OSPF route to the pool (`ip route show proto ospf`); r1/r2 never receive the pool from fat-ims | S, C |
| RTE-21 | - | UE pools over BGP from the core: static fallback | Shut the session on fat-core: the static route via `<CORE_IP>` is in use (UE pool card, `ip route get`) and a test registration still works. Reopen it: the BGP route is in use again | S, C |

### 3.4 CORE: packet-core integration page

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| CORE-01 | R | Core profile | Open5GS + release, VoLTE/VoNR toggles saved; audited | S, A `packetcore.profile` |
| CORE-02 | R | Requirements are sufficient | Applying only the rendered snippets makes the core work for VoLTE, VoNR (and VoWiFi); anything else needed is a doc gap | the copied Markdown, §2.3 |
| CORE-03 | R | Run checks | Deployed, UE pools, route per pool, P-CSCF/media interface, Rx (peer/CER), N5 (NRF discovery) all OK; manual confirms record name and time | S |
| CORE-04 | - | Checks catch faults | Stop the PCRF → Rx fails; remove the UE pool route → route check fails; result "Not ready" or "Ready, QoS degraded" as documented | S |
| CORE-05 | - | Core DNS | Delegate or forward snippet applied; the core resolves `<IMS_DOMAIN>` names | C dig from fat-core |
| CORE-06 | R | Boundary | EasyIMS made no change on fat-core (compare core config checksums before/after the whole FAT); only CER, NRF discovery and the read-only Mongo import touched it | C |

### 3.5 SUB: subscribers and pyHSS

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| SUB-01 | R | Add subscriber (K + OPc) | Created; IMPI and IMPUs (`sip:`/`tel:` MSISDN, `sip:` IMSI, and the global forms `sip:+MSISDN`/`tel:+MSISDN`) listed; handset registers | S, A |
| SUB-02 | - | Add with OP | OP derived to OPc; handset registers | S |
| SUB-03 | R | Import from Open5GS | Statuses ready / already in HSS / problem correct; never overwrites; remembered URI stored encrypted | S, A `subscriber.import` |
| SUB-04 | R | Keys are write-only | K/OPc/SIM secrets never shown in UI, API responses, logs, trace or audit (values) | S, C canary grep |
| SUB-05 | - | Extra MSISDN, ICCID, search | Second MSISDN reachable by call (the I-CSCF's LIR finds the subscriber by it); search by IMSI/MSISDN/ICCID | S, T |
| SUB-06 | R | Block a registered subscriber | **Disable** alone: the phone stays registered until its next REGISTER, which is refused. **De-register → De-register and block**: RTR (`PERMANENT_TERMINATION`) sent; reg-event NOTIFY `rejected`; phone de-registered at the P- and S-CSCF for every identity of its implicit set; new REGISTER refused until **Enable**. *Was a known issue at 2617e09 (RTR not reaching the S-CSCF); fixed since (pyHSS patches 0005–0006, Kamailio patches 0017 and 0021)* | T, S |
| SUB-07 | - | Replace SIM keys | Old SIM fails, new SIM registers | T |
| SUB-08 | R | Delete | Identities gone; "Nothing changes in the packet core."; keys crypto-shredded | S, A |
| SUB-09 | - | SQN resync | Use a SIM whose SQN is ahead (for example after use on another HSS): AUTS resync, then 200 | T |
| SUB-10 | - | Detail tabs | Overview (registration, serving CSCFs, PDN sessions, DIDs), SIM & authentication, Packet core (read-only), IMS (iFC, XCAP profile), Supplementary services, Advanced | S |
| SUB-11 | - | Default iFC change | iFC template change applies to registered phones without a manual S-CSCF restart, including through Advanced mode on the pyHSS component. *Was a known issue at 2617e09 (the Advanced path restarted only pyHSS); fixed since* | T, J |
| SUB-12 | - | Before first deploy | Subscriber operations answer "the HSS is not set up yet" (fresh VM or N/A) | S |
| SUB-13 | - | De-register, phone registers again | **De-register** (recommended choice): RTR `SERVER_CHANGE`, NOTIFY `deactivated`, the phone registers again at once; with the HSS and S-CSCF out of step (S-CSCF unknown to the HSS), EasyIMS ends the registration at the S-CSCF directly and the card says so | T, S |

### 3.6 REG: registration (IMS-AKA, IPsec)

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| REG-01 | R | iPhone on LTE | REGISTER → 401 (AKA) → protected REGISTER → 200; Security-Client/Verify; IPsec SAs on Overview IPsec card | T, S, H |
| REG-02 | R | Pixel on LTE and on NR (SA) | As REG-01; access badge LTE / NR correct | T, S, H |
| REG-03 | - | Samsung (if it registers) | As REG-01, or record "no IMS on this PLMN". Some Samsung models register with Digest AKAv2-MD5 and no IPsec: see REG-13 | T or H |
| REG-04 | R | Re-registration and re-auth | Periodic re-REGISTER keeps the SAs; no SPI reuse | T |
| REG-05 | - | reg-event | SUBSCRIBE/NOTIFY for reg-event; NOTIFY on network de-registration | T |
| REG-06 | R | Large messages over TCP | iPhone REGISTER/INVITE over TCP on protected ports works (no EADDRINUSE); other handsets unaffected | T |
| REG-07 | - | Non-IPsec client | sipp_ipsec without `-ipsec` (UDP and TCP) registers as plain SIP. *Dev-lab gap: the non-IPsec TCP path was never exercised live* | T |
| REG-08 | - | MD5 digest refused | REGISTER with MD5 digest gets `403 Authentication scheme not supported` | T |
| REG-09 | - | IPsec port exhaustion | With port pairs set to 1, a second UE gets 503; no SA leak once it de-registers | T, S |
| REG-10 | R | Phone switched off without de-register | Contact and SAs removed after the NAT-ping failures (about 5.5 min) | S, L |
| REG-11 | R | Registration-time Rx/N5 | Rx AAR (signalling) on LTE, N5 app-session on NR; a failure never blocks the 200 | T, P core side |
| REG-12 | - | Airplane mode cycle | Clean de-register and re-register; counts on Overview correct | S, T |
| REG-13 | - | AKAv2-MD5 phone | With **IMS setup → Services → Registration → Accept AKAv2-MD5 phones** on (the default), a phone that asks for `AKAv2-MD5` is challenged with it and registers; with it off, that REGISTER gets 403 | T |

### 3.7 CALL: VoLTE and VoNR calls and media

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| CALL-01 | R | VoLTE ↔ VoLTE (iPhone ↔ Pixel) both directions | 180/200, two-way audio ≥ 60 s, clean BYE; SDP `c=` is the media address | T, H, G "IMS: Media" |
| CALL-02 | R | VoNR ↔ VoNR | As CALL-01 over N5. Not yet seen in the dev lab: needs two phones with VoNR on | T, H |
| CALL-03 | R | VoLTE ↔ VoNR | As CALL-01 | T, H |
| CALL-04 | - | Codecs | AMR-WB, AMR (and EVS if the handsets offer it) pass through rtpengine untouched | T (SDP) |
| CALL-05 | - | Hold / resume, DTMF (RFC 4733) | `sendonly`/`inactive` and back; DTMF digits reach the far end | T |
| CALL-06 | - | Busy, no answer, decline, cancel | 486 / 480 or 408 / 603 / 487 as expected, no stuck dialogs or media sessions | T, S Overview |
| CALL-07 | - | Failure codes | Unregistered caller 403 "You must register first"; unregistered callee 480; unknown number 404 with PSTN off | T |
| CALL-08 | R | Caller identity | P-Asserted-Identity set by the network; a forged PAI from sipp_ipsec is not trusted | T |
| CALL-09 | - | Media path | rtpengine kernel forwarding shown in the UI (or userspace fallback stated); DSCP EF (184) on RTP | S, P |
| CALL-10 | - | Long call | 60 min call with stable audio; no session timer drop | T, G |
| CALL-11 | - | Glare and early media | Simultaneous calls between two UEs both resolve; 183 early media plays | T |

### 3.8 POL: policy (Rx / N5) and dedicated bearers

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| POL-01 | R | Rx on a VoLTE call | AAR on 180/183/200 with both SDPs; QCI 1 dedicated bearer set up (S1AP E-RAB Setup); STR and bearer release at BYE | T, P core S1/Gx |
| POL-02 | R | N5 on a VoNR call | App session per call; 5QI 1 flow (NGAP PDU Session Resource Modify); delete at BYE | T, P core N2 |
| POL-03 | - | Both Rx and N5 on | NR phones use N5; LTE phones use Rx, then N5 on failure | T |
| POL-04 | R | Rx failure | PCRF unreachable: VoLTE call released with "Sorry no QoS available" (Rx only); Health shows QoS degraded | T, S |
| POL-05 | - | N5 failure | PCF/SCP unreachable: call proceeds best effort | T |
| POL-06 | - | PCF terminate notification | Core releases the PDU session mid-call: call ends with `Reason: SIP;cause=503` | T |
| POL-07 | - | Loss of bearer on Rx | Bearer lost mid-call: call released after about 5 s | T |
| POL-08 | R | P-CSCF restart with live sessions | Registrations, IPsec SAs and N5 registration sessions survive; new calls work | T, S |
| POL-09 | - | No dedicated bearer | With Rx and N5 off, note whether each handset keeps the call past about 8 s (known handset behaviour) | H |

### 3.9 PSTN: breakout, DID mapping, short codes

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| PSTN-01 | R | PSTN setup wizard | Gateway → Carrier → Numbering → Routes → Numbers → Short codes and emergency → Review → Deploy completes | J, A `pstn.deploy` |
| PSTN-02 | R | Carrier with registration auth | Overview shows registered and reachable (RTT) | S |
| PSTN-03 | - | IP-auth carrier | Calls accepted only from the carrier's hosts | T, C |
| PSTN-04 | R | Outbound to a US number | 10-digit, `1`+10, `+1`, and `011` international dialled from handsets all normalise and reach the carrier; caller ID = the subscriber's caller-ID DID, else MSISDN | T, carrier log |
| PSTN-05 | R | Inbound DID → subscriber | DID maps to the right handset; with no mapping the MSISDN-as-DID rule applies; unknown DID refused | T |
| PSTN-06 | - | Bulk DIDs | Paste a list and a range (≤ 1000); duplicates and two caller-ID DIDs refused | S |
| PSTN-07 | R | Failover | Carrier A answers 503 or times out: call goes to carrier B; no failover on 404/486 | T, carrier logs |
| PSTN-08 | - | Channel limit | Calls beyond the limit fail over or are refused | T |
| PSTN-09 | R | Transcoding | AMR-WB handset ↔ G.711 carrier with audio both ways; with AMR transcoding off the IMS leg offers G.722/G.711 only | T (SDP), H |
| PSTN-10 | - | TLS + SRTP trunk (if the carrier supports it) | Works; SRTP without TLS refused ("SRTP needs the TLS transport") | T, S |
| PSTN-11 | - | DTMF to a carrier IVR | Digits recognised | H |
| PSTN-12 | R | Short codes `*999`…`*991`, `999` | Each answers locally with the documented action; none reaches a carrier | T, carrier log |
| PSTN-13 | - | Test a number | Short code / emergency refused / routed (per carrier) / no route, with the normalised form | S |
| PSTN-14 | R | Route validator | Route covering 911/933 or a short code refused; prefix-less route < 7 digits refused | S |
| PSTN-15 | R | Toll fraud | Inbound carrier calls reach subscribers only (never back out to a carrier); SIP to 5080 from a non-carrier address dropped | T, C |
| PSTN-16 | - | Reload vs restart | A DID change reloads without dropping a live PSTN call; a gateway module/RTP change restarts and says so | J, T |
| PSTN-17 | - | CDRs and early media | CSV CDR per call in `/var/log/asterisk/cdr-csv`; `P-Early-Media` ringback heard | C, H |
| PSTN-18 | - | Handset dial strings | `*`, `#` and `user=dialstring` forms from real handsets handled as documented | T |

### 3.10 SMS: SMS over IMS (SMSC)

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| SMS-01 | R | MO and MT between handsets (iPhone, Pixel) | MESSAGE → 202, RP-ACK; delivered; shown on **SMS → Messages** | T, S, H |
| SMS-02 | R | Store and forward | Recipient off: Waiting; delivered within seconds of its REGISTER | S, T |
| SMS-03 | - | Delivery report, UCS-2, multipart | Status report delivered; emoji/UCS-2 and 3-part messages intact | H, S |
| SMS-04 | - | Send a test SMS (GUI) | Delivered; audited without text | S, A |
| SMS-05 | - | Expiry and retry | With a short queue lifetime, an undeliverable message expires; **retry now** / delete work and are audited | S, A |
| SMS-06 | R | Anti-spoofing | MESSAGE with a forged sender (sipp_ipsec) refused | T |
| SMS-07 | R | Privacy | Trace masks SMS text; **Show text** needs `sms.content` and is audited as `sms.content.reveal` | T, A |
| SMS-08 | - | SMSC restart | Queue persists; SMSC-only change keeps the queue | J, S |
| SMS-09 | - | SMS during a call and over Wi-Fi | Delivered in both cases | H |
| SMS-10 | - | Dashboard | "IMS: SMS" panels show the traffic | G |

### 3.11 MMT: MMTel services, Ut/XCAP, conference, feature codes

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| MMT-01 | R | Turn on the MMTel AS; **Give every subscriber the default services** | Deploy job OK; counts on MMTel Overview | J, S |
| MMT-02 | R | Forwarding: CFU, CFB, CFNRy (20 s), CFNRc, CFNL | Each diverts as set; 181 to caller if enabled; History-Info/Diversion as set | T |
| MMT-03 | - | Diversion loop | A → B → A loop stops at "Most forwards per call" (5) | T |
| MMT-04 | R | Barring: BAOC, BOIC, BOIC-exHC, BAIC, ACR | Blocked calls refused with the documented code; allowed calls pass | T |
| MMT-05 | - | OIP/OIR, TIP/TIR | Caller ID shown/hidden as set; `*67` hide, `*82` show per call | T, H |
| MMT-06 | - | DND | Calls refused with the chosen code (486/480/603), applies at once | T |
| MMT-07 | R | TAS fail-open | Stop `easyims-mmtel`: calls still complete (decision timeout), fail-open counter rises | T, G |
| MMT-08 | - | Ut/XCAP from a handset (best effort) | Pixel (and iPhone if it uses Ut) changes forwarding; GUI shows the change | H, S |
| MMT-09 | R | Ut/XCAP with curl | Registered-address auth and Ut password work; unauthenticated → 403; ETag/If-Match → 412 on stale; adding a service → 409; forwarding to self or 911 refused; rate limit (120/min) | C |
| MMT-10 | - | Subscriber XML editor and History | Edit, compare, restore; concurrent edit detected | S |
| MMT-11 | R | Conference from a handset | Merge calls: factory URI → REFER; three parties hear each other | T, H |
| MMT-12 | - | Conference limits | Above "Most participants" → 486; Conferences off → factory URI 403; "keep going" setting honoured | T |
| MMT-13 | - | Dialled feature codes | Off by default; once on, `*72<number>`/`*73`, `*90`/`*91`, `*92`/`*93`, `*78`/`*79`, `*77`/`*87` take effect and log "Dialled code" in History. With spoken confirmations on (the default for new sites) the phone hears the change confirmed, with the forwarding number read back when that is on; with them off, the configured final response (603 by default) | T, S, H |

### 3.12 WIFI: VoWiFi through both ePDGs (ADR-0028)

The VoWiFi IMS side (ADR-0028) is built; the dev lab ran it through both ePDGs with a software SWu UE, and through vectorcore-ePDG with real phones (below). Run the matrix twice: once with the DNS record on vectorcore (`<EPDG_VC_IP>`), once on osmo (`<EPDG_OSMO_IP>`). Restart osmo-epdg before each osmo run (it keeps an IMSI's first APN). Expected osmo limits: no handover, no separate voice bearer (keep QoS off for its calls), no emergency.

**Dev-lab real phones (2026-12-15, vectorcore-ePDG, Open5GS-based core).** An iPhone on 001-01 passed the WIFI-05 path (tunnel, REGISTER over Wi-Fi) and placed two answered calls over Wi-Fi, one to an LTE phone and one to the 999 test number. Audio quality was not measured. Three Android phones (Pixel, Galaxy S22, Galaxy XCover Pro) did not keep Wi-Fi calling with the switch on, so WIFI-06 is still open. Set up before the run, or the matrix fails for reasons outside EasyIMS (see the [Wi-Fi calling guide](../guides/wifi-calling.md)): the ePDG name resolves on the resolver the phones actually use; an MTU of at least 1536 bytes between the ePDG and the UPF; vectorcore-ePDG's route to the Wi-Fi LAN has the ePDG's address as source; vectorcore-ePDG sends the phone's address on a handover (needs a fix after commit 29ce207); and for WIFI-14, Open5GS's SMF refuses with cause 126 a handover of a phone's only LTE PDN, so give the phones a second LTE APN or a core whose SMF allows it.

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| WIFI-01 | R | GUI set-up | **Wi-Fi Calling** page: Wi-Fi calling switch and ePDG choice (vectorcore / osmo / another ePDG) under **Core and ePDG**, **Call QoS**, **ePDG check**, the **Setup checklist** with live checks; the "Wi-Fi calling (ePDG)" requirements on **Packet core**; IMS setup shows only a pointer | S |
| WIFI-02 | R | Packet core checks for Wi-Fi | IMS APN IPv4-only; Wi-Fi phones register from the IMS pool; "The ePDG answers phones"; manual confirms recorded | S |
| WIFI-03 | R | ePDG check, good path | Turn on **Wi-Fi Calling → ePDG check** with the Wi-Fi resolver `<WIFI_DNS_IP>` and deploy; on the Wi-Fi Calling page and on Health: **Reachable**, round trip and NAT-T shown, "checked <ago>", cached ≈ 1 min | S |
| WIFI-04 | - | ePDG check, bad paths | Public resolver → sinkhole `127.0.0.1` reported, not probed; ePDG stopped → no answer / **Not reachable**; one of two addresses down → **Partly reachable**; a bad proposal → "no proposal accepted" | S |
| WIFI-05 | R | iPhone Wi-Fi Calling (airplane mode + Wi-Fi) | Tunnel up; REGISTER from an `<UE_POOL_IMS>` address with `P-Access-Network-Info: IEEE-802.11…`; subscriber **Access** card shows **Wi-Fi**, AP MAC and last cell | T, S, H |
| WIFI-06 | R | Pixel (CoIMS) Wi-Fi Calling | As WIFI-05; Overview **Registered** card split LTE / 5G NR / Wi-Fi correct | T, S, H |
| WIFI-07 | R | Wi-Fi call with audio | Wi-Fi ↔ LTE handset and Wi-Fi ↔ Wi-Fi: 200, two-way audio ≥ 60 s, clean BYE | T, H |
| WIFI-08 | - | Wi-Fi ↔ PSTN and SMS over Wi-Fi | PSTN call both ways and SMS MO/MT over Wi-Fi | T, H |
| WIFI-09 | R | Wrong-APN refusal | A software SWu UE pointed at the FAT ePDG asking for `APN=internet` (route `<UE_POOL_INTERNET>` to the core so packets arrive): `403 Forbidden - Wi-Fi access outside the IMS UE pools` with `Warning: 399`; panel on Health, chip "N refused on Wi-Fi" on Overview, note on the subscriber page; no contact saved | T, S |
| WIFI-10 | R | QoS for phones on Wi-Fi: **Off** | No per-call Rx/N5 for Wi-Fi calls; call works on the default bearer | T, P core |
| WIFI-11 | R | QoS: **Same as cellular** (vectorcore) | Rx AAR per call; S2b Create Bearer to the ePDG accepted; Delete Bearer at BYE; P-CSCF restart on change keeps registrations | T, P core S2b/Gx |
| WIFI-12 | - | Same as cellular with osmo | Bearer accepted but traffic stays on the default tunnel (expected); call still works | T, P |
| WIFI-13 | - | Access change without handover | Phone moves Wi-Fi ↔ LTE while idle: re-REGISTER with the new access, badge flips; subscriber page **Access known from** = phone (SIP), confirmed time = the re-REGISTER | T, S |
| WIFI-14 | R | Handover LTE → Wi-Fi (vectorcore), idle and in a call | Phone on LTE, then Wi-Fi on and LTE off. Open5GS makes a new S2b session and deletes the LTE one: its PCRF sends the P-CSCF an `ASR` for the old Rx sessions (core pcap: Gx `CCR-T` on the old session, Rx `ASR`/`ASA`, `STR`). Within 2 s of the `ASR` the P-CSCF log has "IMS: UE … is no longer registered … deregistered: its access record is removed" and the phone leaves the LTE count; after its re-REGISTER over Wi-Fi it is back as **Wi-Fi**, same UE IP if the core kept it. In a call: record whether the call survives (with Open5GS the call's Rx session is aborted too, so expect it to end) and the audio gap. With a core that keeps one IP-CAN session and sends an Rx `RAR` with `IP-CAN_CHANGE`: the call continues (audio gap ≤ 2 s, no BYE), the badge flips at the `RAR` with **Access known from** = PCRF (Rx) and the packet core report (IP-CAN-Type Non-3GPP-EPS (6), RAT-Type WLAN (0), the ePDG's address) | T, S, H, P core Gx/Rx/S2b |
| WIFI-15 | R | Handover Wi-Fi → LTE (vectorcore), idle and in a call | As WIFI-14, other direction (Open5GS: Modify Bearer with the handover indication, then Delete Bearer on the S2b session, `CCR-T`, `ASR`). With Wi-Fi call QoS off, a call that survives logs "QoS: UE … left Wi-Fi …" and gets its voice bearer (QCI 1) on the phone's next re-INVITE/UPDATE: record whether the handset sends one | T, S, H, P core |
| WIFI-16 | - | Handover with osmo | Record the behaviour (expected: no handover; call drops or stays on Wi-Fi) | T, H |
| WIFI-17 | R | Emergency over Wi-Fi | Dialling 911 on Wi-Fi gets the 380 response (EMG-02); the Wi-Fi card shows the emergency notice | T, S |
| WIFI-18 | - | Trace explanations | Explain panel covers P-Access-Network-Info Wi-Fi values, Cellular-Network-Info, 403 + Warning 399, RAT-Type WLAN, IP-CAN-Type NON_3GPP_EPS; the P-CSCF's access lines (access changed with its source, access record removed, packet core report) are explained in Logs | S |
| WIFI-19 | R | Phone leaves Wi-Fi | Registered on Wi-Fi and re-registered at least once (a re-registration with new IPsec SAs; the phone stays on Wi-Fi through it), then Wi-Fi off with no cellular (or the software UE's IKE Delete, sent to the FAT ePDG). The ePDG deletes the S2b session, Open5GS sends the `ASR`; the **Wi-Fi** count on the Wi-Fi Calling page, Health and the Overview and the subscriber's badge drop within one refresh (≤ 10 s) of the `ASR`; the drop test prints the seconds | T, S, P core |
| WIFI-20 | R | Every way a registration ends removes its access | One at a time, for a phone on Wi-Fi: de-REGISTER; let it expire (short expiry); subscriber page **De-register** (reg-event NOTIFY `deactivated`); Rx `ASR` (WIFI-19); signalling bearer lost (the test PCRF's `rar-loss`, lab only); keepalive failures (UE gone silent for > 5 min). Each time the access record is removed in the same second as the contact (P-CSCF log), and the counts drop | T, S |
| WIFI-21 | R | P-CSCF restart keeps the access, without stale entries | Two phones registered (one on Wi-Fi); stop the P-CSCF, let one phone's registration expire meanwhile (or de-register it at the S-CSCF), start the P-CSCF: the live phone keeps its access and source; about 15 s after the start the log has "access records reconciled … 1 removed (UEs no longer registered)" and the gone phone is not listed | S |
| WIFI-22 | - | Health: access sources | Health and the Wi-Fi Calling page say how many phones' access the packet core reported and how many are known from SIP only (Open5GS: all SIP only) | S |

### 3.13 CHG: charging (Ro, ADR-0031)

Online charging is built and off by default. Run the group with the charging system of §1.6; with none, record CHG-02…09 N/A.

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| CHG-01 | R | Charging off (the default) | No CCR is ever sent (trace and OCS log); where an OCS address is set, `ocs.<EPC realm>` resolves to it | C, S |
| CHG-02 | R | Set up OCS mode | **Charging** page: OCS peer, realm, **Test connection** (CER/CEA, and the client entry the OCS needs if it refuses), deploy; Health and the Charging page show the peer up | S, J |
| CHG-03 | R | Session charging | CCR-I/U/T per call with the MSISDN as Subscription-Id and the configured Service-Context-Id; the time charged matches the call; the call is listed under **Charging → Charged calls** | T, S, OCS log |
| CHG-04 | - | Out of credit | At setup: the announcement plays, then the configured response (402 by default). Mid-call: the warning tone, then BYE with `Reason` out of credit | T, H |
| CHG-05 | R | Charging system unreachable | The setup and mid-call failure policies behave as set (continue uncharged with the cap, or reject); the uncharged calls are counted on the Charging page and Health | T, S |
| CHG-06 | - | SMS | One IEC CCR per MO SMS segment; with no credit the sender gets an RP-ERROR | T, OCS log |
| CHG-07 | R | Exemptions | `999`, emergency numbers and the exempt short codes send no CCR and are never blocked for credit | T |
| CHG-08 | - | Forwarded and conference legs | A forwarded call is charged to the forwarding subscriber; a conference's dial-outs to its creator | T, OCS log |
| CHG-09 | - | CHF mode (if a CHF is used) | Through `easyims-chfgw` with the CHF's dialect: calls and SMS charged; restarting the gateway mid-call keeps the session (charged to the end) | T, S, CHF log |

### 3.14 EMG: emergency handling (ADR-0020: no emergency calling)

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| EMG-01 | R | Acknowledgement | INS-08 passed; ack shown read-only on **PSTN → Emergency** with user and time; a site rollback doesn't undo it | S, A |
| EMG-02 | R | Dial 911 and 933 from each handset (LTE, NR, Wi-Fi) | S-CSCF answers 380 with the `application/3gpp-ims+xml` emergency alternative-service body and "Emergency calls are not supported"; nothing reaches any carrier | T, carrier log, H |
| EMG-03 | R | `urn:service:sos` (sipp_ipsec) | Same 380 | T |
| EMG-04 | - | Configured alternatives | Switch the response to 403/404/488/500/503: honoured | T |
| EMG-05 | - | Second guard | From a shell on fat-ims, an INVITE for 911 sent to the gateway's loopback IMS side from the S-CSCF's address (sipp bound to it) is refused with cause 21 | C, L |
| EMG-06 | R | No way to route emergency numbers | Routes, DIDs and short codes matching 911/933 refused; **Test a number** says "Emergency number: refused" | S |
| EMG-07 | - | `999` test code and `112` | `999` answered locally, never at a carrier; record what `112` does (not in the default list) | T, carrier log |
| EMG-08 | R | Notices | Wizard Review, PSTN Emergency page, Wi-Fi calling card and in-app docs all state that emergency calling is not supported | S |

### 3.15 OBS: observability

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| OBS-01 | R | Start/stop tracing | Nodes P/I/S-CSCF and PSTN GW mirrored; filter by user/IP/Call-ID; time limits honoured; audited | S, A `trace.start`/`trace.stop` |
| OBS-02 | R | Call ladder | A VoLTE call to PSTN shows UE, P/S/I-CSCF, TAS, gateway, Rx/N5 arrows; message panel and explain panel work | T |
| OBS-03 | R | **Why?** on a failure | A call to an unregistered user auto-opens a correct root cause | T |
| OBS-04 | - | Path & logs, pcap export | ±5 s logs for the dialog; pcap opens in Wireshark and matches | T, P |
| OBS-05 | - | Packet capture limits | 8 interfaces, 60 min, 64 MiB, last 5 kept | S |
| OBS-06 | R | Keys never stored | No K, OPc, CK/IK, RES or HA1 in traces, captures or logs (canary grep, SEC-05) | C |
| OBS-07 | - | Retention and clear | Retention settings work; "Delete every traced message?" clears; audited | S, A |
| OBS-08 | R | Live logs | Filter by function, priority, regex, Call-ID/subscriber/IP; pause/resume | S |
| OBS-09 | - | Log download | .jsonl and .log; secrets masked; audited `logs.export` | L, A |
| OBS-10 | R | Log forwarding over syslog to fat-logsink | UDP, TCP and TLS destinations (CA bundle; mutual TLS if the sink asks), **Send test message**, RFC 5424, RFC 3164 and JSON lines arrive with the filters applied, status "Sending" | S, C on logsink |
| OBS-11 | - | Shipping faults | Wrong CA or server name → Failing with the certificate error; sink down → Failing with backlog, catches up after, nothing skipped; backlog over the limit → oldest counted as Dropped; an SFTP destination from an earlier version shows Needs reconfiguration | S, A |
| OBS-12 | R | Grafana dashboards | All ten embedded dashboards have data during SOAK for the features in use; **Open in Grafana** works | G |
| OBS-13 | R | Grafana access | Roles map (Admin/Editor/Viewer); a user without `services.read` refused; no Grafana TCP port open | S, C nmap |
| OBS-14 | R | Health page | Cards and states correct; stop each service in turn → "Down"/"Needs attention" with a useful reason; recovers | S |
| OBS-15 | - | Overview | Registered, Calls, Media sessions, SIP errors, IPsec counts match reality during SOAK; links go to the filtered pages | S |
| OBS-16 | - | Alerts | Record what exists (Health states, Overview problem strip, Wi-Fi refusal chip). As of 2026-12-14 no Prometheus/Grafana alert rules or notifications ship; mark as a gap if the release still has none | S |
| OBS-17 | - | Routing flow | **Routing flow** for P/I/S-CSCF renders, drill-in and **Follow a request** work, Draft/Live switch | S |

### 3.16 CFG: configuration engine

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| CFG-01 | R | Draft → review → apply | A settings change on a component: validator result, diff, restart plan, **Apply & restart/reload**, job succeeds | J, S, A |
| CFG-02 | R | Bad change rolls back | An Advanced edit that passes the syntax check but fails at start: job rolled back, previous files back | J |
| CFG-03 | R | Confirm-or-rollback on IMS bindings | Apply with the default window (180 s); not confirmed → rolled back, recorded as a new version; confirmed → kept | J, S |
| CFG-04 | - | One pending change | A network change while an IMS change is pending is refused (and vice versa) | S |
| CFG-05 | R | Version history | Component versions and file revisions listed; one-click rollback with preview; audited `config.rollback` | J, A |
| CFG-06 | R | Drift | Edit a managed file by hand: within 20 s marked "outside EasyIMS", audited `config.external_change`; rollback needs acknowledgement; never auto-reverted | S, A |
| CFG-07 | - | Concurrent edit | Two browsers edit the same component: three-way merge or conflict offered | S |
| CFG-08 | R | Advanced mode | Needs `config.advanced`; secrets shown only as `«secret:…»`; an edit to a managed key marks it detached and later global changes raise a conflict | S |
| CFG-09 | - | Settings catalogue | Filters, help panel, "Learn more" links resolve to real doc pages | S |
| CFG-10 | - | Jobs page | Filters, job detail (steps, files changed, input/result) for every job in this FAT | S |
| CFG-11 | - | Module rebuild | Rebuilding an own-built Kamailio module restarts the units that load it on the next deployment. *Was a known issue at 2617e09; fixed since* | J |

### 3.17 SEC: secrets and hardening

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| SEC-01 | R | Rotate each generated secret (ARI, pyHSS API key, DB passwords, SMPP) | Deploy job OK; services healthy; calls and SMS still work; audited `secret.rotate` | J, A |
| SEC-02 | - | Change a stored secret (for example a carrier password) | Applied; value never displayed again | S, A `secret.set` |
| SEC-03 | R | History masking | **Check now** → "Left in history" = 0; **Re-mask now** works | S, A |
| SEC-04 | R | API never returns secrets | GET on every resource with secret fields returns none (write-only) | C |
| SEC-05 | R | Canary scan | Provision a subscriber with a known canary K/OPc and a carrier with a canary password; after all cases, grep journald, `/var/log`, trace DB, job logs, shipped logs: 0 hits | C (counts only) |
| SEC-06 | R | Exposure | `nmap` from each VLAN shows only the documented ports; SMSC REST (8092), pyHSS, Redis, MariaDB, Prometheus never reachable from outside | C |
| SEC-07 | - | TLS | Appliance CA download, issue a cert with IP SANs, browser trusts it; upload own cert; audited `tls.issue`/`tls.upload` | S, A |

### 3.18 USR: users, RBAC, audit, system settings

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| USR-01 | R | Built-in roles | Viewer can't change anything (UI hides, API 403, audit "Denied"); Operator and Admin as documented | S, A |
| USR-02 | - | Custom role | New role with chosen permissions behaves exactly as ticked | S |
| USR-03 | R | API tokens | Created once (`eims_…` shown once), works as Bearer, revoked → 401; a token can't create tokens | C, A |
| USR-04 | R | Two-factor | TOTP and passkey sign-in; "Require two-factor" policy forces enrolment | S |
| USR-05 | R | Lockout | 10 bad passwords lock for 15 min; **Unlock** works; audited | S, A |
| USR-06 | - | Sessions | Idle timeout 30 min, max 12 h; password change signs out other sessions | S |
| USR-07 | R | Last admin protected | Can't delete or disable yourself or the last admin | S |
| USR-08 | - | Recovery CLI | `easyimsctl user disable-mfa`, `reset-password`, `unlock` work on the console | C |
| USR-09 | R | Audit chain | **Verify chain** = intact after the whole FAT; every action in this plan has a record | S |
| USR-10 | - | System page | Hostname, timezone, chrony NTS sources, "Serve time to" | S |
| USR-11 | - | Services page | Start/stop/restart/start-at-boot per unit; restarts audited | S, A |

### 3.19 BKP: backup and restore

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| BKP-01 | - | Release state | Record whether the release has backup/restore. As of 2026-12-14 it has none: mark BKP-02…04 N/A and file the gap | S |
| BKP-02 | R (if present) | Backup | Covers MariaDB (HSS, MMTel, EasyIMS), `/etc/easyims`, sealed secrets, SMSC SQLite (`/var/lib/vectorcore-smsc`); encrypted; audited | C, A |
| BKP-03 | R (if present) | Restore to a new VM | Needs the recovery key; after restore, handsets register and call without re-provisioning; SMS queue and MMTel settings kept | T, S |
| BKP-04 | - (if present) | Scheduled off-box backup | Runs and lands on the target | C |

### 3.20 UPG: upgrade path

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| UPG-01 | R | N-1 → N in place | Install N-1, create data (subscribers, carriers, DIDs, MMTel settings, queued SMS, traces), run N's `install.sh`: config, DB, key, deployed IMS kept; handsets re-register; calls, SMS, PSTN work; no false drift | C, T, S |
| UPG-02 | - | Package updates | `apt upgrade` keeps the held Kamailio packages; own-built P-CSCF modules still load | C |
| UPG-03 | - | Kernel update | rtpengine kernel module rebuilt or userspace fallback shown in the UI | S |
| UPG-04 | - | Downgrade / rollback to N-1 | Record the documented path (none as of 2026-12-14: N/A with a gap entry) | - |

### 3.21 REC: reboot, power loss, failures

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| REC-01 | R | Graceful reboot of fat-ims | All units back, Health green within 5 min, handsets re-register by themselves, calls work | S, T, boot time |
| REC-02 | R | Power loss (Proxmox stop) during calls, queued SMS and a pending network change | Boot guard reverts the pending change; MariaDB recovers; SMS queue intact; audit chain intact; no manual repair | S, C |
| REC-03 | - | Kill each NF (`kamailio-pcscf/-icscf/-scscf/-tas`, pyHSS, rtpengine, Asterisk, SMSC, mmtel, MariaDB, Redis, named) | systemd restarts it; Health shows and clears the fault; expected impact only (S-CSCF loses registrations, phones re-register) | S, L |
| REC-04 | - | Core restarts | Restart the Open5GS PCRF, SMF, then the whole core: Diameter/N5 reconnect; phones re-attach and re-register | S, T |
| REC-05 | - | Carrier and OCS loss | Carrier down: PSTN calls fail over or fail cleanly, and recover. OCS down: see CHG-05 | T |
| REC-06 | - | Clock and disk | NTP sources lost: chrony keeps serving if set. Disk at 95 %: services keep running; record what Health shows | S |

### 3.22 SOAK: load and endurance

Defaults: N = 500 registrations, C = 50 concurrent calls, H = 24 hours. Raise them if the hardware allows, and record the values used. Load comes from sipp_ipsec (IPsec on, N5 off) plus the real handsets making calls on a schedule. Provision N subscribers first.

| ID | Gate | Check | Pass when | Evidence |
|---|---|---|---|---|
| SOAK-01 | R | Registration burst | N registrations at a steady rate: all 200, no 5xx; record registrations per second | C, G |
| SOAK-02 | R | Steady state for H hours | C concurrent calls with RTP, re-registrations, SMS every minute: no unit restart, no 5xx beyond the injected ones, handset calls succeed every hour | G (whole window), S Health |
| SOAK-03 | R | No leaks | After the run, dialogs, rtpengine sessions, IPsec SAs, N5/Rx sessions and DB connections return to baseline; memory growth of any unit < 10 % over the last H/2. *Was a known issue at 2617e09 (one dialog ref leaked per PCF-ended call); fixed since (Kamailio patch 0014)* | G, C |
| SOAK-04 | - | Media quality | MOS, jitter and loss panels stable; rtpengine in kernel mode | G |
| SOAK-05 | - | PSTN load | About 30 transcoded calls per core (ADR-0025 estimate): audio clean, CPU recorded | G, H |

## 4. Deferred from the dev lab

Until 2026-12-13 the dev lab had no radio and no real handsets. Since then it has a real eNodeB and gNodeB with real phones (working baseline), SigScale's OCS and CHF and free5GC's CHF; Wi-Fi calling still ran with a software UE only. These items are left for the FAT. Each one must be run here, including the ones the dev lab has already seen.

| Deferred item | Cases |
|---|---|
| VoWiFi IMS side on the appliance: Wi-Fi badges and access changes | WIFI-05, WIFI-06, WIFI-13 |
| The 403 wrong-APN refusal | WIFI-09 |
| QoS for Wi-Fi: Off and Same as cellular | WIFI-10, WIFI-11, WIFI-12 |
| The ePDG probe on Health | WIFI-03, WIFI-04 |
| The VoWiFi GUI pages (Packet core, IMS setup card, Health section, subscriber Access card, Overview split) | WIFI-01, WIFI-02, WIFI-03, WIFI-05, WIFI-06 |
| Through both ePDGs with real phones: vectorcore-ePDG + vectorcore-aaa, and osmo-epdg + strongswan-epdg (the community branches) | The whole WIFI matrix, run once per ePDG |
| LTE ↔ Wi-Fi handover | WIFI-14, WIFI-15, WIFI-16 |
| Real handsets: iPhone on 001-01, Pixel via CoIMS (and Samsung where it registers). The dev lab has seen VoLTE and 4G↔5G calls, SMS, spoken confirmations and an AKAv2-MD5 Samsung; not Wi-Fi | REG-01…03, REG-13, WIFI-05, WIFI-06, and every case marked H |
| The ePDG DNS name (public DNS sinkholes 001-01) | §1.5 record, WIFI-03, WIFI-04 |
| Charging with the operator's own OCS or CHF (the dev lab used SigScale and free5GC) | CHG-01…09 |

Other dev-lab gaps carried here:

| Gap | Cases |
|---|---|
| QCI 1 / 5QI 1 bearers on a real RAN. The dev lab's real radios showed QCI 1 bearers on VoLTE calls and a 5QI 1 flow on the NR leg of 4G↔5G calls (after the N5 flow-direction fix); VoNR ↔ VoNR not seen yet | POL-01, POL-02, CALL-02, CALL-03 |
| IPsec with real handsets (seen in the dev lab since 2026-12-13; repeat here) | REG-01…04 |
| Non-IPsec TCP path | REG-07 |
| Ut/XCAP and conference from handsets | MMT-08, MMT-11 |
| A real SIP trunk | PSTN-02…18 |
| OSPF/BGP against real routers and syslog log shipping | RTE, OBS-10, OBS-11 |

Known issues that were open at 2617e09, all fixed since; the cases named re-check them: HSS de-registration not reaching the S-CSCF (SUB-06), Advanced-mode iFC edit restarting only pyHSS (SUB-11), module rebuilds not restarting Kamailio (CFG-11), a dialog ref leaked per PCF-ended call (SOAK-03), FAILED_RESOURCES_ALLOCATION on a registration session only logged (REG-11), SMSC `sip:tel:` in 202 responses and SIP code lost after a 408 (SMS-01, SMS-05; SMSC patches 0014 and 0015), old BIND zone file left after a domain change (NET-16), rollback job counting no-op starts (CFG-05), no separate core-facing P-CSCF address for Rx/N5 (NET-12; now the optional core-facing address).

Found and fixed on the dev lab's real radios (2026-12-13/14), re-checked here: the N5 flow descriptions had uplink and downlink reversed, so NR phones or their gNB refused the 5QI 1 flow (POL-02, CALL-02, CALL-03); Open5GS's freeDiameter `dbg_msg_dumps` extension deadlocked the PCRF and HSS when a peer dropped (§1.5, REC-04); phones that register with AKAv2-MD5 were refused (REG-13); the HSS profile lacked the `sip:+MSISDN`/`tel:+MSISDN` forms (SUB-01).

## 5. Exit criteria and results

### 5.1 Exit criteria

**Pass (release can ship):**
- every `R` case is Pass, or N/A for a feature the release does not contain, with the owner's written acceptance of the N/A;
- the install from zero (§2) completed from the docs alone, and every doc gap is fixed or filed;
- every item in §4 was run;
- no open S1 or S2 finding;
- SOAK-02 ran its full H hours.

**Blocks the release (any one):**
- a failed `R` case without an owner-accepted N/A;
- any emergency number reaching a carrier, or a deploy possible without the acknowledgement;
- any secret exposed: a canary hit, a key in the UI, API, logs, traces or job logs;
- an RBAC bypass, or a broken audit chain;
- confirm-or-rollback failing to restore (a lock-out that needs the console);
- data loss after reboot, power loss or upgrade;
- a unit in a restart loop, or SOAK leaks;
- if VoWiFi ships: no registration and call with audio through the vectorcore ePDG on an iPhone.

**Does not block (filed, fixed later):** S3/S4 findings, `-` case failures with a workaround, doc gaps fixed in the docs before release.

**Retest rule.** A fix means a new build. Re-run the failed case, the cases it depends on, and the smoke set (INS-09, REG-01, CALL-01, POL-01, PSTN-04, SMS-01, WIFI-07) on that build. Record the new version.

### 5.2 Results file (template)

Copy into `fat-<date>/results.md`.

```
# FAT results <date>

Build under test: easyims-<version> (<commit>)   N-1 build: <version>
Tester(s): <names>        Host: <proxmox host label>   Dates: <from> to <to>
Placeholders used: <MCC>-<MNC>=…  <EASYIMS_MGMT_IP>=…  <EASYIMS_PCSCF_IP>=…  <CORE_IP>=…  (all of §0)
Versions: Ubuntu …  Open5GS …  vectorcore-ePDG/aaa …  osmo-epdg/strongswan-epdg …  RAN …  OCS …  carrier …
Handsets: <model / OS build / baseband / SIM> for each
SOAK values: N=…  C=…  H=…
```

| Case | Gate | Result (Pass / Fail / Blocked / N/A) | Date | Tester | Build | Evidence (folder, trace/job IDs) | Finding # | Notes |
|---|---|---|---|---|---|---|---|---|
| INS-01 | R | | | | | | | |
| … | | | | | | | | |

Findings:

| # | Case | Severity (S1-S4) | Summary | Status | Fixed in build | Retest result |
|---|---|---|---|---|---|---|
| 1 | | | | | | |

Handset matrix (from the test strategy):

| Handset | OS / modem | SIM | VoLTE reg | IPsec | QCI1 bearer | VoNR | Wi-Fi (vc) | Wi-Fi (osmo) | Handover | SMS | CDIV | CLIR | Conference | Ut | Notes |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| | | | | | | | | | | | | | | | |

Summary: `R` cases passed …/…, N/A …; `-` cases passed …/…; open findings S1 … S2 … S3 … S4 …; doc gaps …

Sign-off: owner ______ date ______ verdict: release / no release
