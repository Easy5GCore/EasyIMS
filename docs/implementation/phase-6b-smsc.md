# Phase 6b plan: SMSC and SMS over IMS

- **Status:** Built (2026-12-12). Verified: T1–T12 on VM 110 (2026-12-12), MO and MT SMS in the dev lab's regression run (2026-12-13), and SMS over IMS on a real phone (2026-12-14, [working baseline](../../test/lab/vms/BASELINE-2026-12-13.md)). Later steps (owner decisions 4–6) are open. Design: [ADR-0027](../decisions/0027-smsc-vectorcore.md). Research: note 16 (local)
- **Rule:** build first, verify in Phase 8. Every item here is "built, unverified" until its test below passes.
- **Progress:** M1–M7 done: M1–M6 built (13 patches, 0001–0013, at the time); Go and web tests pass; T1–T12 passed on VM 110 on 2026-12-12 (results under the table). Patches 0014–0017 came later: tel URIs kept, the SIP failure reason recorded, and online charging of MO SMS with its records (ADR-0031).

## Milestones

| # | Milestone | Contents |
|---|---|---|
| M1 | Component | Vendored VectorCore `55bb8b1` plus patches 0001–0010; `make smsc`; installer user, binary and directories; agent allow-lists; prerequisite check |
| M2 | Configuration | Site `smsc` section and validation; `/etc/vectorcore-smsc/smsc.yaml` and the unit rendered; config-engine component `smsc` (history, Advanced mode); deploy start, restart and stop; service-address slots; DNS; Prometheus scrape |
| M3 | IMS routing | S-CSCF relay by source address; iFC third-party REGISTER; `SMSC_ADDR` define; catalog entries |
| M4 | API | `/api/v1/sms` status, settings, messages (text masked; reveal with audit), queue (retry, cancel), delivery reports, registrations, test SMS over SMPP; permissions `sms.read`, `sms.manage`, `sms.content` |
| M5 | GUI | SMS page (overview, log, queue, test, settings); health card; history button; nav entry |
| M6 | Observability and trace | Grafana "SMS" dashboard (`gen-dashboards.py`); RP/TP decoder in the trace API; explanation entries; in-app docs page |
| M7 | Tests | Go unit tests (codec, renderer, validation, masking, SMPP client); web tests; standalone run on VM 110; live MO/MT once the coordinator allows a redeploy |
| Later | Owner decisions 4–6 | osmo-msc SGs module; off-net carrier connectors with DID rewriting and 10DLC guidance; external SMPP access |

## Settings (all in the GUI; Advanced mode edits the YAML)

| Setting | Default | Notes |
|---|---|---|
| Mode | built-in (on) | `off`, `built-in` or `external` (an SMSC elsewhere at IP:port) |
| SIP address and port | 127.0.1.5:5060 | `smsc.<domain>`; must be loopback when built-in |
| SIP transport | udp | `udp` or `tcp` (VectorCore listens on one) |
| SC address | `+<CC>5550000000` | E.164; RP-OA of MT messages and status reports |
| Maximum queue lifetime | 168h | Waiting messages expire after this |
| Retention | 720h | Finished messages, text included, are deleted after this; 0 keeps them |
| Accept-Contact | `*;+g.3gpp.smsip;require;explicit` | Sent on MT and submit-report MESSAGEs (TS 24.341 §5.3.3.4.2/3); blank sends none |
| MT Request-Disposition | `no-fork` | TS 24.341 §5.3.3.4.2 |
| Submit-report Request-Disposition | `fork` | TS 24.341 §5.3.3.4.3 |
| API port | 8092 | Loopback only; EasyIMS proxies it |
| SMPP port | 2775 | Loopback; EasyIMS's test ESME binds here |
| SMPP enquire-link interval and response timeout | 30s / 10s | |
| SMPP max connections | 50 | |
| Diameter port | 3868 | Always listens on the SIP address; no peers |
| Log level | info | `debug`, `info`, `warn`, `error` |
| Country code and national length | from the PSTN numbering plan | One plan for calls and SMS |

## Test plan

**Tools:**
- `carstenbock/sipp_ipsec` in the lab UEs' namespaces (`EasyIMS-lab/sipp.py`). Its message builder accepts `\xNN` escapes and `[file name=…]`, so binary RP-DATA bodies can be written into scenarios. `EasyIMS-lab/gen_sms.py` writes the SMS scenarios (`scen/sms_*.xml`).
- The EasyIMS "send test SMS" tool.
- A real handset with SMS over IP enabled.

**Lab limits:**
- UERANSIM 3.3 is 5G-only and has no SMS over NAS, so the SMS tests run over IMS only.
- Open5GS 2.8 has no SMSF, so SMS over NAS can't be tested anywhere.
- SGs can't be tested: there is no LTE RAN.
- With N5 on, UERANSIM drops flows after a PDU Session Resource Modify. SMS is signalling only and runs on the default QoS flow, but keep N5 off while testing SMS.

| # | Test | Pass when |
|---|---|---|
| T1 | Standalone SMSC on VM 110 (own unit, config and database; nothing else touched) | Binds its SIP (UDP), API, SMPP and Diameter listeners; a crafted third-party REGISTER, MO MESSAGE and RP-ACK give the right SIP and RP answers (`EASYIMS_SMSC_LIVE=… go test ./internal/sms -run TestLiveSMSC`). **Passed 2026-12-12** under the hardened unit, on test addresses (127.0.1.55, ports 15060/18092/12775/13868) |
| T2 | MO SMS from UE1 (sipp_ipsec, IPsec) to UE2's MSISDN | UE1 gets 202, then an RP-ACK MESSAGE with `In-Reply-To`; the message is DELIVERED in the log |
| T3 | MT to UE2 | UE2 receives MESSAGE with `Accept-Contact` and PAI `sip:smsc@smsc.<domain>`; its RP-ACK (with `In-Reply-To`) marks the message delivered |
| T4 | Store and forward | UE2 deregistered, UE1 sends: WAIT_TIMER. UE2 registers: delivered within seconds (patch 0008), not at the next timer |
| T5 | Status report | UE1 sets TP-SRR: after T3, UE1 receives an SMS-STATUS-REPORT with TP-ST 0 |
| T6 | Encodings | UCS-2 (emoji) and a 3-part concatenated message arrive intact on a handset |
| T7 | Test SMS from the GUI | UE2 receives it; the audit log has the send; the text stays hidden in the log until revealed (with an audit entry) |
| T8 | Unknown number | The message waits, then expires (lifetime shortened for the test); the reason shows |
| T9 | Spoofing | A UE MESSAGE with `From: sip:smsc@…` still goes to the SMSC, never straight to UE2 |
| T10 | Trace | The MO and MT ladders show the SMSC column, with RP/TP decoded and explained |
| T11 | Metrics | `smsc_messages_in_total` and `smsc_messages_out_total` rise; the SMS dashboard shows them |
| T12 | Restart | Restart the SMSC with messages queued: they survive and are delivered |

**Results, 2026-12-12 (VM 110, sipp_ipsec UEs over IPsec, N5 off; then the regressions with N5 on):**

| # | Result | Notes |
|---|---|---|
| T2 | Pass | 202, then the submit report with `In-Reply-To`; DELIVERED with no retry. Found: the SMSC answered 200 (patch 0012), and the S-CSCF kept the subscribers' old iFC, so no third-party REGISTER reached the SMSC (`scscf-profile-reset`) |
| T3 | Pass | `Accept-Contact: *;+g.3gpp.smsip;require;explicit`, `Request-Disposition: no-fork`, PAI `sip:smsc@smsc.<domain>`; the UE's RP-ACK (matching RP-MR, `In-Reply-To`) got 202 |
| T4 | Pass | WAIT_TIMER (no registration) while UE2 was away; delivered 2 ms after UE2's registration, not at the 30 s timer |
| T5 | Pass | SMS-STATUS-REPORT to UE1 after delivery, logged as a `status_report` |
| T6 | Pass | UCS-2 with an emoji intact; three GSM-7 parts with their UDH (ref 42, 1–3 of 3), reassembling to the 400 characters sent |
| T7 | Pass | Test SMS over SMPP delivered to UE2; `sms.test.send` audited without the text; the text is hidden until **Show text**, which writes `sms.content.reveal`; an operator gets 403 and the page shows the permission notice |
| T8 | Pass | Lifetime set to 2 min in Advanced mode: WAIT_TIMER, then EXPIRED with the reason shown; rolled back to 168 h |
| T9 | Pass | A MESSAGE to UE2 with `From: sip:smsc@…` went to the SMSC (PAI UE1); UE2 got it from the SMSC with originator UE1 |
| T10 | Pass | MO and MT ladders with the SMSC column; RP and TP decoded; the stored body is a placeholder and the user data is masked |
| T11 | Pass | `smsc_messages_in_total`/`out_total` rise; the IMS: SMS board shows them. Found: `smsc_delivery_reports_total` was never counted (patch 0013) |
| T12 | Pass | Two queued messages survived an SMSC restart and were delivered when UE2 registered |
| Regressions | Pass | `twoway_test.sh` (N5 on); inbound PSTN to DID 15125550100 → UE2 answered; UE1 to 999 → 200; a no-change deploy restarts nothing; an SMSC-only change restarts only the SMSC |

Known limits found in this run, all fixed since: sipgo had no tel URI support, so a 202 to a MESSAGE with `To: <tel:…>` carried `To: <sip:tel:…>` (patch 0014 keeps tel URIs). After a failed SIP attempt VectorCore recorded the last route's reason ("no registration"), not the SIP code (patch 0015 records `sip_response:<code> <reason>`, `sip_timeout` or `sip_error`). Changing the default iFC in Advanced mode (pyHSS component) restarted only pyHSS (an Advanced-mode default-iFC change now restarts the S-CSCF too, `04c976e`).
