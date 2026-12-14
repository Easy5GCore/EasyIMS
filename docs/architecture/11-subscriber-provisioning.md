# Subscriber provisioning workflow

- **Status:** Phase 0 design (revised 2026-12-10 after owner clarification). Built in part: the Add subscriber wizard and the subscriber pages, which provision pyHSS through its REST API and undo created records when a later step fails (`internal/subscribers`), the Open5GS import, additional MSISDNs, de-registration from the GUI, and, with MMTel on, each new subscriber's simservs document ([ADR-0029](../decisions/0029-mmtel-tas-ut-own-xcap.md)). Not built: profiles, the saga with its reconciliation, bulk provisioning and export. In use with the dev lab's real phones since 2026-12-13
- **Date:** 2026-12-10
- **Evidence:** research notes 02-hss-pyhss.md and 04-tas-mmtel-xcap.md (local, not published)

## 1. Scope

Every subscriber operation is **wizard- or workflow-driven** in the EasyIMS UI, backed by the same API. One workflow provisions the subscriber across **all IMS components EasyIMS manages**:

| Component | What is provisioned |
|---|---|
| HSS (pyHSS) | Authentication data (K, OPc, AMF), the IMS subscription, IMPI and IMPUs, the service profile and iFC |
| S-CSCF | Nothing per subscriber. It downloads the profile from the HSS at registration |
| TAS | Supplementary-service settings (a projection of the EasyIMS model) |
| XCAP (if Ut is enabled) | The subscriber's simservs document |
| *As built* | *pyHSS's `auc`, `subscriber` and `ims_subscriber` rows, and with MMTel on the simservs document in `easyims-mmtel`'s database, which the TAS and Ut both use (no projection)* |

The administrator never touches pyHSS, its API, its database or any config file.

**The packet core is the user's responsibility.** The matching EPC/5GC subscriber record must exist in the user's own HSS/UDM (Open5GS first-class), with the same IMSI, the same SIM keys, an IMS APN/DNN and a matching MSISDN. EasyIMS **never creates or changes** it. Every subscriber page shows a **"Core-side record must match"** panel listing exactly what the core record needs (§2, step 7). The reverse direction is possible as an option: the **read-only Open5GS import connector** can pull subscribers from Open5GS and create them in IMS (§6, [08 §8](08-core-network-integration.md)).

## 2. The "Add subscriber" wizard

1. **SIM:** IMSI, K, OP or OPc, and AMF (default `8000`). These must be the same values the SIM and the user's core hold. If the admin enters OP, EasyIMS computes OPc. When the Open5GS import connector is configured, the **"Fill from Open5GS"** button reads these values for the IMSI (read-only). ISIM-specific identities are an advanced option.
2. **Number:** MSISDN, validated as E.164 against the numbering plan. A 15-digit MSISDN is rejected because pyHSS would mistake it for an IMSI.
3. **Profile:** choose one: Standard VoLTE, Standard VoNR, VoLTE + VoNR, IMS only, Restricted, or a custom one. The profile sets the allowed services, the authentication scheme, the iFC set and the supplementary-service defaults.
4. **Identities (derived automatically):**
   - IMPI: `<IMSI>@<ims-domain>` (TS 23.003 §13.3; a pyHSS constraint, and also what USIM-only UEs derive themselves);
   - IMPUs: `sip:<MSISDN>@<ims-domain>`, `tel:+<MSISDN>`, and the temporary `sip:<IMSI>@<ims-domain>` in the implicit registration set.

   They are shown read-only, and advanced users can add IMPUs.

   *As built: one site-wide default iFC lists `sip:<MSISDN>@<ims-domain>`, `tel:<MSISDN>`, `sip:<IMSI>@<ims-domain>`, and the global forms `sip:+<MSISDN>@<ims-domain>` and `tel:+<MSISDN>`. A subscriber can have additional MSISDNs, listed in all four forms; pyHSS patch 0008 finds the subscriber by any of them.*
5. **Supplementary services (optional):** override the profile defaults (call forwarding, CLIR/CLIP, barring, anonymous-call rejection, DND).
6. **Review:** a per-component plan of exactly what will be written where. Secrets are shown only as "set".
7. **Provision:** live per-component progress over WebSocket. Afterwards, the **"Core-side record must match"** panel lists:
   - the IMSI;
   - "same K/OPc/AMF as entered here";
   - the MSISDN;
   - the IMS APN/DNN name with QCI/5QI 5 and ARP;
   - the QCI 1 policy needed for VoLTE QoS when Rx is enabled.

   The panel can be copied or exported, and the bulk version is a CSV.

**Built-in profiles** are editable, and can be cloned to make custom profiles. *(Not built: every subscriber gets the site's default iFC, and MMTel defaults come from the MMTel page.)*

## 3. Model

| Entity | Key fields |
|---|---|
| `subscriber` | `id`, `imsi`, `msisdn` (E.164 digits, no `+`), `display_name`, `profile_id`, `state` (§5), audit timestamps |
| `subscriber_auth` | `k`, `opc` (or `op` + computed `opc`), `amf`, `algorithm` (Milenage), `sim_type` (USIM / ISIM). Envelope-encrypted ([13](13-security.md)). Write-only in the API |
| `subscriber_identity` | IMPI, IMPUs, implicit registration set |
| `subscriber_services` | Supplementary-service settings with inherit-from-profile flags ([05 §4](05-tas-mmtel.md)) |
| `subscriber_profile` | Allowed services, auth scheme (AKAv1-MD5), iFC template set, supplementary-service defaults, barring defaults, plus the "core requirements" hint values (IMS APN/DNN name, QCI/5QI, ARP) shown in the match panel |
| `provisioning_job` / `provisioning_step` | The saga log: per-component status, attempts, last error, compensation status |

## 4. The provisioning saga

*As built: no saga. EasyIMS keeps no subscriber table of its own and never stores SIM keys: a create writes pyHSS's `auc`, `subscriber` and `ims_subscriber` rows through pyHSS's REST API, deletes those already made if a later one fails, and then provisions the MMTel document when MMTel is on.*

Each create, update or delete is a durable **job** in PostgreSQL (transactional outbox), run by a worker in `easyims-api`. Every step is idempotent, keyed on the IMSI and the job revision. Every step is **verified by reading it back** and has a compensation.

| # | Step | Component | Verify | Compensation |
|---|---|---|---|---|
| 1 | Persist intent (`state=provisioning`, keys encrypted) | EasyIMS DB | Committed row | Mark the job aborted |
| 2 | Ensure the APN placeholder (once per install; pyHSS needs it for MAR/Sh lookups) | pyHSS `apn` | GET | — (shared) |
| 3 | Upsert AUC (K, OPc, AMF, initial SQN) | pyHSS `auc` | GET, then compare without logging keys | Delete the AUC |
| 4 | Upsert the base `subscriber` row (pyHSS requires it for IMS lookups) | pyHSS `subscriber` | GET | Delete |
| 5 | Render and place the profile's iFC template (once per profile revision) | `/etc/easyims/generated/pyhss/ifc/` | File hash | Previous revision |
| 6 | Upsert `ims_subscriber` (MSISDN, IMSI, `ifc_path`, S-CSCF) | pyHSS `ims_subscriber` | GET | Delete |
| 7 | Project supplementary-service settings | TAS projection table, then `htable.reload` | Row hash; RPC OK | Previous projection |
| 8 | Push the simservs document (if Ut is enabled) | OpenXCAP (internal call) | GET ETag | Previous document |
| 9 | Mark active | EasyIMS DB | — | — |

**Failure handling:**
- **Transient errors** are retried with backoff.
- **Permanent errors** compensate completed steps in reverse order.
- **If compensation also fails,** the subscriber is left in `state=partial`. The subscriber page shows a per-component matrix (✓ provisioned, ✗ failed, ↺ compensated, ? unknown) with the exact error, and offers **Retry**, **Roll back** or **Force reconcile**.
- **A subscriber is never shown as `active`** unless every required step has been verified.

**Reconciliation:** a periodic job compares EasyIMS with pyHSS, the TAS projection and XCAP. It reports drift (for example, a pyHSS row changed out of band) on *Subscribers → Provisioning status* and offers one-click repair. The repair runs as an audited job.

## 5. Lifecycle (each one a workflow in the UI)

| Action | HSS (pyHSS) | TAS / XCAP | Notes |
|---|---|---|---|
| **Create** | §4 | Projection, document | Ends with the core-match panel |
| **Edit** (MSISDN, profile, services, keys) | Update rows; re-render iFC on a profile change | Re-project | Changing keys needs confirmation and re-entry. SQN is never touched. If the MSISDN or keys change, the core-match panel flags that the core record must be updated too |
| **Disable** (administrative) | Network deregistration (`GET /oam/deregister/{imsi}` sends an RTR to the S-CSCF), then remove the IMS authorisation (delete `ims_subscriber`, keep the AUC). pyHSS Cx ignores `subscriber.enabled`, so this is how disabling actually takes effect | Projection marked barred | All data kept in EasyIMS |
| *As built:* **De-register** | pyHSS's `/oam/deregister` sends the S-CSCF an RTR (pyHSS patches 0005 and 0006) that ends the whole implicit set: *re-register* (the phone registers again at once) or *block* (the subscriber is disabled first and stays off until enabled). When the HSS and the S-CSCF disagree, EasyIMS clears both | — | Only the IMS registration ends; nothing goes to the packet core |
| **Enable** | Recreate `ims_subscriber` | Restore | — |
| **Suspend** (temporary) | Same as Disable, plus a reason | Optional announcement | Shown separately from Disable |
| **Reactivate** | Same as Enable | — | — |
| **Delete** | Deregister (RTR), then delete `ims_subscriber`, `subscriber` and `auc` | Delete the projection and document | Soft-deleted in EasyIMS for audit. The data key is destroyed (crypto-shredding) |
| **Search** | — | — | IMSI, MSISDN, IMPU, name, state, profile |
| **Diagnostics** | Registration state (S-CSCF `ulscscf.showimpu`), last MAR/SAR, resync count. A high resync count usually means the core and IMS keys or SQN are out of step | Effective services | "Trace this subscriber" (a time-boxed SIP trace) |

## 6. Bulk provisioning (workflow)

- **Import wizard:** upload CSV or JSON. Keys can be in the file, or encrypted to the EasyIMS import public key, so plaintext keys never travel by email.
  - A **dry run** first shows per-row validation and a plan.
  - Rows then execute as individual saga jobs at a configurable concurrency.
  - Each row gets a result report.
- **Export:** subscriber data without keys by default. Exporting keys needs a separate permission, re-authentication and an encryption recipient, and it is audited.
- **Import from Open5GS (optional connector):** a wizard that lists Open5GS subscribers (read-only), filters them (has `ims` APN/DNN, has MSISDN, not yet in IMS), maps APN/DNN to IMS profiles, previews, then runs one saga job per subscriber. An optional **auto-sync** creates new matching subscribers automatically. Changes become update jobs; deletions are flagged, never automatic ([08 §8](08-core-network-integration.md)).
- **Core-match export:** a CSV of IMSI, MSISDN and IMS APN/DNN hints that the user can feed into their own core provisioning. EasyIMS never sends it anywhere itself.

## 7. Audit

Every action records the actor, time, action, target (IMSI/MSISDN), before and after images with secrets replaced by `«redacted»` plus an HMAC fingerprint, the result and any error. Saga steps link to their job's audit record. The audit store is append-only ([13 §5](13-security.md)).
