# Phased implementation roadmap

- **Status:** Proposed (Phase 0, revised 2026-12-10). Phase 1 waits for the owner's review of the Phase 0 architecture.
- **Date:** 2026-12-10

**Build first, then test.** As the owner directed:
- Phases 1–7 build the complete product.
- Phase 8 tests and fixes it, and Phase 9 refactors it and hardens the release.
- No phase before 8 is gated on tests or lab results.

Effort figures are rough estimates in **engineer-weeks**, to size the phases against each other. They are not commitments. Each phase builds its own UI pages. Phase 7 completes the cross-cutting dashboard, real-time views and responsive polish.

## Ground rules for every phase

- **Branches:** feature branches and pull requests into `main`, never direct pushes. Conventional Commits.
- **CI during the build phases:** build, lint, type-check and static analysis (CodeQL, govulncheck) only.
- **Real components only:** every feature is built against the real components (Kamailio, pyHSS, rtpengine, OpenXCAP, systemd, networkd, nftables). No mock data or stub functionality in the product.
- **Native validators are product features, not tests:**
  - `kamailio -c`, `named-checkzone`, `nft -c` and `rtpengine --config-only`-style checks;
  - the transaction engine's pre-checks.

  They are built in from the start, because the brief forbids applying unvalidated configuration.
- **Status labels:** a feature that has been built but not yet verified is labelled **"built, unverified"** in the feature list (`docs/implementation/feature-status.md`). Nothing is described as working, in the docs, README or release notes, until Phase 8 has verified it. This keeps to the brief's "never claim a feature works without testing it".
- **Records:** every new decision gets an ADR. Every known limitation is written down.

## Phase 1: Foundations (≈4–6 wk)

1. **Repository and CI:**
   - Go module and the `web/` app;
   - golangci-lint, gofumpt, eslint and prettier;
   - GitHub Actions (build and lint), CodeQL, govulncheck, osv-scanner, SBOM;
   - release tooling skeleton;
   - `CONTRIBUTING.md`, `SECURITY.md`, `LICENSE` (after Q2).
2. **Backend foundation:**
   - the huma API with OpenAPI, and the orval client;
   - auth: argon2id, sessions, CSRF, passkeys and TOTP, RBAC, API tokens, rate limiting;
   - append-only audit with a hash chain; structured logging with secret redaction;
   - goose migrations and the sqlc store;
   - the secrets package (systemd-creds KEK, envelope encryption).
3. **Configuration engine core (Cockpit model, ADR-0014):**
   - drafts, revisions, snapshots, the review/validate/apply/verify/rollback pipeline, and the external-change watcher;
   - format-preserving parsers and editors (`cfgformat`) for Kamailio cfg, YAML, INI and XML;
   - the settings catalog format, plus the generator for Kamailio module docs;
   - the agent RPC (Unix socket with peer credentials) for file writes and unit control over D-Bus;
   - in the UI: the generic Settings view, the GUI ⇄ Advanced toggle, the Monaco editor with Kamailio and YAML support, and the diff/merge review.
4. **Wizard and workflow framework:** a shared multi-step wizard component and a backend **job/workflow runner** (durable jobs, steps, progress over WebSocket, compensation). Every create and change flow in later phases is built on it.
5. **Service management:** unit status, start/stop/restart, the journald log stream through the agent, and the WebSocket hub.
6. **Frontend foundation:**
   - the design system (`DESIGN.md`, tokens; dark telecom aesthetic) and the shell (navigation, auth, layout);
   - pages for login, users and roles, audit, service management and logs.

**Exit:** the features are built and reviewed against this list.

## Phase 2: Bare-metal system management (≈5–7 wk)

- **Installer:** `install.sh`, the aptly repo pipeline (snapshot, sign, mirror upstream plus sources), the metapackage, EasyIMS-owned systemd unit templates, the post-install setup token, and the **setup wizard** shell.
- **Network management:**
  - the networkd renderer and the netlink reader;
  - the transaction engine (validate, snapshot, timer and boot guard, apply, browser confirm, rollback);
  - netplan import and no-op takeover;
  - wizards for dummy, VLAN, bridge and bond interfaces, IPv4/IPv6, multiple addresses, routes and MTU; statistics;
  - the recovery CLI.
- **Firewall:** the nftables generator, appliance and scoped modes, named sets.
- **Service bindings:** the model, classes and validators; the Service Bindings page and binding picker; the exposure audit; topology view v1.
- **Host services:** chrony, the internal CA and UI TLS, the `ims0` dummy interface, the ULA allocation.

## Phase 3: Core IMS (≈6–8 wk)

- **Adapters**, each with a complete settings catalog:
  - Kamailio P/I/S: default routing scripts per role (from the VM 103 reference), every core parameter and modparam, cdp XML, `listen=`, the I-CSCF tables; native validation plus canary start;
  - pyHSS: config, units with hardening drop-ins, PostgreSQL, Valkey, the HSS adapter, iFC templates;
  - rtpengine@access: config, DKMS status, userspace fallback;
  - the BIND zone and the resolved routing domain; the managed `/etc/hosts` block.
- **IPsec** sec-agree enabled, plus the non-IPsec diagnostic allowance.
- **Health monitoring:** RPC and metrics scrapers; per-NF pages (status, config, bindings, statistics, logs, history); the Diameter page.
- **Subscriber workflows v1** ([11](../architecture/11-subscriber-provisioning.md)):
  - the "Add subscriber" wizard, profiles and the provisioning saga for HSS, TAS projection and XCAP;
  - edit, disable/enable, suspend, delete and search;
  - provisioning status and reconciliation;
  - the "Core-side record must match" panel.
- **Diagnostics v1:** host, binding, service, SIP OPTIONS and Diameter probes; the built-in test UE (sipgo plus Digest-AKA) for registration and a call with RTP.

## Phase 4: Packet core integration, Open5GS first-class (≈3–5 wk)

See [08](../architecture/08-core-network-integration.md).
- **Core-connection wizard:** the Open5GS preset (2.7.x / 2.8.x) and the generic mode; UE IMS pools and the next hop, which produces EasyIMS's own routes through the network engine; Rx and N5 endpoints; QoS policy.
- **Core requirements sheet renderer:** Open5GS snippets per release (`smf.p-cscf`, the `ims` session, the QCI 1 PCC template, the `pcrf.conf` `ConnectPeer`, no-NAT guidance), the generic sheet, and PDF/Markdown export.
- **Rx enablement:** cdp peer config, the CER probe with classification, and the QoS status indicator.
- **N5:** evaluate Kamailio PR #5068 by code review and decide whether to carry it as a patch flagged experimental, or build the Go AF shim (ADR-0009).
- **Optional Open5GS subscriber import connector (read-only):**
  - the `SubscriberSource` interface;
  - typed MongoDB reads per release line;
  - the import wizard (filter, map APN/DNN to a profile, preview, saga per subscriber);
  - "Fill from Open5GS" in the Add-subscriber wizard.

  Auto-sync comes after v1 (Q9).

## Phase 5: TAS / MMTel (≈8–12 wk)

*As built ([ADR-0029](../decisions/0029-mmtel-tas-ut-own-xcap.md)): `kamailio-tas` plus `easyims-mmtel`, which holds the service logic, the simservs documents (MariaDB) and its own Ut/XCAP server with registered-address, digest and subnet authentication. No OpenXCAP, projection table or `easyims-utgw`; iFCs in the default profile, not per profile; no announcements. The conference focus is built too (Asterisk 22 `asterisk-conference` driven over ARI by `easyims-mmtel`, ADR-0029 Q1 C), not SylkServer; handset verification remains.*

- The `kamailio@tas` routing script: CDIV (all five variants), OIP/OIR, OCB/ICB, ACR, DND; History-Info; diversion-loop guards.
- The supplementary-services model, UI and profile defaults; the TAS projection with htable reload.
- iFC sets per profile; third-party REGISTER handling.
- Announcements through rtpengine play-media.
- **Conference focus:** build behind a `ConferenceFocus` adapter against the **provisional choice, SylkServer**. It is packaged for 26.04 and handles REFER and conference natively. The handset comparison against the exit criteria in [05 §2](../architecture/05-tas-mmtel.md) moves to Phase 8; FreeSWITCH `mod_conference` is the fallback adapter.
- **Ut (optional module):** the OpenXCAP simservs patch set plus a package for 26.04, the pre-commit hook, `easyims-utgw` (source-IP binding and digest), and Ut diagnostics.

## Phase 6: PSTN breakout (≈5–7 wk)

Design: research note 14, approved by the owner on 2026-12-11. It replaces the earlier Kamailio SBC + rtpengine@interconnect plan.

- The S-CSCF acts as BGCF. It normalises dialled numbers, asks the HSS (through the I-CSCF) whether a number is on-net, and sends everything else to the gateway.
- **One Asterisk 22 PSTN gateway** from the Ubuntu archive: IBCF/MGCF plus TrGW B2BUA, with AMR ↔ G.711/G.722 transcoding on by default.
- The **carrier wizard:** registration and IP-auth trunks over UDP, TCP or TLS; ordered routes with failover; dialplan normalisation; number management (inbound DID → subscriber; outbound caller ID from the subscriber's DID, else the MSISDN); caller-ID and privacy policy; channel limits.
- Test short codes `*991`–`*999`, plus `999` as a stand-in emergency number that is answered locally. 911 is rejected and never routed (ADR-0020).
- Carrier diagnostics and the PSTN overview.
- `kamailio@sbc` in front of the trunks becomes an optional hardening step for later.

## Phase 6b: Full SMSC and SMS over IMS (owner request, 2026-12-12)

The SMSC setting today only points the iFCs at an external SMSC. This phase makes EasyIMS a complete SMS service. Research note 16 and [ADR-0027](../decisions/0027-smsc-vectorcore.md) chose VectorCore SMSC, pinned and patched; the plan and tests are in [phase-6b-smsc.md](phase-6b-smsc.md).

- **SMS over IP** (TS 24.341): an IP-SM-GW/SMSC application server reached through the iFCs, handling SIP MESSAGE with `application/vnd.3gpp.sms` (RP/TP encoding).
- **MO and MT SMS**, store-and-forward with retries, and delivery on re-registration (third-party REGISTER). Delivery reports and status reports.
- **SMS between subscribers, and to and from the PSTN** through the carriers (SIP MESSAGE or SMPP, per carrier).
- **SMPP** for external applications.
- **GUI:** SMSC settings, a message log with delivery state, a "send a test SMS" tool, and per-subscriber SMS history. SMS appears in the call trace.
- **Health and metrics:** queue depth, delivery rate and failures.
- **Lab tests** with sipp_ipsec UEs and real handsets.
- SMS over NAS/SGs for UEs without IMS SMS is out of scope: it would need an MSC/VLR beside the packet core. The research note decides whether any of it is needed.

## Phase 7: Dashboard and polish (≈4–6 wk)

- The full overview dashboard from real metrics; System Health; the Events feed.
- The SIP trace ladder view, the Diameter trace view and call diagnostics.
- The topology diagram with live status.
- Bulk provisioning workflows: import with dry run, encrypted key import, export, core-match export.
- Configuration history and diff UI; the backups UI; the software updates UI.
- Responsive layouts: tablet for everything, mobile for monitoring and basic admin.
- First drafts of the guides: install, admin, Open5GS VoLTE/VoNR integration, API and troubleshooting. Every feature claim is marked unverified until Phase 8.

**Milestone: feature-complete.** Every feature in the brief is built against real components and labelled "built, unverified".

## Phase 8: Test, verify and fix (≈8–12 wk)

Everything in [test-strategy.md](test-strategy.md) runs here, and defects are fixed as they are found.
- **Automated tests, backfilled:** unit tests (renderers, validators, saga, redaction, auth) and integration tests (pyHSS adapter, agent ↔ systemd in a VM, Open5GS import against fixture documents).
- **Network VM lab:** every interface type, the lock-out matrix, reboot inside the rollback window, netplan takeover, bonds and bridges carrying traffic.
- **Signalling labs:**
  - S0 (health);
  - S1 (SIPp plus AKA in netns);
  - S2 (UERANSIM plus Open5GS in Docker, test only);
  - S3 (srsRAN_4G plus Open5GS EPC, Rx and QCI 1).
- **Device tests:** VoLTE and VoNR registration, calls, IPsec and the dedicated bearer; CDIV, CLIR, barring, 3-way calling; Ut best effort.
- **Conference focus comparison:** SylkServer vs FreeSWITCH against the [05 §2](../architecture/05-tas-mmtel.md) criteria. Swap adapters if needed.
- **N5 decision** confirmed with evidence: experimental or deferred.
- **PSTN:** a SIPp "carrier" (failover, AMR-WB↔G.711 transcoding) and a real SIP trunk if available (Q7).
- **Install, upgrade and failure tests:**
  - clean 26.04 and 24.04 HWE installs;
  - upgrade and rollback across two builds;
  - kill each NF, DB outage, Diameter peer loss, kernel update without DKMS.
- **Security review:** auth, RBAC, injection, the agent allow-list, a secrets canary scan, systemd hardening, fuzzing of the SIP and Diameter edges.
- **Performance:** registrations per second, concurrent calls, RTP throughput in kernel vs userspace mode.
- Each verified feature changes from "built, unverified" to "verified", with evidence linked.

## Phase 9: Refactor and release hardening (≈4–6 wk)

- Refactor what testing showed was weak; pay down build-phase shortcuts.
- CI gates switch on: tests become required for merge from here on, so regressions are caught.
- Final documentation pass, with only verified claims and generated screenshots.
- Release v1.0 through the signed APT snapshot.

**Total:** roughly **46–67 engineer-weeks**. Phases 5 and 6 can overlap once Phase 3's subscriber workflows are in place.

**Trade-off of build-first ordering:** defects in the riskiest assumptions are found later, in Phase 8 rather than early. These are the DKMS build on new kernels (R-01), pyHSS on Python 3.14 and PostgreSQL (R-04, R-05), and the multi-homed P-CSCF. The design limits the cost: each has a planned fallback (userspace rtpengine, the MariaDB backend, an EasyIMS-built venv), and Phase 8 is sized for rework (R-11).

## Proposed repository layout (Phase 1)

```
.github/workflows/          ci.yml (build, lint, static analysis), release.yml; e2e.yml added in Phase 8
cmd/                        easyims-api, easyims-agent, easyims-utgw, easyimsctl, easyims-migrate
internal/                   (see architecture/12 §2)
migrations/                 goose SQL
web/                        React app
packaging/
  debian/                   package definitions
  systemd/                  unit templates and drop-ins
  kamailio/{pcscf,icscf,scscf,tas,sbc}/   versioned routing scripts
  kamailio/patches/         only if needed, each linked to an upstream PR
  openxcap/patches/         simservs patch set
  pyhss/                    drop-ins, iFC base templates
  aptly/                    snapshot and mirror definitions
templates/                  config templates per adapter, core requirements sheet templates (open5gs-2.7, open5gs-2.8, generic)
test/                       populated in Phase 8
  e2e/                      SIPp scenarios, test-UE suites, lab harness (netns)
  lab/                      Open5GS docker-compose (test only), UERANSIM, srsRAN
docs/                       architecture, decisions, implementation, guides (install, admin, Open5GS integration, API)
examples/                   carrier examples
install.sh
```

Note: Docker appears only under `test/lab/`, to run Open5GS as the test core. The brief permits this, and EasyIMS's runtime never uses it.
