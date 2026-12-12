# Test strategy

- **Status:** Proposed (Phase 0, revised 2026-12-10)
- **Date:** 2026-12-10
- **Evidence:** [research/11-technology-stack.md](../research/11-technology-stack.md) §4

The brief's acceptance criteria require proof that things work, not just that the UI renders. Tests are layered so each layer runs where it can.

**When:** the owner wants the product built in full first. This strategy is therefore carried out in **roadmap Phase 8**, after the feature-complete milestone ([roadmap.md](roadmap.md)). The "When" column below describes the cadence **from Phase 9 on**, once tests become merge gates. Until a feature passes the relevant level, it is labelled "built, unverified".

The final, end-to-end check on a separate host with real radio, handsets and every external NF is the
[final acceptance test](../testing/final-acceptance-test.md). The Docker dev lab used for S1/S2 is in
[`test/lab/`](../../test/lab/README.md).

## 1. Levels

| Level | Scope | Where | When |
|---|---|---|---|
| Unit | Go packages (renderers, validators, saga, crypto, parsers), React components | CI | Every commit |
| Golden / determinism | Every adapter's rendered output for fixture models is byte-identical, and native validators pass (`kamailio -c`, `named-checkzone`, `nft -c` in a container or VM *build step*, never at runtime) | CI | Every commit |
| Integration | API ↔ PostgreSQL; agent ↔ systemd in a VM; pyHSS adapter against a real pyHSS; the read-only Open5GS import connector against MongoDB loaded with Open5GS fixture documents per release line | CI (service containers allowed for **test dependencies only**) | Every commit |
| **S0: health** | Install the packages on a fresh VM, run the setup wizard through the API, run the health check | CI VM | Every PR |
| **S1: core e2e** | SIPp 3.8 in network namespaces: REGISTER with AKAv1-MD5 (`aka_K`/`aka_OP`), INVITE, RTP both ways (`-3` exit code on RTP failure), BYE. Supplementary-service scenarios: multi-party SIPp (CDIV, barring, CLIR, ACR, DND). PSTN scenarios against a SIPp "carrier" (registration and IP auth, failover, AMR-WB↔G.711 when the codec pack is installed) | CI VM (native EasyIMS install) | Every PR touching IMS paths, plus nightly |
| **S2: 5GC lab** | Open5GS (Docker, test only) + UERANSIM 3.4 UE with an `ims` DNN; SIPp/test UE bound to the UE tun address, so traffic goes through the UPF to the P-CSCF; N5 when enabled | Nightly lab VM | Nightly |
| **S3: EPC lab** | Open5GS EPC + srsRAN_4G (ZMQ) for the VoLTE path, with Rx dedicated bearer verification (QCI 1) | Nightly lab | Nightly |
| **S4: devices** | Real handsets on the lab RAN: registration with IPsec, calls, dedicated bearer, CDIV, CLIR, 3-way calling, Ut | Owner's lab | Before each release |
| Network lab | VM matrix for the transaction engine: every interface type, lock-out scenarios, reboot inside the window, netplan takeover, a foreign networkd restart mid-transaction, bonds and bridges with traffic | Nightly VM lab | Nightly |
| Upgrade | Install release N-1, create data, upgrade to N, verify, roll back to N-1, verify | CI VM | Every release |
| UI e2e | Playwright against the S0 VM (flows: setup wizard, add subscriber, add carrier, network transaction with confirm), plus an axe accessibility check | CI | Every PR touching `web/` |
| Security | govulncheck, gosec, osv-scanner, secret-canary scan of all logs after the S1 suite, SIP/Diameter fuzz | CI | Every PR; fuzzing in Phase 8 and before each release |

## 2. Known coverage gaps (stated, not hidden)

- **IPsec sec-agree:** no maintained open-source UE supports it, so it is covered only at S4 (devices). A Go test UE with XFRM support is a possible later addition.
- **Ut/GBA:** GBA is not supported. Ut with digest or source-IP binding is covered at S1 (HTTP client) and S4.
- **EVS transcoding:** only with an operator-supplied library, so it is not in CI.
- **Real carrier behaviour:** only when a test trunk is available (Q7).

## 3. Device matrix (template, filled in during Phase 8)

| Handset | OS / modem | SIM | VoLTE reg | IPsec | QCI1 bearer | VoNR | CDIV | CLIR | 3-way | Ut | Notes |
|---|---|---|---|---|---|---|---|---|---|---|---|
| (TBD from Q5) | | | | | | | | | | | |

## 4. Acceptance criteria mapping

| Brief acceptance item | Evidence |
|---|---|
| Installation | S0 on clean 26.04, plus the upgrade suite |
| Networking | The network lab matrix, plus a reboot persistence test |
| IMS components healthy | S0 health check, plus S1 |
| Subscriber provisioning | Integration (pyHSS, TAS projection, XCAP; Open5GS import read path), plus S1/S2 using subscribers created through the UI wizard |
| Registration | S1 (SIPp AKA), S2/S3 (through the core), S4 (devices with IPsec) |
| Calling with two-way RTP | S1 RTP checks, rtpengine `query` counters, S4 |
| VoLTE / VoNR | S3 / S2 signalling, plus S4 devices with bearer evidence (pcap of Gx RAR, dedicated bearer, or N5) |
| Supplementary services | S1 multi-party scenarios, plus S4 |
| PSTN | S1 carrier scenarios, plus a real trunk if available |
| Diagnostics | The health check runs in S0, plus injected-fault tests (stopped NF, broken binding, missing Rx peer) asserting the explanation output |
| No shell needed | The UI e2e flows cover every admin task in the brief, and a checklist in the release process |
