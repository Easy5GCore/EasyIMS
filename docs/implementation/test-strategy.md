# Test strategy

- **Status:** Proposed (Phase 0, revised 2026-12-10); [how it runs today](#0-where-testing-stands-2026-12-14) added 2026-12-14
- **Date:** 2026-12-10
- **Evidence** (local note, not published): `11-technology-stack.md` §4

The brief's acceptance criteria require proof that things work, not just that the UI renders. Tests are layered so each layer runs where it can.

**When:** the owner wants the product built in full first. This strategy is therefore carried out in **roadmap Phase 8**, after the feature-complete milestone ([roadmap.md](roadmap.md)). The "When" column below describes the cadence **from Phase 9 on**, once tests become merge gates. Until a feature passes the relevant level, it is labelled "built, unverified".

The final, end-to-end check on a separate host with real radio, handsets and every external NF is the
[final acceptance test](../testing/final-acceptance-test.md). The dev lab used for S1/S2 (VMs on a Proxmox host since
2026-12-13; Docker on one host before) is kept outside this repository.

## 0. Where testing stands (2026-12-14)

- **Unit and golden tests** exist for the Go packages (`go test ./...`: renderers, validators, the rendered Kamailio scripts, parsers, the MMTel engine and XCAP server, the charging gateway, MFA) and the web app (`npm test` in `web/`: the in-app docs' pages, links, anchors and diagrams, and the explanation knowledge bases' coverage). CI does not run them yet: it builds, vets, runs staticcheck and govulncheck, lints and builds the web app. Tests become merge gates in Phase 9.
- **S1/S2 in the dev lab** sipp_ipsec phones (IPsec on) behind UERANSIM 3.3 UEs and the lab's Open5GS core, a SIPp carrier, both reference ePDGs with a software SWu UE, SigScale's OCS and CHF and free5GC's CHF. The regression suite (registration, calls, PSTN in and out, `999`, SMS, conference, Wi-Fi calling) passed on 2026-12-13. UERANSIM can't modify a PDU session, so N5 media is checked on real radios instead.
- **Sending SMS (ADR-0039, phase 7 T7)**, dev lab, 2026-12-14: single send, a 2-part GSM-7 text (reassembled correctly by the SMSC), a saved-list send, a flash send (data coding 0x10) and cancel (withdraws the queued message) to the simulated phones, with per-recipient delivery followed from the SMSC records and the audit entries checked. Found and fixed: the SMSC reuses SMPP message ids after a restart, so the newest record must win. Not tested: API-token sends, a send to every subscriber (preview only), real phones.
- **MMS (2026-12-14, dev lab):** a UERANSIM UE sending from its `internet` session to MM1 with its token URL, the WAP Push notification as SMS over IMS to a sipp_ipsec phone, `m-retrieve-conf`, `m-notifyresp-ind` and the sender's `m-delivery-ind`, a group message, and the front's refusals. Real phones not yet ([MMS guide](../guides/mms.md#what-has-been-tested)).
- **S3** (srsRAN_4G) is not set up; a real eNodeB took its place.
- **S4, real phones** on a real eNodeB and gNodeB with Open5GS 2.8.0 (working baseline): VoLTE 4G↔4G and 4G↔5G calls with QCI 1 / 5QI 1 bearers, SMS over IMS, and the MMTel spoken confirmations of dialled feature codes. 5G↔5G between two VoNR phones is not verified yet. Per handset: the device matrix in §3.
- **Scheduled, off-host backups (ADR-0034), live in the dev lab:** against an sftp-only chroot account and a MinIO server on the lab test VM (and a local path). Verified: Test connection for all three target types; SFTP host-key pinning (login refused until the key is accepted); full backups copied to SFTP, S3 and a path with size and SHA-256 read-back; retention (keep 2 of 3 runs) pruning only this host's files on every target; a schedule set two minutes ahead fired once with trigger "schedule" (no repeat); a wrong SFTP password recorded as a failed upload while the other targets still succeeded, shown as a Health warning and in the status; an age-public-key backup opened with `easyimsctl backup inspect --identity-file` (a passphrase is refused); no passphrase, password, secret key or age secret key in the API output, job logs, audit or journal. Not done: a full restore from an age-key backup, the stale-backup warning on a real clock (unit-tested), and S3 against a cloud provider.
- **PSTN routing rules, least-cost routing and PBX links (ADR-0035), live in the dev lab** with SIPp carriers (answering, 503 and refused) on separate ports, a SIPp "PBX" on its own address, and two simulated phones. Verified: cheapest-first order (the cheaper of two carriers got the call, the other none); failover on a 503 with the default list and on a listed SIP code alone (read from the failed channel's tech cause, `SIP 503 Service Unavailable`), and no failover when the rule lists none (the caller saw the 503, the second carrier was not called); failover to the next carrier when the first refused connections (after the 32 s INVITE timeout), instantly once a qualify keepalive had marked it unavailable, and at a carrier's channel limit (two concurrent calls); a caller-group rule with a changed caller ID and a non-member falling to the prefix route; a block rule (403); an always-on time window rule; strip and prepend, caller groups, windows over midnight and the cost estimate in the unit tests and the route test API; phones dialling a PBX extension range with the subscriber's short extension as caller ID (the PBX saw `4001`/`4002`); the PBX calling a phone by short extension (the phone saw caller `2001`); the PBX calling its own range refused (404); `999` and an inbound DID call unchanged. A golden-file test proves a site that uses none of it renders identical gateway files. Not done: a real SIP trunk or PBX, a silent (non-responding) carrier address beyond the refused one, and the GUI pages in a browser with real data.
- **Not yet:** the network VM matrix, the upgrade suite, UI e2e (Playwright), fuzzing, and the [final acceptance test](../testing/final-acceptance-test.md).

## 1. Levels

| Level | Scope | Where | When |
|---|---|---|---|
| Unit | Go packages (renderers, validators, saga, crypto, parsers), React components | CI | Every commit |
| Golden / determinism | Every adapter's rendered output for fixture models is byte-identical, and native validators pass (`kamailio -c`, `named-checkzone`, `nft -c` in a container or VM *build step*, never at runtime) | CI | Every commit |
| Integration | API ↔ MariaDB; agent ↔ systemd in a VM; pyHSS adapter against a real pyHSS; the read-only Open5GS import connector against MongoDB loaded with Open5GS fixture documents per release line | CI (service containers allowed for **test dependencies only**) | Every commit |
| **S0: health** | Install the packages on a fresh VM, run the setup wizard through the API, run the health check | CI VM | Every PR |
| **S1: core e2e** | SIPp 3.8 in network namespaces: REGISTER with AKAv1-MD5 (`aka_K`/`aka_OP`), INVITE, RTP both ways (`-3` exit code on RTP failure), BYE. Supplementary-service scenarios: multi-party SIPp (CDIV, barring, CLIR, ACR, DND). PSTN scenarios against a SIPp "carrier" (registration and IP auth, failover, AMR-WB↔G.711 transcoded by the PSTN gateway) | CI VM (native EasyIMS install) | Every PR touching IMS paths, plus nightly |
| **S2: 5GC lab** | Open5GS (Docker, test only) + UERANSIM 3.4 UE with an `ims` DNN; SIPp/test UE bound to the UE tun address, so traffic goes through the UPF to the P-CSCF; N5 when enabled | Nightly lab VM | Nightly |
| **S3: EPC lab** | Open5GS EPC + srsRAN_4G (ZMQ) for the VoLTE path, with Rx dedicated bearer verification (QCI 1) | Nightly lab | Nightly |
| **S4: devices** | Real handsets on the lab RAN: registration with IPsec, calls, dedicated bearer, CDIV, CLIR, 3-way calling, Ut | Owner's lab | Before each release |
| Network lab | VM matrix for the transaction engine: every interface type, lock-out scenarios, reboot inside the window, netplan takeover, a foreign networkd restart mid-transaction, bonds and bridges with traffic | Nightly VM lab | Nightly |
| Upgrade | Install release N-1, create data, upgrade to N, verify, roll back to N-1, verify | CI VM | Every release |
| UI e2e | Playwright against the S0 VM (flows: setup wizard, add subscriber, add carrier, network transaction with confirm), plus an axe accessibility check | CI | Every PR touching `web/` |
| Security | govulncheck, gosec, osv-scanner, secret-canary scan of all logs after the S1 suite, SIP/Diameter fuzz | CI | Every PR; fuzzing in Phase 8 and before each release |

## 2. Known coverage gaps (stated, not hidden)

- **IPsec sec-agree:** no maintained open-source UE stack supports it. The dev lab uses sipp_ipsec (SIPp with IMS-AKA and the IPsec SAs, pinned in the dev lab), which covers the P-CSCF side; handset behaviour is covered only at S4 (devices).
- **Ut/GBA:** GBA is not supported. Ut with digest or source-IP binding is covered at S1 (HTTP client) and S4.
- **EVS transcoding:** only with an operator-supplied library, so it is not in CI.
- **Real carrier behaviour:** only when a test trunk is available (Q7).

## 3. Device matrix (filled in during Phase 8)

Results so far, from the working baseline (2026-12-13/14; – = not tested yet):

| Handset | OS / modem | SIM | VoLTE reg | IPsec | QCI1 bearer | VoNR | CDIV | CLIR | 3-way | Ut | Notes |
|---|---|---|---|---|---|---|---|---|---|---|---|
| iPhone 14 Pro Max | – | test SIM, 001-01 | Yes (LTE and NR) | Yes | Yes | 5QI 1 flow accepted (4G↔5G calls) | – | – | – | – | 5G↔5G not tested: needs a second VoNR phone |
| Samsung | – | test SIM, 001-01 | Yes (LTE and NR) | Yes | Yes | – | – | – | – | – | |
| Samsung SM-G715U1 | – | test SIM, 001-01 | Yes | No (AKAv2-MD5 without IPsec) | – | – | – | – | – | – | Registers with Digest AKAv2-MD5 (accepted since 2026-12-14); a call to it and SMS over IMS worked |
| Pixel 7 | – | test SIM, 001-01 | Yes (NR) | Yes | – | No: the gNB refused its 5QI 1 flow | – | – | – | – | Pixels keep VoNR off on test PLMNs; turn VoNR on, or use EPS fallback |

## 4. Acceptance criteria mapping

| Brief acceptance item | Evidence |
|---|---|
| Installation | S0 on clean 26.04, plus the upgrade suite |
| Networking | The network lab matrix, plus a reboot persistence test |
| IMS components healthy | S0 health check, plus S1 |
| Subscriber provisioning | Integration (pyHSS, the MMTel service documents and Ut/XCAP; Open5GS import read path), plus S1/S2 using subscribers created through the UI wizard |
| Registration | S1 (SIPp AKA), S2/S3 (through the core), S4 (devices with IPsec) |
| Calling with two-way RTP | S1 RTP checks, rtpengine `query` counters, S4 |
| VoLTE / VoNR | S3 / S2 signalling, plus S4 devices with bearer evidence (pcap of Gx RAR, dedicated bearer, or N5) |
| Supplementary services | S1 multi-party scenarios, plus S4 |
| PSTN | S1 carrier scenarios, plus a real trunk if available |
| Diagnostics | The health check runs in S0, plus injected-fault tests (stopped NF, broken binding, missing Rx peer) asserting the explanation output |
| No shell needed | The UI e2e flows cover every admin task in the brief, and a checklist in the release process |

## Voicemail and MWI (ADR-0033)

- **Unit:** `internal/mmtel/engine` (voicemail targets per condition, an explicit forward wins, a
  forward to the voicemail number becomes the own mailbox, access by the pilot and the own number),
  `internal/mmtel/vm` (PIN rules, argon2id, lockout, realtime answers, message-summary bodies, the
  SUBSCRIBE/NOTIFY sequence and refusals, SMS only on a change), `internal/sms` (the special message
  indication's UDH and DCS), `internal/agent` (spool listing, delete, rename, sweep),
  `internal/ims` (rendered files, validation, the TAS defines, the iFC).
- **S2 (dev lab, sipp_ipsec):** deposit on busy, no answer and not reachable; retrieval from the own
  phone and by mailbox and PIN; a NOTIFY after a deposit and after the messages are heard; the SMS
  indication set and cleared through the built-in SMSC. Results (2026-12-14, two simulated phones):
  - Deposits: callee not registered (not reachable: the unavailable greeting), callee answers 486
    (busy), callee answers 603 (decline counts as busy), callee rings until the no-reply timer (no
    answer). With *Leave no-answer to the phone* the call rang for 40 s without being diverted, and a
    call to the unregistered phone still reached the mailbox.
  - Retrieval: from the own phone by the pilot without a PIN (the message heard moves to Old); from
    another phone by mailbox number and PIN.
  - SIP NOTIFY: on subscribing (1/0), after a busy deposit (2/0), after a message was deleted in the
    GUI (1/0), after a message was heard (1/2), after the last new one was heard from another phone
    (`Messages-Waiting: no`, 0/3); the unsubscribe through the dialog's route set ends with a
    terminated NOTIFY.
  - SMS indication: SMS-DELIVER with TP-DCS 0xC8 and header element 01 (voicemail, count), sent on
    every change of the new count, count 0 to clear; one sent while the phone was not registered was
    delivered when it registered.
  - GUI/API: counts, message list, download (WAV) and delete; download and delete are audited.
  - Found and fixed: a site saved before voicemail got every voicemail switch off; the secret
    classifier took app_voicemail's `minpassword` and `externpass` for passwords; the 200 OK to a
    SUBSCRIBE carried no Record-Route, so refreshes and unsubscribes failed with 481.
  - Not run live (unit tests only): an explicit forward winning over voicemail, the PIN lockout,
    greeting recording and a PIN change from the phone's menu, the retention sweep.
- **S4 (real phones):** the voicemail button with the number set on the phone and on the SIM; which
  message-waiting method each phone honours (recorded in the voicemail guide); Live Voicemail on an
  iPhone with *Leave no-answer to the phone*.

## Video calls (ADR-0038)

Dev host, simulated phones sending audio plus H.264 video: a call both ways; a re-INVITE adding and removing video; call forwarding; the PSTN leg and the conference focus answering video with port 0 and audio continuing; video RTP relayed both ways; N5 video media components created; "Allow video calls" off refuses video (port 0, no video component) and audio goes on. Not verified: Rx video components against a real core, the bandwidth cap value live, QCI 2 / 5QI 2 bearers and video on real phones.

## Call records (ADR-0036)

Unit tests: the correlator's derivation (every result, direction, forwarded-to, voicemail, video, carrier matching, open and final state, repeated rows), the CSV export (formula defusing), the usage reports, the Asterisk internal CDR template and the S-CSCF script tokens' explanations.

Dev host, simulated phones: an answered call both ways, busy (486), declined (603), no answer (408) and a call to a missing party recorded with the right result, setup time, duration, access type and video flag; the records page, filters, detail and usage reports read the same rows. Found and fixed in the lab: a cancelled call was recorded as no answer (the 408 rows of the torn-down branches won over the 487; re-verified live, now "cancelled"), the gateway CDR file had doubled quotes, so its rows were skipped (re-verified live: the row arrives with the carrier and the IMS Call-ID), and the PSTN direction was lost (an AVP set in the S-CSCF's failure route or in the reply route of a branch made there does not reach the accounting; the correlator now takes the direction from the gateway CDR that claims the call's Call-ID, and a PBX link, named `pbx:<id>` in the CDR, gives `pbx_out` and `pbx_in`). The direction fix and the PBX directions are unit-tested and still need the final integration deploy to be seen live. Voicemail was verified live: a call to an unregistered, mailbox-holding subscriber is answered by voicemail and its record has the voicemail flag, from the `vm` direction marker. Not verified: access type of the called party (needs a phone that sends P-Access-Network-Info on the 200), incoming PSTN calls, forwarded-to live, the CSV export and usage reports against a long history, and retention pruning on a real clock.

## Registration stress fixes (Kamailio 0041/0042, pyHSS 0009)

Dev host, 2026-12-14, after deploying all three:

- 150 EasyIMS de-registrations (RTR, reregister mode), 0 failures; the HSS
  database connection count stayed flat. 40 create/delete cycles of an IMS
  subscriber through pyHSS while another 150 de-registrations ran: all
  under 0.1 s, no 20 s timeouts.
- 11-minute soak (two simulated phones, 10 s expiries, de-registration at
  random moments, RTRs from the API every 15-35 s): no crash, no 500; one
  re-REGISTER lost its IMPU between SAR and SAA and was answered 503 (with
  Retry-After); no contact left unlinked from an IMPU afterwards (the same
  scenario left 5 of about 300 before patch 0042).
- pyHSS regression test (`tests/test_database_session_release.py`) fails
  without patch 0009 and passes with it.
