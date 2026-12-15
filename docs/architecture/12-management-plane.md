# Management plane: backend, API, configuration engine, diagnostics, UI

> **Amended (2026-12-14).** Later ADRs change this Phase 0 design; where they disagree, the ADR wins:
> - [ADR-0019](../decisions/0019-observability.md) (revised): Prometheus and Grafana replace the in-app collector and its database rollups (§5).
> - [ADR-0022](../decisions/0022-align-with-reference-vm103.md): MariaDB instead of PostgreSQL.
> - [ADR-0025](../decisions/0025-pstn-asterisk-gateway.md): the Asterisk PSTN gateway replaces the SBC. It is a configuration-engine component whose dialplan is Advanced-only, and it is managed from the PSTN Breakout page.
> - [ADR-0026](../decisions/0026-confirm-or-rollback-and-version-history.md):
>   - revisions are grouped into component versions, deletions are recorded, and a file or a whole component can be rolled back after a preview;
>   - the deployed IMS site and the structured settings (network, tracing, log shipping, sign-in policy, packet-core profile) have their own histories;
>   - service-address changes are confirm-or-rollback transactions.
> - [ADR-0029](../decisions/0029-mmtel-tas-ut-own-xcap.md): `easyims-mmtel` (Go) serves the TAS's decisions, Ut/XCAP and the conference controller; there is no `easyims-utgw` or OpenXCAP. [ADR-0031](../decisions/0031-charging-ocs.md) adds `easyims-chfgw`, the Ro→Nchf gateway.
>
> The SBC references below are marked where they no longer apply.

- **Status:** Phase 0 design, amended as above. Built in large part: `easyims-api`, `easyims-agent`, `easyimsctl`, `easyims-mmtel`, `easyims-chfgw`, the configuration engine and catalog, the histories, the UI (including the PSTN, SMS, MMTel, Wi-Fi Calling, Charging and Packet core pages), the HEP collector and SIP trace, logs with shipping, the Health page, and the Prometheus/Grafana stack. Not built: `easyims-utgw` (replaced by `easyims-mmtel`'s own Ut, ADR-0029), the diagnostics test UE, profiles and bulk provisioning, certificates by ACME, backups and software updates. Used to run the dev lab's real-phone tests on 2026-12-13 and 14; the [final acceptance test](../testing/final-acceptance-test.md) is still to run
- **Date:** 2026-12-10
- **Evidence:** research notes 11-technology-stack.md and 10-supporting-services.md (local, not published)
- **Decisions:** [ADR-0012](../decisions/0012-management-stack.md), [ADR-0013](../decisions/0013-data-stores.md), [ADR-0014](../decisions/0014-configuration-engine.md), [ADR-0019](../decisions/0019-observability.md)

## 1. Processes

| Process | Language | Privilege | Responsibilities |
|---|---|---|---|
| `easyims-api` | Go 1.27, one static binary (`CGO_ENABLED=0`) | `easyims` user, no capabilities | REST API and OpenAPI, WebSocket hub, serving the UI, auth/RBAC, desired-state model, config engine orchestration, provisioning saga worker, metrics collector, HEP collector, diagnostics engine, core-connection model and requirements-sheet renderer, optional read-only Open5GS subscriber import, HSS adapter, CDR writer |
| `easyims-agent` | Go (same module, separate binary) | root, `CapabilityBoundingSet` limited to what it needs | A small, allow-listed RPC over a Unix socket (peer credentials checked): stage/apply/commit/rollback network transactions; write rendered files into `/etc/easyims/generated` and the allow-listed system paths; control units over systemd D-Bus; stream journald for allow-listed units; run native validators |
| `easyims-utgw` (optional) | Go (same module) | `easyims-ut` user | Ut authenticating gateway → OpenXCAP. *Not built (ADR-0029)* |
| *`easyims-mmtel` (as built)* | Go (same module) | a systemd dynamic user | The TAS's per-call decisions on loopback, Ut/XCAP for phones, the simservs documents, and the conference controller over ARI ([ADR-0029](../decisions/0029-mmtel-tas-ut-own-xcap.md)) |
| *`easyims-chfgw` (as built)* | Go (same module) | a systemd dynamic user | Ro→Nchf gateway, only in charging's CHF mode ([ADR-0031](../decisions/0031-charging-ocs.md)) |
| `easyimsctl` | Go (same module) | Operator CLI over the API, plus offline recovery commands through the agent | For recovery and advanced troubleshooting only; never needed for normal operation |

The split keeps the large, network-exposed process unprivileged. Anything that changes the host passes through a narrow, auditable interface.

## 2. Backend structure (Phase 1 target)

```
cmd/easyims-api  cmd/easyims-agent  cmd/easyims-utgw  cmd/easyimsctl
internal/
  api/            huma operations, request/response types → OpenAPI 3.1
  auth/           sessions, password hashing (argon2id), RBAC, API tokens, rate limiting
  audit/          append-only audit writer
  model/          desired-state domain model and validation (cross-service)
  configengine/   drafts, review/apply pipeline, revisions, snapshots, rollback, 3-way merge, external-change watcher
  cfgformat/      format-preserving parsers/editors: kamailiocfg, yaml, ini, xml, zone
  catalog/        settings catalog loader; generators (cmd/catalog-gen) from Kamailio module docs, pyHSS, rtpengine
  adapters/       kamailio/{pcscf,icscf,scscf,tas,sbc}, rtpengine, pyhss, bind, nft, networkd, chrony, openxcap   # as built: no sbc; asterisk (ADR-0025)
  netmgr/         network model, netlink reader, transaction client
  subscribers/    model, saga, reconciliation
  hss/            HSS interface + pyhss implementation
  corenet/        core-connection model; requirements-sheet renderer (Open5GS snippets per release, generic); core probes
  sources/        SubscriberSource interface; open5gs read-only import connector (typed Mongo reads per release line)
  diameter/       go-diameter client, Cx/Sh/Rx dictionaries, probes
  sip/            sipgo client + Digest-AKA (Milenage) for test registration/calls
  rtp/            simple RTP sender/receiver for media-path tests
  metrics/        scrapers, in-memory ring buffer, PostgreSQL rollups
  tracing/        HEPv3 collector, pcap capture (gopacket), SIP/Diameter decoders
  diagnostics/    probe catalogue, health-check runner, explanation engine
  realtime/       WebSocket hub, topics
  store/          sqlc-generated queries, goose migrations
  secrets/        KEK loading (systemd-creds), envelope encryption
web/              React app (separate package)
packaging/        debian/, systemd units, kamailio routing scripts, templates, patches
```

Rule: no source file over about 600 lines, and no package that reaches into another package's internals. Every adapter implements the same interface (§4).

*As built, the packages differ from this target: `cmd/` has `easyims-api`, `easyims-agent`, `easyimsctl`, `easyims-mmtel`, `easyims-chfgw` and `catalog-gen`; `internal/` has, among others, `api`, `agent`, `auth`, `audit`, `catalog`, `cfgformat`, `configengine`, `ims` (the IMS site model and its rendering, deploy and health), `network`, `packetcore`, `open5gs`, `subscribers`, `mmtel`, `sms`, `chfgw`, `chargingrec`, `diameter`, `tracing`, `logs`, `observability`, `secrets` and `secretstore`. Migrations are in `migrations/`.*

## 3. API and realtime

- **REST:** `/api/v1/...` defined code-first with huma, which generates the OpenAPI 3.1 document served at `/api/v1/openapi.json` and rendered by the web UI's API reference at `/docs/api` (with a try-it console; `/api/v1/docs` redirects there, as huma's own page needs a CDN). Each operation carries `x-permission`, read from the handlers' `require` calls into `internal/api/permissions_gen.go`.
  - The UI uses **only** this API. The TypeScript client is generated with orval, because openapi-typescript and openapi-fetch went into maintenance mode on 2026-11-29. *(As built: openapi-typescript types with openapi-fetch.)*
- **Auth:**
  - Browser sessions: an `HttpOnly`, `Secure`, `SameSite=Strict` cookie plus a CSRF token for unsafe methods.
  - Integrations: API tokens (bearer, hashed at rest, scoped by role, expiring).
- **Rate limiting:** login and token endpoints, plus a global per-principal limit.
- **WebSocket** `/api/v1/ws`, authenticated by the session or a token, with topic subscriptions:
  - `services.status`, `registrations.events`, `calls.stats`, `rtp.stats`, `network.links`, `logs.<unit>` (filtered and redacted), `diagnostics.<run-id>`, `jobs.<id>`, `transactions.<id>`.
- **Long-running operations:** config apply, provisioning, network transactions and health checks return `202` with an operation resource and stream progress over WebSocket.

## 4. Configuration engine (Cockpit model)

The live config files are the source of truth. The GUI is a structured lens over them, and Advanced mode edits the same text. Both feed one pipeline ([ADR-0014](../decisions/0014-configuration-engine.md)).

```
Live files ──parse──► Draft (full text per component)
                        ▲            ▲
          GUI view: surgical,    Advanced mode: Monaco editor
          format-preserving      (raw text, catalog completion)
          edits from the
          settings catalog
                        │
                        ▼
Review: Monaco diff + impact (reload/restart, disruptive?)  ── admin confirms
   │ nativeValidate()   kamailio -c + canary start, named-checkconf/-checkzone, nft -c, pyHSS schema, rtpengine parse
   ▼
Apply (agent): snapshot → secret substitution → atomic write → reload/restart in dependency order
   ▼
Verify: unit active, sockets bound, RPC health, Diameter peers, probes
   ├─ ok   → commit revision, audit
   └─ fail → restore snapshot, re-verify, audit with failure detail
```

- **Adapter interface:** `Files`, `Parse`, `Edit`, `NativeValidate`, `Apply`, `Verify`, `Rollback`, `Status`, `Logs`, `Metrics`, `Catalog`.
- **Settings catalog:** every parameter of every managed component (Kamailio core and the modparams of all loaded modules, pyHSS `config.yaml`, rtpengine options, BIND, OpenXCAP, conference server). Each entry has its type, default, help, docs link, impact and a secret flag. It is generated at build time from upstream sources plus an overlay of corrections. The UI renders the Settings view from it, so every setting has a GUI control.
- **Managed keys:** values projected from cross-cutting data (IMS domain, bindings, peers) are tagged. An Advanced-mode override marks the key as *detached*, and a later global change raises a conflict in review instead of overwriting.
- **Dependency order** for restarts: DNS → pyHSS → S-CSCF → I-CSCF → TAS → rtpengine → P-CSCF → SBC. Diameter peers reconnect on their own. *(As built: BIND, when in BIND mode → `easyims-chfgw`, in charging's CHF mode → rtpengine → pyHSS → S-CSCF → I-CSCF → P-CSCF → the Asterisk gateway → the SMSC → `easyims-mmtel` and the TAS → the conference focus → the monitoring units. There is no SBC.)*
- **Revisions:** every committed change is stored with its author, reason, diff and hashes. Any revision can be diffed or restored through the same pipeline. "Reset to shipped default" also goes through review.
  - *As built ([ADR-0026](../decisions/0026-confirm-or-rollback-and-version-history.md)):* revisions are grouped into component versions (one change set, or same source and author within 30 s). A removed file is recorded as a deleted revision.
  - A rollback to a file revision or a component version is previewed with its diff, native validation, external-edit and draft choices, then runs through this pipeline.
- **External edits:** files changed over SSH become "external" revisions with a diff and an event. They are never reverted automatically.
- **Upgrades:** a three-way merge of the live file, the old shipped base and the new shipped base. Clean merges go to review; conflicts open the merge editor.
- **Secrets:** shown as placeholders in both lenses and substituted by the agent only at write time.

## 5. Metrics and dashboards

- **Collector** (in-process) every 10 s:
  - scrapes Kamailio `xhttp_prom` (per instance), rtpengine `/metrics`, and pyHSS `:9191`;
  - polls RPCs for counts that metrics don't carry: `ulpcscf.status`, `dlg` counts, `uac.reg_info`, `dispatcher.list`;
  - reads host stats from `/proc` and netlink.
- **Storage:**
  - a 1-hour in-memory ring buffer for live charts;
  - 1-minute and 1-hour rollups in plain PostgreSQL tables with daily partitions;
  - 30-day and 13-month retention by default.
  - TimescaleDB is avoided, because the features we'd want are under the Timescale License.
- **Export (optional):** a `/metrics` endpoint re-exporting everything for an external Prometheus. VictoriaMetrics single-node is documented as the scale-out path.
- **Dashboard sources:** every number on the dashboard comes from these sources. **No fabricated or placeholder numbers.** If a source is down, the card shows "no data" with the reason.

**CDRs:** EasyIMS records call attempts and results from dialog events (S-CSCF/TAS and the SBC, through `dialog` event routes calling the internal hook API). *(No SBC is built. The PSTN gateway writes CSV CDRs to `/var/log/asterisk/cdr-csv`; ADR-0025.)* They are written to a `calls` table and drive the dashboard's call attempts, successes, failures, ASR/ACD and failure causes. This is not a billing-grade Rf implementation. *(As built: no dialog-event CDRs and no `calls` table. With charging on, EasyIMS keeps **charging records** for each charged call leg and SMS, written by the S-CSCF, the SMSC and `easyims-chfgw` and listed on the Charging page; ADR-0031.)*

## 6. Logs and tracing

- **Logs:** journald for every unit, read through the agent with `journalctl -o json -f` (a subprocess; `sdjournal` needs cgo). Filterable by unit, level, time and free text, and **redacted before leaving the agent**: K, OPc, RES/XRES, CK/IK, HA1, passwords, Authorization headers.
- **SIP trace:** Kamailio `siptrace` HEPv3 → the in-app collector on `127.0.10.80:9060`.
  - **Scoped**: all traffic, one subscriber (IMPU/IMSI), one carrier, or one Call-ID.
  - **Time-boxed**: 15 minutes by default.
  - Stored in a capped PostgreSQL table and shown as a ladder diagram. Can be forwarded to Homer.
- **Diameter trace:** on-demand, bounded pcap (pure Go) on the internal Diameter ports or the Rx port, decoded in-app with the Cx/Sh/Rx dictionaries, and downloadable as pcap. AVPs carrying vectors are redacted in the UI view; the pcap download needs elevated permission.

## 7. Diagnostics engine and "Run IMS Health Check"

**Probes** are small units, each with an ID, dependencies, a timeout, and a result: pass, warn, fail or skip. Each result carries:
- **what was tested**;
- **what succeeded**;
- **what failed**;
- **why** (classified cause);
- **responsible component**;
- **recommended action** (text, plus a deep link or snippet).

| Group | Probes |
|---|---|
| Host | Interfaces up and carrier present; addresses present; routes (default, UE IMS pool); DNS resolution (upstream and the IMS zone through resolved); chrony sync and offset; disk, CPU and memory headroom; rtpengine kernel module status |
| Bindings | Every binding's address exists, its socket is bound by the expected process, there are no foreign listeners, and the firewall matches the exposure (exposure audit) |
| Services | Each unit active; uptime; restart count; version matches the pinned set |
| SIP | OPTIONS to each CSCF, TAS and SBC socket (sipgo; *no SBC is built*); P-CSCF access reachability from a test namespace |
| Diameter | CER/DWR to pyHSS from each CSCF identity; `cdp.list_peers` states; Rx CER probe to the PCRF (classifying unknown peer vs realm mismatch vs down); test UAR for a diagnostic subscriber |
| HSS / provisioning | pyHSS API health; the diagnostic subscriber exists with consistent rows; reconciliation drift count |
| IMS registration (end to end) | A built-in **test UE**: sipgo plus Digest-AKA with Milenage. It REGISTERs the diagnostic subscriber over the non-IPsec diagnostic path, checks the 401 → 200 flow, and verifies the S-CSCF registration and third-party REGISTER at the TAS |
| Call and media | The test UE calls a second diagnostic subscriber through P → S → TAS → S → P with RTP **both ways** through `rtpengine@access`, checks packet counters through ng `query`, then BYE |
| TAS / XCAP | TAS OPTIONS; iFC delivery visible in the test registration; OpenXCAP GET of the diagnostic user's simservs |
| Packet core | Route to each UE IMS pool, Rx CER probe to the PCRF, N5 reachability, runtime no-NAT and QoS evidence ([08 §4](08-core-network-integration.md)) |
| PSTN | Per carrier: registration state, OPTIONS, DNS/TLS, codec compatibility; optional test call to a configured echo number |
| Security | TLS certificate expiry; default credentials absent; secrets not present in recent logs (a canary-token scan) |

- **Report:** an overall verdict, the failed and warned items first, and an exportable report (JSON, PDF). Results are stored for comparison over time.
- *As built: the **Health** page checks each network function's services, sockets, Diameter peers, DNS names, registrations, crashes and the packet-core, PSTN, SMS, MMTel and charging status. There is no built-in test UE; the dev lab's SIPp scripts make test registrations and calls.*
- **Honest limits:** the test UE skips IPsec (there is no open-source IPsec-capable UE), and it uses the diagnostic subscriber's non-IPsec allowance. The report states this explicitly. IPsec is covered by device testing.

## 8. UI

**Design direction** (per the brief): a modern SaaS dashboard with a dark technical/telecom aesthetic. The UI stack is React 19, TypeScript, Vite, Tailwind 4, shadcn/ui (Base UI primitives), TanStack Router and Query, uPlot for live series, Recharts for summaries, and React Flow for topology. The visual system (`DESIGN.md`, tokens) is produced in Phase 1 with the design skill.

**Product model: "Cockpit for VoLTE/VoNR".** Like Cockpit, EasyIMS runs the real system (live files, systemd, journald, the kernel), so the GUI and the terminal can be used interchangeably. Three ways of working sit on top of each other:
1. **Wizards and workflows** create things: subscribers, carriers, interfaces, bindings and so on.
2. **Settings views** expose **every** setting of every IMS component, generated from the settings catalog and searchable.
3. **Advanced mode** is one click away on every component's Configuration tab. It switches to direct file editing in a Monaco editor with completion, hover docs and inline validation.

Every path ends in the same review diff → validate → apply → verify → commit-or-rollback pipeline (§4).

**Wizards and workflows:**
- **Wizards:** setup, add subscriber, bulk import, Open5GS import, core connection, add carrier, network interface or VLAN, service binding change, certificate, backup/restore and upgrade.
- **What every wizard does:**
  - validates each step;
  - ends with a review of exactly what will change, as a structured diff with secrets masked;
  - runs as a durable job with live per-step progress;
  - shows a clear success, partial or rolled-back result.
- **Shared plumbing:** the wizard framework and job runner are built once in Phase 1 and reused everywhere.
- **Settings and Advanced mode** complement wizards and don't replace them. Wizards cover creation and multi-step changes; Settings and Advanced cover every individual parameter and raw file.

**Navigation** (refined from the brief):

| Group | Pages |
|---|---|
| Main | Overview · System Health · Events · Diagnostics (Health Check, SIP Trace, Diameter Trace, Call Diagnostics) |
| IMS | P-CSCF · I-CSCF · S-CSCF · HSS · Diameter · Policy (Rx/N5) · RTPengine · TAS/MMTel · XCAP/Ut · Conference |
| Interconnect | PSTN Overview · SIP Carriers · Routing · Number Management *(as built: one PSTN Breakout page with a setup wizard, carriers, routes, numbering, DIDs, short codes and emergency settings; ADR-0025)* |
| Subscribers | Subscribers · Profiles · Supplementary Services (defaults) · Bulk Provisioning · Provisioning Status |
| Core Network | Core connection wizard (Open5GS preset), core requirements sheet, QoS status, Open5GS subscriber import |
| Infrastructure | Network Interfaces · VLANs · IP Addresses · Routing · Service Bindings · Topology · Firewall · DNS · Time |
| Administration | System Settings · Service Management · Logs · Configuration History · Audit Log · Users & Roles · API Tokens · Certificates · Backups · Software Updates |

*As built: one side menu in collapsible sections (the open or closed state is kept in the browser): **Overview**; **Monitoring**: Health, Dashboards, Logs, SIP trace, Call records, Test phone; **IMS core**: IMS setup, Subscribers, Packet core, Charging; **Voice & messaging**: MMTel services, PSTN Breakout, Wi-Fi Calling, SMS, MMS; **System**: Network, Services, Jobs, System; **Administration**: Users & access, Secrets, Audit log. Each component's configuration pages are listed under the menu. The built-in documentation is at `/docs`.*

*As built, every settings page has one layout (the Charging page's): the page's parts as a centred tab strip under the title, **History** alone at the top right, and **Save** and **Review & deploy** in a bar at the bottom of the page. There is no vertical section bar.*

**Per-NF page template:**
- header with status, health, version, uptime, and Start/Stop/Restart/Reload with an impact warning;
- tabs: Overview (key metrics) · **Configuration** · Bindings · Statistics · Logs · Diagnostics · History.
- **Configuration tab:**
  - a **GUI ⇄ Advanced** toggle. **GUI** shows every setting from the catalog, grouped and searchable. **Advanced** shows the component's files in a Monaco editor with tabs per file; Kamailio route scripts are included.
  - one shared draft, so switching views never loses edits;
  - a "Review & apply" button that opens the Monaco diff with the impact, then runs the pipeline;
  - a History sub-tab listing revisions (EasyIMS, external, upgrade) with diff and restore.
- **Editor:** Monaco (lazy-loaded), with custom grammars for Kamailio cfg, BIND zones and nftables; YAML with schema completion from the catalog; diff and three-way merge views.

**Overview dashboard:** overall health; registrations (live and trend); active subscribers; active calls; call attempts, successes and failures (from CDRs); RTP sessions and bandwidth; Diameter peers; HSS, TAS and carrier status; core connection status; interface health; CPU, memory and disk; per-service uptime. Every tile links to its page.

*As built:* the Overview's **Access** card has three columns, **4G · VoLTE**, **5G · VoNR** and **VoWiFi**, each with UEs registered, public identities, and the last 24 hours' calls, answered and failed (VoWiFi adds refused Wi-Fi registrations), and an **All access** row for what can't be split by access. Calls, messaging, media and errors follow. The **Health** page has one card per function, all the same size in a grid and grouped (Signalling, Subscriber data, Media, Services, Platform), each with the daemon's own figures, its systemd units, checks, Diameter peers, listening sockets and latest errors (secrets redacted, IMSIs and numbers masked). See the in-app pages *Getting started → Overview* and *Operations → Observability*.
