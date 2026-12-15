# Risks, open questions and dependencies

- **Status:** Living document (Phase 0 baseline; as-built notes, lab and real-radio findings and the owner's answers added up to 2026-12-14)
- **Date:** 2026-12-10

Likelihood and impact are rated H (high), M (medium) or L (low).

## 1. Risk register

| ID | Risk | L | I | Mitigation | Retire by |
|---|---|---|---|---|---|
| R-01 | The rtpengine `nft_rtpengine` DKMS module fails to build on kernel 7.0, or on later kernels (7.1+ needs commit `36a347e`, which is not in mr26.0) | M | M | Userspace fallback, built in and shown in the UI. Stay on the GA kernel. Move to 26.3 or backport. DKMS matrix in CI from Phase 9. *As built: rtpengine comes from the Ubuntu archive without the DKMS kernel module, so media is forwarded in userspace* | Phase 8, then continuous |
| R-02 | The core operator doesn't configure the PCRF peer or QCI 1 policy, so there is no VoLTE QoS | M | M | Exact snippets in the core requirements sheet (Open5GS `pcrf.conf` line and PCC template), CER classification, a "QoS degraded" status. Calls still work on QCI 5 | Phase 4 |
| R-03 | No released Kamailio N5 support, so VoNR runs without 5QI 1 | H | M | Carry PR #5068 as an experimental patch. Go AF shim as fallback. Mark VoNR QoS experimental. *As built (ADR-0022): N5 from the P-CSCF script, not PR #5068. Verified on real phones on 2026-12-13 (baseline): the gNB set up the 5QI 1 flow for an iPhone on NR, once the reversed flow descriptions were fixed (`92323f9`). 5G↔5G not verified yet* | Phase 4 (decision), Phase 8 (evidence) |
| R-04 | pyHSS or its dependencies fail on Python 3.14 (26.04) or 3.12 (24.04) | M | H | Fix upstream. Fallback: an EasyIMS-built venv package. *As built: pyHSS 2.0.2 in its own venv under `/opt/pyhss` on 26.04's Python, running in the lab* | Phase 8 |
| R-05 | pyHSS defects on its PostgreSQL backend; iFC template path resolution under our units | M | M | MariaDB fallback (ADR-0013). `WorkingDirectory=` handling. *As built (ADR-0022): MariaDB, as on VM 103* | Phase 8 |
| R-06 | `ims_ipsec_pcscf` crash bugs (#5250, #5147, #5113, #5112, #5121); SAs lost on P-CSCF restart | H | H | Watchdog restart. Schedule disruptive restarts. Track upstream fixes; patch the package if needed. Device tests. *As built (ADR-0024): the IPsec, usrloc, registrar and qos modules from upstream master, with the tunnel life-cycle fixes; registrations and SAs survive a P-CSCF restart (`pcscf-location-reset`)* | Phase 8 |
| R-07 | IPv6 behaviour of the IMS modules (IPsec, Rx flow descriptions) untested | M | M | IPv4-first for v1 access, with IPv6 marked experimental until tested | Phase 8 |
| R-08 | Commercial UEs won't enable VoLTE/VoNR on test PLMNs without carrier config or an ISIM | H | H | Device matrix. Document known-good handsets and SIMs (e.g. sysmoISIM). Guidance on carrier-config overrides. *Seen on real radios (baseline): an iPhone and a Samsung registered and called on 001-01; a Pixel 7 registered on 5G but its gNB refused the 5QI 1 flow (VoNR off on the phone); one Samsung registers only with AKAv2-MD5, which the S-CSCF now accepts (`scscf.allow_akav2`, on by default)* | Phase 8 |
| R-09 | SQN interplay: pyHSS steps +100 and the core's HSS keeps its own SQN (Open5GS +32). Both use the same USIM keys, so AUTS resyncs ping-pong | M | M | Accept resyncs (functional). Monitor the resync rate per subscriber. Propose a configurable SQN step/IND upstream (#266) | Phase 8 |
| R-10 | Open5GS subscriber schema changes break the **read-only** import connector | M | L | Typed, version-aware reads; unparseable documents are skipped and reported, never guessed. Fixtures per release. Nothing is ever written to Open5GS | Phase 4, continuous |
| R-11 | Build-first ordering: all testing in Phase 8 concentrates defect discovery late, including in risky assumptions (R-01, R-04, R-05, multi-homed P-CSCF) | H | M | Native validators built into the product. A designed fallback for each risky component. Adapter interfaces allow swaps. Phase 8 sized for rework. Features stay "built, unverified" until verified | Phase 8 |
| R-12 | Diverted calls re-enter as originating sessions (no orig-after-diversion case in Kamailio): double barring, CLIR on the wrong party, loops | M | M | History-Info guards. Dedicated e2e tests. *As built (ADR-0029): a request whose History-Info has a cause skips the caller's services; the limit is configurable (default 5)* | Phase 8 |
| R-13 | Handsets don't use Ut on private PLMNs (Android default is off); UE trust of a private CA for Ut | H | L | The UI is the primary path. Ut is best effort. *As built: Ut over plain HTTP by default, optional self-signed HTTPS* | Phase 8 |
| R-14 | Conference focus interop (REFER with Replaces, conference event, `sec-agree`, AMR) | M | M | Provisional SylkServer adapter; comparison with exit criteria in Phase 8; FreeSWITCH adapter as alternate. *As built (ADR-0029): Asterisk 22 `asterisk-conference` over ARI instead; verified with simulated phones, not yet on real phones* | Phase 8 |
| R-15 | Rx/N5 flow descriptions wrong when rtpengine anchors media | M | M | pcap verification. Configurable anchoring. *Found on real radios: the N5 flow descriptions had uplink and downlink reversed; fixed in `92323f9` and guarded by `TestN5FlowDescriptionsPointAtTheUE`* | Phase 8 |
| R-16 | AMR/AMR-WB/EVS patent and licence exposure for transcoding | M | M | Opt-in codec pack with notice. EVS is bring-your-own. Legal review before marketing | Phase 6 |
| R-17 | networkd edge cases: bond and bridge reload with active members, stale routes after rollback with `ManageForeignRoutes=no`, another package restarting networkd mid-transaction, resolved per-link DNS on a ULA-only dummy | M | H | Post-apply re-verification in the engine. VM lab test matrix | Phase 8 |
| R-18 | Browser confirm when the management IP changes (CORS, certificate SANs) | M | M | Pre-issued certificate with the new SAN. A recommended dedicated management interface | Phase 2 (build), Phase 8 (verify) |
| R-19 | Secure Boot: MOK enrollment for DKMS needs console access | M | L | Installer guidance. Userspace mode until enrolled | Phase 2 |
| R-20 | systemd hardening breaks Python services or Kamailio modules | M | M | Per-unit hardening tests | Phase 8 |
| R-21 | Single-maintainer dependencies: go-diameter, and pyHSS (2–3 people) | M | M | Pin versions. Contribute upstream. Adapter interfaces allow replacement | Continuous |
| R-22 | Kamailio 6.1 backport lag; open IMS defects (e.g. #5027) | M | M | Patch-carrying package build. Move to 6.2 when released. CI against nightlies. *As built (ADR-0022, ADR-0024): Ubuntu's Kamailio 6.0.5, held, with twelve modules EasyIMS builds from source with its patches* | Continuous |
| R-23 | APT repo hosting limits (GitHub Pages ~1 GB, terms) | M | L | Object storage behind a fixed hostname | Q4 |
| R-24 | openapi-typescript and openapi-fetch in maintenance mode | L | L | orval, or pin the frozen versions. *As built: openapi-typescript and openapi-fetch, pinned in `web/package.json`* | Phase 1 |
| R-25 | No open-source IPsec-capable test UE, so IPsec is covered only by devices | H | M | Device matrix every release. A possible EasyIMS Go test UE with XFRM later. *In the lab: sipp_ipsec (pinned in the dev lab) covers IPsec with simulated phones; real phones cover the rest* | Phase 8 |
| R-26 | S-CSCF `db_mode=0` loses registrations on restart | H | L | UEs re-register. Restarts scheduled. Revisit with 6.2. *As built: the S-CSCF runs `ims_usrloc_scscf` with `db_mode` 1 (write-through), with patches 0012 and 0013, so registrations survive a restart* | Phase 8 |
| R-27 | Users assume emergency calling works | L | H | Explicit unsupported statement, setup acknowledgement, configurable response (ADR-0020). *As built (ADR-0025): no 911 routing; 380 by default; `999` is a locally answered test number; the PSTN page says so. The IMS setup wizard requires a recorded, audited acknowledgement before it deploys (built 2026-12-12, unverified)* | Phase 3 |
| R-28 | Plaintext keys in the pyHSS database (and the import connector holds a read credential to the Open5GS DB, which also stores keys in plaintext) | H | H | Isolation, encrypted backups, FDE guidance, upstream proposal. Import credential encrypted, read-only role recommended | Continuous |
| R-29 | I-CSCF needs a restart for S-CSCF table changes | L | L | Rare change; batched | — |
| R-31 | Settings catalog incomplete or wrong (types and defaults parsed from upstream docs) | M | M | Generated from upstream sources per pinned version, plus a hand-corrected overlay. Unknown keys in files are still shown and editable | Phase 3 |
| R-32 | Format-preserving edits corrupt a file or drop comments | M | H | Native validation before every apply. Review diff of every edit. Round-trip property tests in Phase 8 | Phase 8 |
| R-30 | Scope and effort (≈46–67 engineer-weeks) | M | H | Phase gates. Optional modules (Ut, conference, PSTN B2BUA) can slip without blocking the core | Continuous |
| R-33 | FRR's canonical form changes between versions (or between the 26.04 archive's 10.5.1 and a 24.04 stream), so EasyIMS's rendered `frr.conf` no longer reloads to an empty delta and every apply resets BGP sessions | M | H | Golden test `TestFRRCanonical` runs every fixture in each pinned FRR image (`vtysh -C`, load, `frr-reload.py --test` must be empty). Post-apply residual check rolls back a renderer mismatch. Pin FRR in the APT snapshot and run the test before promoting a new FRR (ADR-0023) | Continuous |
| R-34 | systemd-networkd removes zebra's nexthops on `networkctl reload` or `reconfigure`, dropping learned routes | M | M | `ManageForeignNextHops=no` in EasyIMS's networkd drop-in. Lab case L16 (plan §11.3). *Built 2026-12-12, unverified* | Phase 8 (L16) |
| R-35 | OSPF keys and BGP passwords are in clear text in `/etc/frr/frr.conf` (FRR has no secret indirection) | M | M | Keys live in the secret store; only the agent substitutes them into the file (0640 root:frr). The API, history, logs and GUI see placeholders. FRR is restarted, not reloaded through `systemctl reload frr`, which logs the file. Rotate per link and neighbor | Continuous |
| R-36 | The Ubuntu archive's FRR lags upstream fixes (security or routing bugs fixed in later 10.x) | M | M | Archive FRR gets Canonical security updates. One such bug is already worked around: 10.5 ignores BFD Down for a BGP neighbor without its own timers, so EasyIMS always writes them (plan §15). A critical upstream fix is mirrored from FRR's own stream into the EasyIMS repo after the golden test passes | Continuous |
| R-37 | Wi-Fi calling on Android: a Pixel, a Galaxy S22 and a Galaxy XCover Pro on the 001-01 test PLMN don't keep Wi-Fi calling (the iPhone does), and the working path needs fixes outside EasyIMS (ePDG handover address, Open5GS SMF handover rule, GTP-U MTU, ePDG route source) | H | M | The Wi-Fi calling guide lists each requirement and its symptom; ADR-0028 records the dev lab's tests. Next: find which resolver the Android phones use for the ePDG name, and test a Pixel with CoIMS | Final acceptance test (WIFI-06) |

## 2. Open questions for the owner

Questions answered by the owner on 2026-12-10, which the design now reflects:
- **VM 103 in the owner's lab** (Kamailio P/I/S, pyHSS and rtpengine on Ubuntu 26.04) is exactly what EasyIMS must recreate, plus the GUI. It is the working reference (research note 12, `12-reference-vm103.md`, a local note that is not published).
- EasyIMS is the IMS stack only. The core is the user's.
- Open5GS is first-class, but EasyIMS never controls it.
- Everything is wizard- or workflow-driven.
- Keeping subscribers matched in the core is the user's job.
- A read-only Open5GS subscriber import is wanted as an option.
- Build everything first; testing and refactoring come at the end.

The old questions about `pcrf.conf`, Open5GS provisioning tiers and open5gs-nms are therefore closed.

The dynamic routing questions (OSPF and BGP, [ADR-0023](../decisions/0023-dynamic-routing-frr.md)) were answered by the owner on 2026-12-11: accept every learned route behind the always-on guard; host-only routing with forwarding off; the management interface may be the transit, with a warning; the lab reuses 172.16.0.0/24 with two reserved addresses, OSPF area 0.0.0.51 and HMAC authentication; FRR from the Ubuntu archive; IPv6 in phase R3. See [the plan](l3-routing-plan.md) §14.

| ID | Question | Recommendation |
|---|---|---|
| **Q1** | VoNR N5: may EasyIMS register its P-CSCF as an AF in the core's NRF? That is runtime state in the core, not config | **Answered 2026-12-10: no**, not with the owner's cores. NRF/BSF discovery queries only. Testing uses the dev lab's own Open5GS core (a VM since 2026-12-13; it was Docker on the dev host before) |
| **Q2** | Licence: AGPL-3.0-only for the appliance, MIT for reusable libraries? | Yes |
| **Q3** | The brief says research stays local, yet also asks for `docs/research/`. Should `docs/research/` be published in the public repo, or kept local with only ADRs and architecture published? | **Answered 2026-12-10: local.** `docs/research/` is gitignored; architecture, ADRs and implementation docs are published |
| **Q4** | APT repo hosting: GitHub Pages to start, or object storage from day one? | Object storage with a fixed hostname, if available |
| **Q5** | Which handsets and SIMs are available for the device matrix (VoLTE, VoNR, IPsec, Ut)? | Needed by Phase 8. **In use since 2026-12-13:** an iPhone 14 Pro Max, Samsung phones and a Pixel 7 on test SIMs (baseline) |
| **Q6** | Is there a lab RAN (eNB/gNB) attached to an Open5GS test core for device tests? | **Answered: yes.** Since 2026-12-13 an eNodeB and a gNodeB reach the lab's Open5GS 2.8 core (baseline) |
| **Q7** | Is a real SIP trunk (test DID) available for testing? | Nice to have, Phase 8 |
| **Q8** | Is arm64 a target for v1? | No; amd64 only in v1 |
| **Q9** | Open5GS subscriber import: ship the one-shot import wizard in v1 and leave **auto-sync** for later, or build auto-sync in v1 too? | **Answered 2026-12-10: yes.** One-shot import in v1 (Phase 4); auto-sync after v1. The interface is designed for it now |

## 3. External dependencies

| Dependency | Version (pinned) | Source | Licence | Notes |
|---|---|---|---|---|
| Ubuntu | 26.04 LTS (24.04 HWE secondary) | Canonical | — | ADR-0001 |
| Kamailio | 6.1.x (6.1.6) | deb.kamailio.org `kamailio61` | GPL-2.0+ | `kamailio-ims-modules`, `-postgres-modules`, `-extra-modules` (xhttp_prom), `-utils-modules`. *As built (ADR-0022, ADR-0024): Ubuntu's 6.0.5 from the archive, held: `kamailio-ims-modules`, `-mysql-`, `-tls-`, `-xml-`, `-json-`, `-presence-`, `-utils-`, `-extra-` and `-sctp-modules`; twelve modules rebuilt from source at install time* |
| rtpengine | 26.0 LTS | rtpengine.dfx.at | GPL-3.0 | `rtpengine-daemon`, `-kernel-dkms`, `-utils`. *As built (ADR-0022): the Ubuntu archive's `rtpengine-daemon` and `rtpengine-utils` (13.5 on 26.04), no DKMS module* |
| pyHSS | 2.0.2 | Osmocom OBS / GitHub `pyhss/pyhss` | AGPL-3.0 | Plus `python3-psycopg2`, `python3-sctp` |
| PostgreSQL | 18 | Ubuntu main | PostgreSQL | *Not used (ADR-0022): MariaDB from the archive (11.8 on 26.04) serves Kamailio, pyHSS, the MMTel service and EasyIMS* |
| Valkey | 9.0 | Ubuntu main | BSD-3 | pyHSS bus. *Not used (ADR-0022): Redis (`redis-server`) from the archive* |
| BIND9 | archive | Ubuntu main | MPL-2.0 | Own instance |
| chrony | archive | Ubuntu main | GPL-2.0 | NTS |
| nftables | archive | Ubuntu main | GPL-2.0 | — |
| FRRouting (FRR) | 10.5.1 (26.04 archive) | Ubuntu main (`frr`, `frr-pythontools`) | GPL-2.0+ | Dynamic routing (ADR-0023); installed stopped, started when routing is set up |
| prometheus-frr-exporter | 1.10.0 (archive) | Ubuntu universe | MIT | FRR metrics on 127.0.0.1 for the Prometheus `frr` job |
| OpenXCAP | 3.2.x + EasyIMS patches | AG Projects (rebuilt) | GPL | Optional (Ut). *Not used (ADR-0029): `easyims-mmtel` has its own Ut/XCAP server* |
| SylkServer (provisional) or FreeSWITCH (fallback) | packaged for 26.04 / EasyIMS build | AG Projects / SignalWire | GPL / MPL-1.1 | Optional (conference). *Not used (ADR-0029): a second Asterisk 22 instance is the conference focus* |
| libavcodec-extra | archive | Ubuntu universe | GPL-3.0 | Optional codec pack. *Not used (ADR-0025): the PSTN gateway transcodes* |
| Asterisk | 22.x | Ubuntu archive | GPL-2.0 | Optional per-carrier B2BUA. *As built (ADR-0025): the PSTN gateway (IBCF/MGCF and TrGW). It includes `codec_amr`, whose opencore-amr and vo-amrwbenc libraries are Apache-2.0* |
| VectorCore SMSC | `55bb8b1` + EasyIMS patches 0001–0017 | GitHub `vectorcore-mobile/vectorcore-smsc`, vendored | Apache-2.0 | ADR-0027; built into the release tarball |
| Prometheus, exporters | archive | Ubuntu (`prometheus`, node, MariaDB and Redis exporters) | Apache-2.0 | ADR-0019; loopback only |
| Grafana OSS | one major version, held (13.x) | Grafana Labs' APT repository, pinned signing key | AGPL-3.0 | ADR-0019; served behind EasyIMS's login at `/grafana/` |
| Asterisk core sounds (English) | archive | Ubuntu `asterisk-core-sounds-en-wav` | CC BY-SA 3.0 | Spoken confirmations and the out-of-credit announcement; see `THIRD_PARTY_NOTICES.md` |
| Open5GS | 2.7.x–2.8.x | external, user-run | AGPL-3.0 | First-class core. Never installed, configured or written to by EasyIMS. Read by the optional import connector only |
| mongo-go-driver | v2 | Go module | Apache-2.0 | Read-only Open5GS import connector only |
| Go toolchain | 1.27 | go.dev | BSD | Build only |
| Node / React toolchain | per lockfile | npm | MIT etc. | Build only |
| Test: SIPp 3.8, UERANSIM 3.4, srsRAN_4G | — | — | GPL / AGPL | Phase 8 lab and CI only. *In the dev lab: sipp_ipsec and UERANSIM 3.3.0, and a real eNodeB and gNodeB* |
