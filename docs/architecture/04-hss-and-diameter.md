# HSS and Diameter architecture

- **Status:** Phase 0 design, amended by [ADR-0022](../decisions/0022-align-with-reference-vm103.md): MariaDB and Redis instead of PostgreSQL and Valkey, and the HSS on `127.0.1.3`. Built:
  - pyHSS 2.0.2, IMS-only, installed from its release tag into `/opt/pyhss` with EasyIMS's patches `0001`–`0008` (`packaging/pyhss`), behind the HSS adapter. Patch 0007 answers Digest-AKAv2-MD5; patch 0008 finds a subscriber by an additional MSISDN;
  - direct Diameter peering, CSCFs ↔ pyHSS and P-CSCF ↔ the core's PCRF; with charging on, the S-CSCF and the SMSC peer with the operator's OCS or `easyims-chfgw` too ([ADR-0031](../decisions/0031-charging-ocs.md));
  - the CER probe;
  - Ubuntu's `cdp` with the peer-socket-race fix ([ADR-0024](../decisions/0024-pcscf-modules-from-upstream-master.md)).

  Verified on real phones in the dev lab on 2026-12-13 and 14 ([lab baseline](../../test/lab/vms/BASELINE-2026-12-13.md)): Cx registration with IMS AKA and AKAv2-MD5, and Rx to the Open5GS 2.8 PCRF
- **Date:** 2026-12-10
- **Evidence:** research notes 02-hss-pyhss.md and 03-diameter.md (local, not published)
- **Decisions:** [ADR-0003](../decisions/0003-hss-pyhss.md), [ADR-0004](../decisions/0004-diameter-direct-peering.md)

## 1. pyHSS suitability assessment

**Verdict:** pyHSS 2.0.2 is suitable as EasyIMS's IMS HSS for lab, private-network and small production deployments, on the conditions in §1.3. Nothing better and maintained exists. EasyIMS keeps pyHSS rather than replacing it, and carries its fixes as patches (`packaging/pyhss/patches`).

### 1.1 What is in its favour (verified)

- **Maintained and moving.** It now lives at `github.com/pyhss/pyhss` (the old URL redirects). Release 2.0.2 came out on 2026-11-12. There were about 237 commits in 2025 and 137 so far in 2026, and sysmocom (Osmocom) now co-maintains it. Licence: AGPL-3.0.
- **2.0.x suits bare metal.** It ships systemd units, a `.deb` for Ubuntu 26.04 and Debian 13, and `/etc/pyhss/config.yaml`. It supports SQLite, PostgreSQL and MySQL; CI tests schema upgrades on all three. It upgrades its schema automatically, binds to `127.0.0.1` by default, and fixes the Diameter TCP framing bug that 1.0.2 had. docker_open5gs still pins 1.0.2.
- **Interfaces.** Cx answers UAR, SAR, LIR and MAR, and pyHSS can send RTR. Sh handles UDR and PUR. Authentication uses Digest-AKAv1-MD5 vectors (Milenage) with AUTS resync (*as built, also Digest-AKAv2-MD5 with patch 0007*). iFC come from per-subscriber Jinja2 templates. There is a REST provisioning API and Prometheus metrics on `:9191`.
- **Runs IMS-only.** It can run beside the core's HSS (Open5GS or any other), which keeps S6a, with no change to the core. This is exactly the docker_open5gs topology.

### 1.2 Gaps and how EasyIMS contains them

| Gap (verified) | Impact | EasyIMS mitigation | Upstream action |
|---|---|---|---|
| K/OPc stored in **plaintext** | Anyone who reads the DB gets SIM keys | Separate PostgreSQL database and role, reachable only over a Unix socket with peer auth and no TCP. Encrypted backups. Recommend full-disk encryption. The EasyIMS copy is envelope-encrypted ([13](13-security.md)) | Propose at-rest encryption |
| REST API unauthenticated by default. With `lock_provisioning`, GETs stay open, and GETs generate auth vectors and deregister users. `PATCH /geored/` is always open | Local privilege escalation and vector theft | Bind the API to `127.0.10.21` only. `IPAddressAllow=` limits callers to the API process. Turn on `lock_provisioning`. Turn off geored | Propose authenticated GETs |
| MD5 "Digest" returns the stored Ki as the password | Key disclosure through the S-CSCF | Force AKAv1-MD5 on the S-CSCF. Reject MD5 subscriber profiles | Propose separate SIP-digest credentials |
| Resync does not verify MAC-S | A weaker resync check | Accept and document; low risk on a private network | Report |
| IMPI must be `<imsi>@<domain>` | Arbitrary IMPIs are not possible | The EasyIMS model derives the IMPI from the IMSI (TS 23.003), so the UI never offers a free-text IMPI for USIM subscribers | — |
| Only the primary MSISDN is resolvable (#240) | No multiple numbers per user | One MSISDN per subscriber in v1. Additional IMPUs are tracked for later. *As built: a subscriber can have additional MSISDNs; the default iFC's profile lists each number as `sip:`, `tel:` and their `+` forms, and patch 0008 finds the subscriber by any of them (LIR, SAR, Sh and the REST lookup)* | Track #240 |
| A 15-character number is treated as an IMSI | 15-digit MSISDNs fail | The validator rejects MSISDNs that are 15 digits long and explains why | Report |
| SQN advances +100 per vector (#266) while Open5GS advances +32 | AUTS resyncs when the USIM is shared between EPS AKA and IMS-AKA | Accept resyncs, which are functional, and monitor the resync rate per subscriber in diagnostics. Test in Phase 4 | Propose a configurable SQN step/IND |
| Cx ignores `subscriber.enabled`. Deleting a subscriber sends no RTR | A disabled subscriber can still register | The disable/suspend workflow calls `GET /oam/deregister/{imsi}` (RTR) and then removes the IMS authorisation ([11](11-subscriber-provisioning.md)) | Propose an `enabled` check on Cx |
| An IMS user still needs `auc`, `subscriber` and an `apn` row | Extra rows to keep in sync | The adapter creates an idempotent APN placeholder, then the AUC, subscriber and IMS subscriber rows | — |
| Redis/Valkey is mandatory. `pysctp` is needed even for TCP | Extra dependencies | Valkey 9 from Ubuntu main on a Unix socket. `python3-sctp` as a dependency | — |
| The deb's units run as root | Too much privilege | EasyIMS drop-ins set `User=pyhss`, `ProtectSystem=strict`, `IPAddressAllow=localhost`. *As built: EasyIMS's own `pyhss-*` units run as `pyhss` from `/opt/pyhss`* | Propose non-root units |
| A 2–3 person maintainer base. Malformed-AVP crashes are only partly fixed (#308, PR #338) | Bus factor, robustness | Pin versions. A Phase 8 fuzz test feeds malformed AVPs. Restart on failure with a watchdog | Contribute fixes |

### 1.3 Conditions for "suitable"

1. Pin pyHSS **2.0.2**; never use anything older than 2.0.1. Upgrade only through an EasyIMS release that has passed the e2e suite.
2. Use the **PostgreSQL backend**, not SQLite, because separate processes write to the same database. The Debian package doesn't declare the `python3-psycopg2` dependency, so the EasyIMS metapackage adds it. **Fallback:** MariaDB, if Phase 3 finds PostgreSQL defects (risk R-05). *(As built: MariaDB, ADR-0022.)*
3. Confirm it runs on Python 3.14 (Ubuntu 26.04) and on 3.12 (Ubuntu 24.04 secondary). This is verified in Phase 8; an EasyIMS-built venv package is the fallback (risk R-04).
4. Only the EasyIMS HSS adapter talks to pyHSS. The admin never sees the pyHSS API.

### 1.4 Alternatives considered

| Candidate | Why not |
|---|---|
| Open5GS HSS (Cx since v2.2.6) | It has UAR, MAR, SAR and LIR only: no RTR and no Sh. It keeps S-CSCF assignment in memory. Using it would put the IMS HSS inside the user's core, which EasyIMS doesn't control. |
| FHoSS (OpenIMSCore) | Dormant Java code from the 2000s. |
| sipgate sparta-hss (2026) | MAR, SAR and RTR only. No UAR/LIR, no Sh, no provisioning API. |
| VectorCore HSS (Go, 2026) | Promising on paper, but about 8 months old with one author, and its claims are unverified. **Watch** it as a future option. The adapter interface (§1.5) keeps the HSS replaceable. |

### 1.5 The HSS adapter

The Go `hss` package defines an interface: `EnsureSubscriber`, `UpdateAuth`, `SetIFCProfile`, `Deregister`, `Disable`, `Delete`, `Get`, `Health`. The pyHSS implementation of it:

*As built: `internal/subscribers` writes through pyHSS's local REST API (`127.0.0.1:8080`) and reads pyHSS's MariaDB tables directly; there is no separate interface package. A create writes the `auc`, `subscriber` and `ims_subscriber` rows and deletes the ones already made if a later step fails.*


- **Mapping.** It maps the EasyIMS subscriber model to pyHSS `apn`, `auc`, `subscriber` and `ims_subscriber` rows. Every write is idempotent, keyed on IMSI.
- **Read-back.** It reads every write back and compares it, so a subscriber is never reported provisioned unless pyHSS has stored the expected rows.
- **Keys.** It computes OPc from OP when the admin supplies OP, and stores only OPc in pyHSS.
- **iFC.** It renders iFC templates into a pyHSS-readable directory, `/etc/easyims/generated/pyhss/ifc/<profile>.xml`. pyHSS resolves template paths relative to its working directory, so the unit sets `WorkingDirectory=`; this needs verifying (risk R-05). *As built: one site-wide template, `/opt/pyhss/default_ifc.xml` (`/opt/pyhss` is the units' `WorkingDirectory=`), rendered at each IMS deploy; there are no per-profile templates.*
- **Errors.** It turns pyHSS HTTP errors into typed errors the provisioning saga can act on.

## 2. Diameter architecture

### 2.1 Decision: direct peering, no DRA in v1

```mermaid
flowchart LR
  ICSCF["I-CSCF cdp<br/>icscf.‹ims-domain›<br/>127.0.10.11:3869"] -- "Cx (UAR/LIR)" --> HSS["pyHSS<br/>hss.‹ims-domain›<br/>127.0.10.21:3868"]
  SCSCF["S-CSCF cdp<br/>scscf.‹ims-domain›<br/>127.0.10.12:3870"] -- "Cx (MAR/SAR)" --> HSS
  HSS -- "Cx RTR" --> SCSCF
  TAS["TAS (optional)<br/>Sh UDR/PUR"] -.-> HSS
  PCSCF["P-CSCF cdp<br/>pcscf.‹ims-domain›<br/>‹rx-addr›:3871"] -- "Rx (AAR/STR/ASR/RAR)" --> PCRF["Core PCRF, e.g. Open5GS<br/>pcrf.localdomain<br/>(user-owned)"]
```

- At most four links on one host. A DRA would add a process, a config surface and a failure point, and buy nothing at this scale.
- **When a DRA becomes worthwhile:** several HSS or PCRF instances, HA pairs, multi-site deployments, or roaming. Then freeDiameterd 2.x as a relay is the leading candidate. It was revived upstream, and 2.0.0 shipped on 2026-12-01. This is a post-v1 item.
- **VoNR policy** runs over N5 (HTTP/2 SBI), not Diameter. It appears on the policy page, not the Diameter page.

### 2.2 Identities and realms

| NF | Origin-Host | Origin-Realm | Peers |
|---|---|---|---|
| P-CSCF | `pcscf.<ims-domain>` | `<ims-domain>` | PCRF only. `Destination-Realm` must equal the PCRF realm, entered in the core-connection wizard (the Open5GS default is `localdomain`) |
| I-CSCF | `icscf.<ims-domain>` | `<ims-domain>` | `hss.<ims-domain>` |
| S-CSCF | `scscf.<ims-domain>` | `<ims-domain>` | `hss.<ims-domain>` |
| pyHSS | `hss.<ims-domain>` | `<ims-domain>` | Accepts any peer (a pyHSS limitation). Contained by binding to loopback and by `IPAddressAllow` |

### 2.3 The PCRF peer: a core-side prerequisite, not an EasyIMS action

Most PCRFs accept only configured peers. freeDiameter, as used inside Open5GS, rejects unknown peers with `DIAMETER_UNKNOWN_PEER`. The stock `pcrf.conf` lists only `smf.localdomain`, so Rx cannot come up until the core operator adds one line. EasyIMS:
1. Renders the exact snippet from the bindings model into the core requirements sheet:
   ```
   ConnectPeer = "pcscf.<ims-domain>" { ConnectTo = "<rx-addr>"; Port = 3871; No_TLS; };
   ```
2. Probes with a CER and classifies the answer (CEA success, or `DIAMETER_UNKNOWN_PEER`).
3. Shows **"VoLTE QoS: degraded (Rx peer not configured)"** until `cdp.list_peers` reports the peer `I_Open`/`R_Open`.

EasyIMS never reads or writes that file. Applying the line is the core operator's job ([08 §2.1](08-core-network-integration.md)).

### 2.4 Diameter management page (UI)

| Section | Data source |
|---|---|
| Peers (per NF): state, uptime, last DWR/DWA, applications advertised in CER/CEA, transport | `cdp.list_peers` per CSCF instance; pyHSS `GET /oam/diameter_peers`; pyHSS Prometheus `prom_diam_connected_state{host}` |
| Realms and routes | The rendered cdp XML (Realm/Route/DefaultRoute) shown next to the model |
| Applications | Cx (16777216), Sh (16777217), Rx (16777236), with vendor 10415 |
| Statistics | cdp global and per-command counters (`uar_timeouts`, `mar_avg_response_time`, …); pyHSS request and response counters. Per-peer counters do **not** exist in cdp. The UI says so rather than inventing them |
| Logs | journald, filtered by instance and cdp/diameter modules |
| Diagnostics | (1) Synthetic CER/DWR probe with go-diameter against every peer. (2) A test UAR for a chosen IMPI/IMPU, which needs the Cx dictionary that EasyIMS ships. (3) Bounded pcap on the Diameter ports, decoded in-app. (4) Explained failure causes such as unknown peer, realm mismatch, DNS, closed port or watchdog timeout |
| Configuration | Structured editor: identities, Tc watchdog, transport, peer list. Rendered through the config engine |
| Actions | `cdp.enable_peer` / `cdp.disable_peer`, reconnect |

### 2.5 Watchdog and failure behaviour (cdp, verified)

- After `Tc` seconds of idle time (default 30) cdp sends a DWR. With no DWA by the next `Tc`, it closes the peer and redials every `Tc`.
- EasyIMS defaults to `Tc=10` on loopback links and `Tc=30` toward the PCRF. Both can be changed in the UI. *(As built: `Tc=5` for the I- and S-CSCF towards the HSS, so a restarted pyHSS is back within seconds, and `Tc=30` towards the PCRF.)*
- The UI raises an event when a peer leaves the Open state for longer than 2×Tc.
