// Route blocks of the P-CSCF script (internal/ims/templates/kamailio_pcscf/:
// kamailio_pcscf.cfg, pcscf.cfg.tmpl, route/register.cfg, route/mo.cfg,
// route/mt.cfg, route/rtp.cfg), explained as EasyIMS uses them.
//
// Addresses used below: I-CSCF 127.0.1.1:4060, S-CSCF 127.0.1.2:6060 (ADR
// 0011); the P-CSCF listens on its site IP (Gm side) and runs rtpengine as
// the IMS-AGW (ADR 0006). The P-CSCF modules ims_ipsec_pcscf,
// ims_usrloc_pcscf, ims_registrar_pcscf and ims_qos are built from upstream
// master (ADR 0024); the rest is Ubuntu's Kamailio 6.0.5.
import type { RouteDoc } from "./types.ts";

export const pcscfRoutes: RouteDoc[] = [
  // ------------------------------------------------------------------
  // kamailio_pcscf.cfg: main route and common blocks
  // ------------------------------------------------------------------
  {
    component: "pcscf",
    kind: "request_route",
    name: "",
    title: "Main request route (every SIP request)",
    purpose:
      "Every SIP request the P-CSCF receives starts here: requests from UEs on the Gm side (plain UDP/TCP or through an IPsec security association) " +
      "and requests from the core (the I-CSCF on 127.0.1.1:4060, the S-CSCF on 127.0.1.2:6060). " +
      "It runs the common checks, handles CANCEL, reg-event NOTIFY and retransmissions, hands requests that carry a To tag to `WITHINDLG`, " +
      "and classifies every initial request as either terminating (towards a UE, `MT`) or originating (from a UE, `MO`, or `REGISTER`).\n\n" +
      "A request is terminating when its first Route header is `sip:term@pcscf.<domain>`: that is the Path entry the P-CSCF inserted at registration, " +
      "which the S-CSCF puts back as a Route when it sends a request to the UE. Everything else comes from a UE. " +
      "The block ends by record-routing INVITE, SUBSCRIBE and REFER (a REFER's NOTIFYs come back on its dialog) and relaying through `RELAY`.",
    steps:
      "1. Logs a notice line with method, R-URI, From, source address, To and Call-ID.\n" +
      "2. `route(REQINIT)`: memory, Max-Forwards, sanity and shutdown checks; absorbs retransmissions; 100 Trying for INVITE.\n" +
      "3. `WITH_IPSEC`: for a REGISTER, records the source IP in htable `ipsec_clients` when the request carries exactly one Security-Client header, and clears it otherwise. " +
      "Later routes call `ipsec_forward()` only for addresses in that table.\n" +
      "4. CANCEL: relayed if it matches a transaction (`t_check_trans()`), otherwise ignored.\n" +
      "5. NOTIFY addressed to the P-CSCF itself: `route(NOTIFY)` (reg-event).\n" +
      "6. Retransmissions: `t_precheck_trans()` / `t_check_trans()` stop requests that are already being processed.\n" +
      "7. `route(WITHINDLG)`: requests with a To tag end there.\n" +
      "8. An UPDATE, BYE or PRACK without a To tag gets 403 (target refresh or subsequent request outside a dialog).\n" +
      "9. Sets `FLT_DIALOG` (dialog tracking) for everything except REGISTER and SUBSCRIBE, then `loose_route()`.\n" +
      "10. Terminating (`$route_uri` user `term`): `handle_ruri_alias()` takes the UE's real address out of the R-URI's `alias` parameter, `$du` is cleared so the request goes to the R-URI host and port, " +
      "the `ENC_*` route matching the destination protocol sets the rtpengine flags (`ENC_RTP` for UDP/TCP), `NATMANAGE` runs, the Record-Route user becomes `mt`, and `route(MT)` follows.\n" +
      "11. Originating: `force_rport()`, `add_contact_alias()` for INVITE and REGISTER, `FLT_NAT`. A REGISTER goes to `route(REGISTER)` and stops there. " +
      "Any other request gets Record-Route user `mo`, flag `FLT_MOBILE_ORIG`, longer timers (`t_set_fr(120000, 30000)`) and `route(MO)`; an INVITE then gets the `DEC_*` flags for its arrival protocol (`DEC_RTP` for UDP/TCP) and `NATMANAGE`.\n" +
      "12. An MO INVITE gets its P-Charging-Vector here (`sip_p_charging_vector(\"g\")`), after the last `msg_apply_changes()`, so the icid-generated-at address is filled in.\n" +
      "13. `record_route()` for INVITE, SUBSCRIBE and REFER, then `route(RELAY)`.\n\n" +
      "The `WITH_SBC` / `WITH_SBC_CALL` branches (an SBC dispatcher set in front of the core) and the `WITH_WEBSOCKET` port check are compiled out: EasyIMS never defines those names.",
    ims:
      "P-CSCF procedures of TS 24.229 §5.2: §5.2.6.3 (requests initiated by the UE) and §5.2.6.4 (requests terminated by the UE). " +
      "The `term` user in the P-CSCF's Path entry (RFC 3327) is how the P-CSCF recognises the terminating case.",
    related: ["REQINIT", "NOTIFY", "WITHINDLG", "REGISTER", "MO", "MT", "NATMANAGE", "ENC_RTP", "DEC_RTP", "RELAY"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "SBC_GET_CPARAMS",
    title: "SBC: copy Contact parameters into C-Params (inactive)",
    purpose:
      "Adds a `C-Params` header carrying the Contact header's parameters, so an SBC in front of the core can restore them. " +
      "It is only referenced from `WITH_SBC` code (as a reply route for INVITEs coming back from an SBC), and EasyIMS never defines `WITH_SBC`: this block never runs.",
    related: [""],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "REQINIT",
    title: "Initial checks for every request",
    purpose:
      "Called first from the main route. Rejects or drops requests the P-CSCF must not process (overload, too many hops, malformed, shutting down), " +
      "answers OPTIONS addressed to the P-CSCF, absorbs retransmissions of requests it already has a transaction for, and sends 100 Trying for INVITE.",
    steps:
      "1. A MESSAGE without a Contact header gets `Contact: <sip:$Ri:$Rp>` (the P-CSCF's own receiving address), applied at once with `msg_apply_changes()`. " +
      "ims_ipsec_pcscf rebuilds the stored request when it forwards a reply and fails without a Contact; RFC 3428 lets phones omit it, and replies to MO SMS were lost before this fix.\n" +
      "2. OPTIONS to the P-CSCF itself: `options_reply()` answers 200 OK and the route ends.\n" +
      "3. Shared memory more than 95 % in use: 503 Server overloaded.\n" +
      "4. `CAPTURE_SCRIPT_MODE` (never defined): per-transaction siptrace from the script. EasyIMS mirrors every message at the core level instead (siptrace `trace_mode` 1, switched by siptrace.status).\n" +
      "5. `WITH_ANTIFLOOD` (never defined): pike flood detection and an `ipban` htable.\n" +
      "6. `mf_process_maxfwd_header(\"10\")`: Max-Forwards exhausted gives 483 Too Many Hops.\n" +
      "7. `sanity_check(\"1511\", \"7\")`: a malformed request is logged and dropped without a reply.\n" +
      "8. Initial requests while Kamailio's shutdown mode is set: 503 Server shutting down.\n" +
      "9. `t_lookup_request()`: a retransmission of a request with a live transaction ends here; tm resends the last reply itself.\n" +
      "10. INVITE only: `send_reply(\"100\", \"Trying\")`. RFC 4320 §4.1 forbids an immediate 100 to a non-INVITE request such as REGISTER.",
    related: ["", "RELAY"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "RELAY",
    title: "Relay statefully",
    purpose:
      "Forwards the current request with `t_relay()` (creating the transaction if there is none yet) and ends the script. " +
      "When the relay fails (no route, DNS failure, send error), `sl_reply_error()` answers with the reply that matches Kamailio's internal error (for example 477 or 500).",
    related: ["", "REGISTER_CONTINUE", "WITHINDLG"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_SEND_SOCKET",
    title: "Requests to a UE without IPsec: no forced send socket",
    purpose:
      "Called last by `MT`, `MT_indialog` and `MO_indialog`. `loose_route()` forces the socket of the P-CSCF's own Route entry (rr `force_send_socket`), its SIP port 5060, and with `tcp_reuse_port=yes` a TCP connection Kamailio opens on a forced socket leaves from that port. " +
      "A request too large for UDP (`udp_mtu_try_proto=TCP`) to a UE registered over UDP from its port 5060 therefore opened P-CSCF:5060 → UE:5060, the same four-tuple the UE's own TCP connection for its next large request needs: iOS then fails that connect with EADDRINUSE and the INVITE never leaves the phone. " +
      "Un-forced (`$fs = $null`), the P-CSCF connects from an ephemeral port: the site include sets `tcp_source_ipv4` to the P-CSCF address, since without it Kamailio binds an unforced connection to its first TCP listener, port 5060 included. A connection the UE opened is still reused, and UDP leaves from the first SIP socket, the same 5060.",
    steps:
      "1. A request with one Via (it came from the UE) or no forced socket: nothing to do.\n" +
      "2. `WITH_IPSEC` and the next hop is an IPsec client: keep the socket `ipsec_forward()` forced. The P-CSCF's TCP connections to such a UE must start at its protected client port (TS 33.203 §7.1, port_pc to port_us), which is why `tcp_reuse_port` stays on.\n" +
      "3. Otherwise `$fs = $null`.",
    ims: "TS 33.203 §7.1 (ports of the security associations); RFC 3261 §18.1.1 (switching to TCP for large requests).",
    related: ["MT", "MT_indialog", "MO_indialog", "RELAY"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "WITHINDLG",
    title: "Requests inside an established dialog",
    purpose:
      "Handles every request that carries a To tag: ACK, BYE, re-INVITE, UPDATE, PRACK, in-dialog INFO or MESSAGE, NOTIFY for a subscription. " +
      "Requests without a To tag return to the main route. Such requests follow the Record-Route set the P-CSCF built at dialog set-up, " +
      "where the P-CSCF's own entry carries the user `mo` (the dialog was started by a UE served here) or `mt` (the dialog was started towards a UE served here).",
    steps:
      "1. `loose_route()` succeeds (the request carries the P-CSCF's Route entry):\n" +
      "   - when no destination was set by it, `handle_ruri_alias()` routes to the UE's real address taken from the `alias` parameter of the R-URI (the UE's Contact);\n" +
      "   - Route user `mt`: `route(MT_indialog)` (the request goes towards the UE); otherwise `route(MO_indialog)` (the request comes from the UE);\n" +
      "   - `route(NATMANAGE)` updates rtpengine for re-INVITE, UPDATE, ACK with SDP and BYE;\n" +
      "   - arms `failure_route[WITHINDLG_STALE_ROUTE]` and relays through `RELAY`.\n" +
      "2. ACK without a Route for the P-CSCF: relayed if it matches a transaction (an ACK for a negative reply), otherwise discarded.\n" +
      "3. Any other in-dialog request not routed to the P-CSCF: 404 Not here.",
    ims: "TS 24.229 §5.2.6.3 and §5.2.6.4 cover target refresh and subsequent requests in both directions; the P-CSCF stays on the path through Record-Route.",
    related: ["", "MO_indialog", "MT_indialog", "NATMANAGE", "WITHINDLG_STALE_ROUTE", "RELAY"],
  },
  {
    component: "pcscf",
    kind: "failure_route",
    name: "WITHINDLG_STALE_ROUTE",
    title: "Retry an in-dialog request that hit the I-CSCF (477)",
    purpose:
      "Armed by `WITHINDLG` for every in-dialog request it relays. If the request failed with 477, the dialog's remote target resolved to the I-CSCF, " +
      "which only takes part in the initial INVITE and cannot route an in-dialog request. The route clears `$du`, adds a fresh branch from the current R-URI with `append_branch()` " +
      "(the failed branch is used up, so a bare `t_relay()` would have nothing to send) and relays again, straight to the target. Any other failure is passed back unchanged.\n\n" +
      "The root cause was found later: a Contact carrying two `alias` parameters, the first pointing at the I-CSCF. `ADD_CONTACT_ALIAS_ONCE` now prevents that; this route remains as a safety net.",
    related: ["WITHINDLG", "ADD_CONTACT_ALIAS_ONCE"],
  },
  {
    component: "pcscf",
    kind: "failure_route",
    name: "SBC_failure",
    title: "SBC fail-over (inactive)",
    purpose:
      "Fail-over between SBCs of dispatcher set `DISPATCHER_LIST_SBC`: on a branch timeout or a 5xx/6xx it tries the next SBC with `ds_next_dst()` and relays again; " +
      "when none is left it answers 504 with `Retry-After: 30`. The `WITH_IPBLOCK` part counts failed REGISTERs per source IP. " +
      "Only `WITH_SBC` code arms this route, and EasyIMS defines neither `WITH_SBC` nor `WITH_IPBLOCK`, so it never runs.",
    related: ["", "REGISTER_CONTINUE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "NOTIFY",
    title: "reg-event NOTIFY from the S-CSCF",
    purpose:
      "Handles a NOTIFY addressed to the P-CSCF itself. `reginfo_handle_notify(\"pcscf_location\")` reads the reginfo XML body and updates the P-CSCF's own contact store " +
      "(for example removes contacts the S-CSCF deregistered on the network side). The P-CSCF answers 200 when the body was applied and 500 otherwise. " +
      "After a 200, with `WITH_N5` + `WITH_N5_REG`, `N5_REG_NOTIFY` queues the deletion of the N5 registration sessions of UEs the network de-registered.\n\n" +
      "The P-CSCF subscribes to the reg event only with `WITH_REGINFO` (`subscribe_to_reginfo` 1), which the EasyIMS templates do not define; without that subscription the S-CSCF has no reason to notify the P-CSCF and this route is rarely reached.",
    ims:
      "TS 24.229 §5.2.3 (the P-CSCF's subscription to the user's registration-state event package, RFC 3680) and §5.2.5.2 (network-initiated de-registration).",
    related: ["", "N5_REG_NOTIFY"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ON_NR",
    title: "Which access is the UE on: LTE, NR or Wi-Fi?",
    purpose:
      "Classifies a UE's access, which selects N5 (PCF) rather than Rx (PCRF) for a UE on NR when both are enabled, and the Wi-Fi calling QoS policy for a UE on Wi-Fi (ADR-0028). " +
      "Input: `$var(pani)` (a P-Access-Network-Info value, possibly empty) and `$var(ue_ip)`. " +
      "Output: `$var(ue_acc)` 0 LTE (or another 3GPP access), 1 NR, 2 Wi-Fi; `$var(ue_acc_name)` `lte`, `nr` or `wifi`; `$var(ue_nr)` 1 on NR, otherwise 0. The name is older than Wi-Fi support and was kept.",
    steps:
      "1. With a P-Access-Network-Info: a value starting with `3GPP-NR` (after any spaces) is NR; a non-3GPP access is Wi-Fi: `IEEE-802.11` (any variant), `3GPP-WLAN`, `untrusted-non-3GPP-VIRTUAL-EPC` and the other non-3GPP values (wired, DSL, cable, fibre, satellite broadband, 3GPP2; see the regex); anything else LTE.\n" +
      "2. That access goes to `UE_ACCESS_FACT` as a `sip` fact dated `$var(pani_at)` (when the UE sent it): taken unless the UE's record holds a newer fact (a packet core report that came after the request); a change is logged once at NOTICE (\"IMS: UE ... changed access from X to Y ..., from sip\").\n" +
      "3. `$var(ue_acc)` = what htable `ue_access` now holds for the address (the header's access, or a newer report's), else LTE.\n" +
      "4. `$var(ue_acc_name)` and `$var(ue_nr)` are set from `$var(ue_acc)`.",
    ims:
      "Access types such as `3GPP-NR-FDD`, `3GPP-E-UTRAN-FDD` and `IEEE-802.11`, and the access classes `3GPP-WLAN` and `untrusted-non-3GPP-VIRTUAL-EPC`, are defined for P-Access-Network-Info in TS 24.229 §7.2A.4 (with RFC 7315 and RFC 7913). The GUI's SIP trace classifies with the same list (internal/ims `ParsePANI`), so its VoLTE, VoNR and VoWiFi filter agrees with this route. " +
      "A UE re-registers when its access changes (GSMA IR.51 §2.2.1, IR.92); it keeps its IMS address only when the ePDG and the PGW hand the session over.",
    related: ["UE_ACCESS_FROM_MSG", "UE_ACCESS_FROM_TREQ", "UE_ACCESS_FACT", "WIFI_CALL_QOS", "UE_ACCESS_RECORD", "N5_EVENT"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ACCESS_FROM_MSG",
    title: "Access type from the current message",
    purpose:
      "Takes P-Access-Network-Info and the source IP from the message being processed, dates the header now (`$var(pani_at)` = `$Ts`) and calls `UE_ON_NR`. " +
      "Used where the UE itself sent the message: the REGISTER (`REGISTER`), and replies from the called UE (`MT_reply`, `MT_indialog_reply`, both for the Wi-Fi calling QoS check and for Rx versus N5).",
    related: ["UE_ON_NR", "REGISTER", "MT_reply", "MT_indialog_reply", "WIFI_CALL_QOS"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ACCESS_FROM_TREQ",
    title: "Access type from the transaction's request",
    purpose:
      "Takes P-Access-Network-Info and the source IP from the request stored in the transaction (`$T_req(...)`), dates the header when the request arrived (`$avp(ue_req_at)`, now when absent) and calls `UE_ON_NR`. " +
      "Used on replies where the UE sent the request: `MO_reply`, `MO_indialog_reply` (the Wi-Fi calling QoS check, then Rx versus N5), and the 200 OK of a REGISTER in `UE_ACCESS_RECORD` and `N5_REG_SIGNALLING`.",
    related: ["UE_ON_NR", "MO_reply", "MO_indialog_reply", "UE_ACCESS_RECORD", "N5_REG_SIGNALLING", "WIFI_CALL_QOS"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "WIFI_CALL_QOS",
    title: "Per-call QoS for a UE on Wi-Fi?",
    purpose:
      "Wi-Fi calling (ADR-0028): decides whether this call leg gets per-call QoS (Rx, then N5) when the UE is on Wi-Fi. " +
      "Input: `$var(ue_acc)` and `$var(ue_ip)` from `UE_ON_NR` (called just before through `UE_ACCESS_FROM_TREQ` or `UE_ACCESS_FROM_MSG`). Output: `$var(wifi_noqos)`, 1 when the leg gets none.\n\n" +
      "Without `WITH_WIFI_QOS` (Wi-Fi calling QoS **off**, the default) a UE on Wi-Fi gets `$var(wifi_noqos)` 1 and an INFO line; its calls then use the default bearer of the ePDG's session. " +
      "Some ePDGs carry no separate voice bearer (osmo-epdg; its master branch drops the call on the bearer request), and a failed bearer can end the call; vectorcore-ePDG accepts them. " +
      "With `WITH_WIFI_QOS` (**same as cellular**) the body is compiled out and every UE gets `$var(wifi_noqos)` 0: Rx, then N5, as on LTE; the ePDG must then accept the PGW's Create Bearer Request over S2b.",
    steps:
      "1. `$var(wifi_noqos)` = 0.\n" +
      "2. Without `WITH_WIFI_QOS`, and when `$var(ue_acc)` is 2 (Wi-Fi): `$var(wifi_noqos)` = 1 and \"QoS: UE ... is on Wi-Fi and Wi-Fi calling QoS is off\" is logged.\n\n" +
      "The callers (`MO_reply`, `MO_indialog_reply`, `MT_reply`, `MT_indialog_reply`) `exit` the reply route when it is 1, before any Rx or N5 request; the reply itself still goes on to the UE (its IPsec forwarding and rtpengine rewrite were done before).",
    ims:
      "TS 23.402 §7 (S2b over an untrusted WLAN) and TS 29.212 (Gx with RAT-Type WLAN, IP-CAN-Type Non-3GPP-EPS): the policy function can bind Rx to an S2b session, but the dedicated bearer depends on the ePDG. Registration-time Rx is separate and always sent (route `REGISTER`).",
    related: ["UE_ON_NR", "MO_reply", "MO_indialog_reply", "MT_reply", "MT_indialog_reply"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ACCESS_RECORD",
    title: "Record the UE's access for the GUI",
    purpose:
      "Runs on the 200 OK of every REGISTER (from `REGISTER_reply`, right after `pcscf_save`). It makes and refreshes what the GUI shows of each registered UE's access in htable `ue_acc`, keyed by the UE's address: " +
      "`2|<access>|<source>|<confirmed>|<changed>|<registered>|<expires>|<transport>|<IMPU>|<SIP at>|<policy source>|<policy at>|<policy access>|<IP-CAN type or accessType>|<RAT type>|<access gateway>|<ULI>|<Cellular-Network-Info>|<P-Access-Network-Info>` (times in Unix seconds). " +
      "The Subscribers and Wi-Fi Calling pages (access badge, its source and last confirmation, the packet core's report, Wi-Fi access point MAC, last cell), the Overview (registered UEs split by access) and Health read it through easyims-agent. " +
      "The record goes with the registration (event_route[pcscf:contact-removed]), not here.",
    steps:
      "1. `$var(uar_ip)` = the REGISTER's source address (`$T_req($si)`).\n" +
      "2. De-registration (`Expires: 0` in the REGISTER, or `expires=0` on its Contact, the same test as the keepalives): nothing is written; the contact `pcscf_save` removed took the record with it.\n" +
      "3. `UE_ACCESS_FROM_TREQ`: the access from the REGISTER's P-Access-Network-Info (also notes an access change).\n" +
      "4. Lifetime: the expiry the 200 OK grants (`$expires(max)`), else the REGISTER's (`$T_req($expires(max))`), else `UE_REGISTRATION_EXPIRES`; plus 60 s, so a late refresh does not lose the record. `$var(uar_until)` = now (`$Ts`) + that.\n" +
      "5. `$var(uar_cni)` = the REGISTER's Cellular-Network-Info (the last cell a UE on Wi-Fi saw, TS 24.229 §7.2.15), any `|` turned into `/` with `{s.replace,|,/}` so it cannot split the record; empty when absent.\n" +
      "6. `UE_ACCESS_REC_SPLIT` reads the existing record. Without one, a new one starts: source `sip` dated `$var(pani_at)` when the REGISTER named its access, else `none` dated now; no packet core report yet.\n" +
      "7. Sets the access (`$var(ue_acc_name)`), registered = `$Ts`, the expiry time, the REGISTER's transport (`$T_req($pr)`), the To URI without parameters (`$(tu{s.select,0,;})`), the Cellular-Network-Info and, when sent, the P-Access-Network-Info; what the record holds from the packet core and the time of its last fact stay. `UE_ACCESS_REC_JOIN` writes it with its own expiry (`$shtex`).\n" +
      "8. `ue_access` gets the same lifetime (`$shtex`).",
    ims: "TS 24.229 §7.2A.4 (P-Access-Network-Info) and §7.2.15 (Cellular-Network-Info).",
    related: ["REGISTER_reply", "UE_ACCESS_FROM_TREQ", "UE_ON_NR", "UE_ACCESS_REC_SPLIT", "UE_ACCESS_REC_JOIN", "pcscf:contact-removed"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "WIFI_POOL_CHECK",
    title: "Refuse a Wi-Fi REGISTER from outside the UE pools",
    purpose:
      "`WITH_WIFI_POOL_CHECK` (defined when at least one UE pool is declared under Network). Called first in `REGISTER`. " +
      "An ePDG gives the phone an address of the APN its tunnel names, which for Wi-Fi calling is the IMS APN, so a phone on Wi-Fi registers from the same IMS pool as on LTE (ADR-0028: there is no Wi-Fi APN or pool). " +
      "A REGISTER that says Wi-Fi but comes from outside every declared pool means the ePDG put the session on another APN (osmo-epdg keeps the first APN each IMSI attached with, such as `internet`, until it restarts): " +
      "it is refused with 403, never silently accepted, and recorded in htable `wifi_bad_apn` for a day, which Health, the subscriber page and the Packet core checks explain.",
    steps:
      "1. No P-Access-Network-Info, or one that doesn't say Wi-Fi (a non-3GPP access: `IEEE-802.11...`, `3GPP-WLAN`, `untrusted-non-3GPP-VIRTUAL-EPC` and the others UE_ON_NR counts as Wi-Fi): return, nothing checked.\n" +
      "2. `is_in_subnet(\"$si\", UE_POOLS)`: the source address is in a declared UE pool: return, the REGISTER goes on.\n" +
      "3. Otherwise the `wifi_bad_apn` record of the address is written: first time (kept from an earlier record), last time (`$Ts`), count (plus one), the To URI without parameters and the P-Access-Network-Info.\n" +
      "4. Logs a WARNING, adds `Warning: 399 pcscf.<IMS domain> \"Wi-Fi access from outside the IMS UE pools: the ePDG is not using the IMS APN\"` to the reply, answers `403 Forbidden - Wi-Fi access outside the IMS UE pools` and exits: no contact is saved, nothing reaches the I-CSCF.",
    ims:
      "TS 23.402 §7.2 (the ePDG asks the PGW for the APN the UE requests in IKEv2), TS 24.302 §7.2.2 (the UE names the APN in IDr), RFC 3261 §20.43 (Warning 399). " +
      "Fix the ePDG; if that can't be done, declare the pool it really uses (Network → Routes → UE pool routing) and deploy the IMS again.",
    related: ["REGISTER", "UE_ON_NR"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "NATPING",
    title: "Keepalive OPTIONS to registered UEs",
    purpose:
      "Run by the rtimer `NATPING` every 30 seconds in its own process (`WITH_NATPING`, the P-CSCF NAT ping setting). " +
      "It keeps NAT bindings, TCP connections and the path through the IPsec SAs alive, and finds UEs that have gone away.\n\n" +
      "Each entry of htable `natping` is one registered UE: key = the address the UE registered from (`sip:ip:port`, with `;transport=tcp|tls` when not UDP; with IPsec, the UE's protected server port), " +
      "value = its Contact URI. htable `natpingfrom` holds the local socket to send from (with IPsec, the P-CSCF's protected client port). Both are filled on the 200 OK of a REGISTER.",
    steps:
      "1. `route(preload_pcscf)`: after a restart, rebuilds `natping` from the database once.\n" +
      "2. Locks `natping` and walks it with an htable iterator.\n" +
      "3. For each UE, fills `$uac_req(...)`: method OPTIONS, R-URI and To = the Contact, From = `PCSCF_URL`, outbound URI = the UE's address, socket from `natpingfrom`, `evroute` 1; then `uac_req_send()`.\n" +
      "4. Replies (or a timeout) arrive in `event_route[uac:reply]`.",
    related: ["preload_pcscf", "uac:reply", "REGISTER_reply", "htable:expired:natping"],
  },
  {
    component: "pcscf",
    kind: "event_route",
    name: "uac:reply",
    title: "Result of a keepalive OPTIONS",
    purpose:
      "Runs for every OPTIONS sent by `NATPING` (`uac_req_send()` with `evroute` 1). `$uac_req(evtype)` is 1 when a SIP reply arrived and 2 when tm generated the result locally (no answer); `$uac_req(evcode)` is the status code.",
    steps:
      "1. 200 received: the failure counter `natpingfail` for this UE address is cleared.\n" +
      "2. Anything else: the counter is increased.\n" +
      "3. More than 10 failures in a row (about five minutes at 30 s): builds the contact's alias (`alias=ip~port~N`, N = 1 UDP, 2 TCP, 3 TLS), " +
      "removes the UE's IPsec SAs with `ipsec_destroy_by_contact()` (`WITH_IPSEC`), deletes the contact from `pcscf_location` with `pcscf_unregister()`, " +
      "and removes the UE from `natping`, `natpingfrom` and `natpingfail`.",
    ims: "This is a local liveness check, not a 3GPP procedure: the S-CSCF and HSS still hold the registration until it expires or the UE re-registers.",
    related: ["NATPING"],
  },
  {
    component: "pcscf",
    kind: "event_route",
    name: "htable:expired:natping",
    title: "A keepalive entry expired",
    purpose:
      "Runs from the htable timer when an entry of `natping` expires (its lifetime is the registration expiry, so this happens when a UE stopped re-registering). " +
      "It only logs the key and value at INFO level; the UE simply drops out of the keepalive loop.",
    related: ["NATPING"],
  },
  {
    component: "pcscf",
    kind: "event_route",
    name: "htable:mod-init",
    title: "htable module start",
    purpose:
      "Runs once when the htable module initialises at start-up, after it loaded its tables from the database and before the SIP workers start. " +
      "It writes a debug log line and, with `WITH_N5_REG`, records the load time in `$shv(n5_reg_loaded)`: `N5_REG_SWEEP` uses it to find the saved `n5_reg` rows that had already expired, which htable skipped.",
    related: ["N5_REG_SWEEP", "N5_REG_SAVE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "preload_pcscf",
    title: "Rebuild the keepalive list after a restart",
    purpose:
      "Called by `NATPING` (`WITH_NATPING`). It runs once per Kamailio start: the shared variable `$shv(preload_pcscf)` marks it done. " +
      "It reads `aor, received, received_port, received_proto` from table `pcscf_location` with `sql_query()` and refills htable `natping`, so keepalives resume for UEs registered before the restart.",
    steps:
      "1. Returns at once when `$shv(preload_pcscf)` is 1; otherwise sets it.\n" +
      "2. Queries `pcscf_location` into result set `resultset`.\n" +
      "3. Per row: key `sip:<received>:<port>` with `;transport=tcp` (proto 2) or `;transport=tls` (proto 3); value = the AOR's URI without its `alias` parameter. Written under the `natping` lock.\n" +
      "4. `sql_result_free()`.",
    related: ["NATPING"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "NRF_NFM",
    title: "NRF self-registration (disabled)",
    purpose:
      "A disabled stub (`WITH_N5`): it logs a warning and returns. EasyIMS never registers the P-CSCF with the 5GC's NRF (ADR 0009, owner decision). " +
      "The N5 requests reach the PCF through the SCP, which does its own discovery, so nothing depends on this route.",
    related: ["NRF_NFM_SUBSCRIBE_PCF"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "NRF_NFM_SUBSCRIBE_PCF",
    title: "NRF subscription to PCF (disabled)",
    purpose: "A disabled stub (`WITH_N5`), only ever called from `NRF_NFM`: it logs a warning and returns.",
    related: ["NRF_NFM"],
  },
  {
    component: "pcscf",
    kind: "event_route",
    name: "nghttp2:request",
    title: "PCF notifications (N5 listener)",
    purpose:
      "`WITH_N5`. The P-CSCF's HTTP/2 listener without TLS (h2c) on `N5_BIND_IP:N5_BIND_PORT`, the notifUri of every application session it creates; the PCF posts here directly, not through the SCP. " +
      "nghttp2 runs it in its own process. Ubuntu does not package the nghttp2 module; EasyIMS builds it with the P-CSCF modules, with the upstream h2c fix.\n\n" +
      "Every notification is answered 204, including one for a session the P-CSCF does not know (it is gone either way), and copied into the SIP trace in the call's or registration's dialog. " +
      "Nothing here waits for the PCF: deletions are queued for `N5_REAPER`.",
    steps:
      "1. Anything other than `POST .../terminate` or `POST .../notify`: 404.\n" +
      "2. Reads the session id from the body with `jansson_get()`: `resUri` for terminate, `evSubsUri` for notify (`.../app-sessions/{id}[/events-subscription]`).\n" +
      "3. `N5_FIND_SESSION` identifies it as a registration or call session and finds its Call-ID and UE.\n" +
      "4. Traces the request (with `x-easyims-from: <PCF address>`), answers `nghttp2_reply(\"204\", \"\")`, traces the answer.\n" +
      "5. Unknown session: logged, done.\n" +
      "6. terminate (TerminationInfo, `termCause` logged): `N5_SESSION_GONE` ends the call or forgets the registration session and queues the delete.\n" +
      "7. notify (EventsNotification): `N5_EVENT` for each entry of `evNotifs`, at most 10.",
    ims:
      "TS 29.514 §4.2.5 (Npcf_PolicyAuthorization_Notify) and §5.5.1 (notification callbacks); §4.2.5.3 asks the AF to delete a session the PCF terminated.",
    related: ["N5_FIND_SESSION", "N5_EVENT", "N5_SESSION_GONE", "N5_TRACE_REQ", "N5_TRACE_RSP"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_EVENT",
    title: "One event of a PCF notification",
    purpose:
      "`WITH_N5`. Called by `event_route[nghttp2:request]` for each event of an EventsNotification, with what `N5_FIND_SESSION` found.",
    steps:
      "- FAILED_RESOURCES_ALLOCATION on a call session: the call's media cannot get its QoS, so `N5_SESSION_GONE` ends the call. On a registration session the UE's signalling path is lost: counted in `n5_signalling_lost`, logged, and `N5_SESSION_GONE` deletes the session (as Rx does, TS 29.214 4.4.6.3); the UE's next REGISTER creates a new one.\n" +
      "- ACCESS_TYPE_CHANGE: reads `accessType`, `ratType` and `anGwAddr` (IPv4, else IPv6) and hands them to `N5_ACCESS_FACT`: a packet core fact about the UE's access, which updates `ue_access` and the UE's access record at once and steers later QoS requests between N5 and Rx and the Wi-Fi calling QoS policy (`UE_ON_NR`, `WIFI_CALL_QOS`).\n" +
      "- Any other event: logged.",
    ims: "TS 29.514 §4.2.5.2 (notification about an application session context event), §4.2.5.8 (resources allocation outcome), §4.2.5.10 (signalling path status) and Annex B.12 (access type change for IMS); event names from the AfEvent enumeration (§5.6.3.7).",
    related: ["nghttp2:request", "N5_SESSION_GONE", "N5_ACCESS_FACT", "UE_ON_NR", "WIFI_CALL_QOS"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_FIND_SESSION",
    title: "Which session is this notification for?",
    purpose:
      "`WITH_N5`. Looks up application session id `$var(n5n_id)` with htable iterators: first in `n5_reg` (registration sessions, `WITH_N5_REG`), " +
      "then in the MO and MT call maps (`mo_/mt_call_id_to_call_app_session_and_ue_ip_map`). " +
      "Output: `$var(n5f_use)` (`registration`, `call` or empty when unknown), `$var(n5f_cid)` (Call-ID), `$var(n5f_ue)` (UE address) and, for a call, `$var(n5f_map)` and the dialog tags `$var(n5f_ft)` / `$var(n5f_tt)`. " +
      "A linear search, acceptable because notifications are rare.",
    related: ["nghttp2:request", "N5_SESSION_GONE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_SESSION_GONE",
    title: "A session the PCF ended",
    purpose:
      "`WITH_N5`. For a call session: removes it from its call map and ends the call (`N5_END_CALL`). For a registration session: removes the UE from `n5_reg` and queues the UE in `n5_unreg`: the UE's signalling path is gone, so `N5_REG_UNREGISTER` de-registers its contacts (as the end of a registration's Rx session does) and its access record goes with them. " +
      "In both cases queues the session in htable `n5_gone` (`<use>;<Call-ID>;<UE>;<reason>`), so `N5_REAPER` sends the delete the PCF expects.",
    related: ["nghttp2:request", "N5_EVENT", "N5_END_CALL", "N5_REAPER", "N5_REG_UNREGISTER"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_END_CALL",
    title: "End a call whose QoS session is gone",
    purpose:
      "`WITH_N5`. Ends the call with Call-ID `$var(n5f_cid)` and the recorded tags. `dlg_get()` selects the dialog; because `dlg_terminate()` cannot be used outside SIP routes, " +
      "the route calls ims_dialog's RPC `dlg2.end_dlg` through `jsonrpc_exec()` with the dialog's hash entry and id: BYE to both sides of a confirmed call, or 488 and CANCEL while it is being set up, " +
      "with `Reason: SIP;cause=503;text=\"Service Unavailable\"`. Missing tags or an already ended dialog are logged and skipped.",
    ims: "TS 24.229 §5.2.8.1 (P-CSCF-initiated call release) and §5.2.8.1.2 for the Reason header when the network gives no cause.",
    related: ["N5_SESSION_GONE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_DELETE",
    title: "Delete an N5 application session",
    purpose:
      "`WITH_N5`. Deletes session `$var(n5d_id)` with `POST .../app-sessions/{id}/delete` through the SCP (the delete is a POST to the `delete` sub-resource, not an HTTP DELETE). " +
      "Headers from `N5_SBI_HEADERS`; traced with `N5_TRACE_REQ` / `N5_TRACE_RSP`. 200 or 204 = deleted, 404 = already gone; anything else is logged as a warning. " +
      "Called by `N5_REG_SIGNALLING` on a de-registration and by `N5_REAPER` for queued sessions.",
    ims: "TS 29.514 §4.2.4.2: AF application session context termination.",
    related: ["N5_REG_SIGNALLING", "N5_REAPER", "N5_SBI_HEADERS", "N5_TRACE_REQ", "N5_TRACE_RSP"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_REAPER",
    title: "Delete queued N5 sessions",
    purpose:
      "`WITH_N5`. Run by the rtimer `N5_REAPER` every 10 seconds in its own process, so no SIP worker, htable timer or HTTP/2 listener waits for the PCF. With `WITH_N5_REG` it first runs `N5_REG_UNREGISTER` (the UEs whose registration session the PCF ended). " +
      "Takes up to 20 entries from htable `n5_gone`, one per pass (open iterator, read one, close iterator, so no slot stays locked during the HTTP request), removes each and calls `N5_DELETE` with its use, Call-ID, UE and reason. " +
      "Entries come from expired registrations, network de-registrations, sessions the PCF terminated and, once after a start, the sessions whose registration expired while the P-CSCF was down (`N5_REG_SWEEP`).",
    related: ["N5_DELETE", "htable:expired:n5_reg", "N5_REG_NOTIFY", "N5_SESSION_GONE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_SBI_HEADERS",
    title: "SBI request headers for N5",
    purpose:
      "`WITH_N5`. Builds `$var(headers)` (without Content-Type): `3gpp-sbi-discovery-target-nf-type: PCF`, two `accept` headers (JSON and problem+json), " +
      "`3gpp-sbi-max-rsp-time: 10000`, `3gpp-sbi-discovery-service-names: npcf-policyauthorization` and `3gpp-sbi-sender-timestamp` in UTC with milliseconds. " +
      "The discovery headers let the SCP find a PCF for the request (indirect communication with delegated discovery).",
    ims: "TS 29.500 §5.2.3 (3gpp-Sbi-* custom headers; 3gpp-Sbi-Discovery-* carry the discovery parameters for delegated discovery through the SCP, §5.2.3.2.7).",
    related: ["N5_REG_SIGNALLING", "N5_DELETE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_TRACE_REQ",
    title: "Copy an N5 request into the SIP trace",
    purpose:
      "Called just before every N5 HTTP request and for every PCF notification (`WITH_N5`). When tracing is on (`$shv(trace_on)` 1, kept equal to siptrace.status by easyims-agent) it sends the request to the trace collector " +
      "as a HEP log record with `hlog()`, correlated by Call-ID, so the call or registration ladder shows P-CSCF and PCF. " +
      "The record holds the request line, the SBI headers, an `x-easyims-n5: registration|call` header, for a notification `x-easyims-from` (`N5_TRACE_FROM`), and the JSON body. N5 carries no keys and no OAuth token here.\n\n" +
      "Input: `$var(n5_cid)`, `$var(n5_use)`, `$var(n5_method)`, `$var(n5_url)`, `$var(headers)`, `$var(n5_body)`, optionally `$var(n5_from)`. It also empties `$var(result)` first, because http_client leaves it unchanged when an answer has no body.",
    related: ["N5_TRACE_RSP", "N5_TRACE_FROM", "N5_REG_SIGNALLING", "N5_DELETE", "nghttp2:request", "MO_N5_CALL_PCF_POLICY_AUTH", "MT_N5_CALL_PCF_POLICY_AUTH"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_TRACE_FROM",
    title: "Mark a traced N5 message as incoming",
    purpose:
      "`WITH_N5`. Sets `$var(n5_trace_from)` to an `x-easyims-from: <address>` line when `$var(n5_from)` holds the PCF's address (a notification the P-CSCF received), otherwise to nothing. " +
      "The trace collector uses it to draw the message from the PCF to the P-CSCF instead of the other way.",
    related: ["N5_TRACE_REQ", "N5_TRACE_RSP", "nghttp2:request"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_TRACE_RSP",
    title: "Copy an N5 answer into the SIP trace",
    purpose:
      "Called right after every N5 HTTP request and after answering a PCF notification (`WITH_N5`), when tracing is on. Sends an `hlog()` record with `HTTP/2 <status>` (`$var(n5_rc)`; a value under 100 is a curl error, not an HTTP status), " +
      "`x-easyims-n5`, `x-easyims-from` for a notification, `x-easyims-request` (method and URL), the `Location` header of a 201 and the answer body `$var(result)`.",
    related: ["N5_TRACE_REQ", "N5_TRACE_FROM"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "PROMETHEUS",
    title: "Prometheus metrics scrape",
    purpose:
      "`WITH_PROMETHEUS` (the metrics setting). Answers an HTTP request only when it arrived on the loopback metrics listener (`127.0.0.1:PROM_PORT`) for the metrics path (`prom_check_uri()`): " +
      "`prom_dispatch()` returns every Kamailio statistic in Prometheus text format and the route exits. Anything else falls through to the caller (ADR 0019).",
    related: ["xhttp:request"],
  },
  {
    component: "pcscf",
    kind: "event_route",
    name: "xhttp:request",
    title: "HTTP requests on the SIP TCP listeners",
    purpose:
      "xhttp hands every HTTP request received on a Kamailio TCP socket to this route. It is compiled in with `WITH_XHTTP` (set automatically by `WITH_PROMETHEUS`) and without `WITH_WEBSOCKET`. " +
      "It calls `PROMETHEUS` first; any other request, on any socket, gets 404 Not Found and the connection is closed (`set_reply_close()`).",
    related: ["PROMETHEUS"],
  },
  {
    component: "pcscf",
    kind: "event_route",
    name: "core:worker-one-init",
    title: "Restore the IPsec client list at start-up",
    purpose:
      "`WITH_IPSEC`. Runs once, in the first SIP worker, after start-up. The stored contacts and their IPsec tunnels come back after a restart " +
      "(ims_usrloc_pcscf `db_mode` 1 and the upstream-master ims_ipsec_pcscf EasyIMS builds), but htable `ipsec_clients`, which decides where `ipsec_forward()` is used, lives only in memory. " +
      "This route refills it from `pcscf_location` (contacts with `security_type` or `t_security_type` 1, keyed by their `received` address, as the main route keys it) and logs how many were restored.",
    related: ["", "REGISTER_reply"],
  },

  // ------------------------------------------------------------------
  // route/register.cfg
  // ------------------------------------------------------------------
  {
    component: "pcscf",
    kind: "route",
    name: "REGISTER",
    title: "REGISTER from a UE (AKA and IPsec set-up)",
    purpose:
      "Entered from the main route for every REGISTER from a UE: initial registration, the protected REGISTER after the 401 challenge, re-registrations and de-registrations. " +
      "It stores a pending contact, optionally subscribes to the signalling bearer over Rx, then (in `REGISTER_CONTINUE`) adds Path and P-Visited-Network-ID and sends the REGISTER to the I-CSCF.\n\n" +
      "The IPsec part happens on the replies: the 401 creates the security associations (`REGISTER_reply` calls `ipsec_create()`), and the protected REGISTER and the 200 OK then travel through them.",
    steps:
      "1. Stores the start time in htable `a` (per Call-ID) for the `register_time` statistic.\n" +
      "2. Strips any `;transport=` parameter from the R-URI. `WITH_WIFI_POOL_CHECK`: then `WIFI_POOL_CHECK` refuses (403) a REGISTER that says Wi-Fi from outside the declared UE pools (the ePDG is not using the IMS APN).\n" +
      "3. With a Contact: `pcscf_save_pending(\"pcscf_location\")` stores the contact as pending (it becomes registered on the 200 OK). Without one: 403 No contact header.\n" +
      "4. Reduces the R-URI to `sip:[user@]domain`.\n" +
      "5. `WITH_RX`: unless the UE is on NR (`UE_ACCESS_FROM_MSG`, with `WITH_N5`), and unless this is a de-registration, `Rx_AAR_Register(\"REG_AAR_REPLY\", \"pcscf_location\")` asks the PCRF to report the signalling bearer status. " +
      "Its result: 0 = AAR sent, processing continues in `REG_AAR_REPLY` when the answer arrives; 1 = no AAR needed; -1/-2 = it could not be sent. All cases continue with `REGISTER_CONTINUE`: a failed AAR never blocks registration.\n" +
      "6. Without `WITH_RX` the rest of the work (`REGISTER_CONTINUE`'s body) is part of this route: the `#!ifdef WITH_RX` block spans the end of this route and the start of `REGISTER_CONTINUE`.",
    ims:
      "TS 24.229 §5.2.2 (P-CSCF registration procedures) and TS 33.203 §7 (security association set-up). The P-CSCF adds itself to Path (RFC 3327) and negotiates IPsec with Security-Client / Security-Server / Security-Verify (RFC 3329, sec-agree).",
    related: ["", "REG_AAR_REPLY", "REGISTER_CONTINUE", "REGISTER_reply", "REGISTER_failure", "UE_ACCESS_FROM_MSG", "WIFI_POOL_CHECK"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "REG_AAR_REPLY",
    title: "Rx answer for the registration's signalling subscription",
    purpose:
      "`WITH_RX`. The async reply route named in `Rx_AAR_Register()`: runs when the PCRF's AA-Answer arrives (or the request times out), with `$avp(s:aar_return_code)` 1 on success. " +
      "Success and failure are only logged differently; both continue with `REGISTER_CONTINUE`. A PCRF answer such as IP-CAN_SESSION_NOT_AVAILABLE (a client with no Gx session, like a SIP test tool) must not fail the registration.\n\n" +
      "On a failure for a UE on Wi-Fi (`ue_access` 2) a WARNING adds the two usual causes: the Open5GS PCRF before 2.7.7 refuses it on Wi-Fi (it wants a QCI 5 / ARP 1 default bearer, which from 2.7.7 an S2b session over WLAN is not checked for), and any PCRF refuses it when the ePDG's session is not on the IMS APN. The phone registers either way, without the signalling-path subscription.",
    ims: "TS 29.214 §4.4.5: subscription to notification of signalling path status.",
    related: ["REGISTER", "REGISTER_CONTINUE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "REGISTER_CONTINUE",
    title: "Forward the REGISTER to the I-CSCF",
    purpose:
      "`WITH_RX` makes this a separate route (called from `REGISTER` or `REG_AAR_REPLY`); without Rx the same statements run inside `REGISTER`. " +
      "It prepares the REGISTER for the core and relays it to the I-CSCF.",
    steps:
      "1. Adds `Path: <sip:term@pcscf.<domain>;lr>`. The S-CSCF stores it and later routes terminating requests through it; the `term` user marks them as MT in the main route.\n" +
      "2. Replaces Supported and Require with `path`.\n" +
      "3. Adds or extends P-Visited-Network-ID with the IMS domain.\n" +
      "4. Arms `failure_route[REGISTER_failure]` and `onreply_route[REGISTER_reply]` (the `WITH_SBC` variant is compiled out).\n" +
      "5. Sets the destination to the I-CSCF, `$du = ICSCF_URI` (`sip:icscf.<domain>:<I-CSCF port>`, resolved through the site's DNS to the I-CSCF address in the settings), and calls `RELAY`.",
    ims: "TS 24.229 §5.2.2: the P-CSCF inserts Path and P-Visited-Network-ID and forwards the REGISTER to an I-CSCF of the home network.",
    related: ["REGISTER", "REG_AAR_REPLY", "REGISTER_reply", "REGISTER_failure", "RELAY"],
  },
  {
    component: "pcscf",
    kind: "onreply_route",
    name: "REGISTER_reply",
    title: "Replies to REGISTER (401 challenge, 200 OK)",
    purpose:
      "Runs for every reply to a REGISTER relayed by the P-CSCF. On a 401 it creates the IPsec security associations and removes the keys from the challenge; " +
      "on a 200 OK it saves the registration, starts keepalives, forwards the 200 through IPsec and, with N5, manages the registration's PCF session.",
    steps:
      "1. `WITH_IMS_HDR_CACHE`: caches Service-Route and P-Associated-URI per Call-ID in htables, and puts them back into a later reply that lacks them.\n" +
      "2. **200 OK**:\n" +
      "   - `pcscf_save(\"pcscf_location\")` turns the pending contact into a registered one, with the Service-Route, the associated URIs and the security parameters;\n" +
      "   - `UE_ACCESS_RECORD` keeps the UE's access (LTE, NR or Wi-Fi, with its P-Access-Network-Info and Cellular-Network-Info) in htable `ue_acc` for the GUI, or removes it on a de-registration;\n" +
      "   - `WITH_NATPING`: parses port-c and port-s from the request's Security-Client and Security-Verify and adds the UE to `natping` / `natpingfrom` for the transport used (UDP and TCP; TLS only with `WITH_PING_TLS`); a de-registration (Expires 0) removes it instead;\n" +
      "   - updates the `register_success` and `register_time` statistics;\n" +
      "   - `WITH_IPSEC`: for an IPsec client, `ipsec_forward(\"pcscf_location\", IPSEC_FORWARD_FLAGS)` sends the 200 OK through the UE's SA; a de-registration also clears the UE from `ipsec_clients`;\n" +
      "   - `WITH_N5` + `WITH_N5_REG`: `route(N5_REG_SIGNALLING)`.\n" +
      "3. **401**:\n" +
      "   - `WITH_IPSEC`: when the REGISTER had a Security-Client, `ipsec_create(\"pcscf_location\", IPSEC_DELETE_UNUSED_TUNNELS)` sets up the SAs from the UE's Security-Client and the CK/IK in WWW-Authenticate, " +
      "and adds the Security-Server header to the 401; failure answers 503 Service Unavailable (Create ipsec failed);\n" +
      "   - removes the `ck` and `ik` parameters from WWW-Authenticate before the 401 goes to the UE. The UE derives the keys itself; they are never logged.",
    ims:
      "TS 33.203 §7.1–7.2 (SA parameters and set-up) and §7.4 (re-registration hand-over); TS 24.229 §5.2.2.1: the P-CSCF removes CK and IK from the 401 and stores the registration on the 200 OK.",
    related: ["REGISTER_CONTINUE", "N5_REG_SIGNALLING", "NATPING", "UE_ACCESS_RECORD", "core:worker-one-init"],
  },
  {
    component: "pcscf",
    kind: "failure_route",
    name: "REGISTER_failure",
    title: "REGISTER failed upstream",
    purpose:
      "Runs when the REGISTER transaction ends with a negative final reply or a timeout. A local 408 (the I-CSCF did not answer) is turned into 504 Server Time-Out for the UE and counted in `register_failed`. " +
      "Other failures pass to the UE as received. The `WITH_IPBLOCK` part (ban an IP after repeated failures) is compiled out in EasyIMS.",
    related: ["REGISTER_CONTINUE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_REG_SIGNALLING",
    title: "N5 application session for the UE's IMS signalling",
    purpose:
      "`WITH_N5` + `WITH_N5_REG` (N5 enabled and the N5 registration session setting on). Runs on the 200 OK of a REGISTER. " +
      "It keeps one Npcf_PolicyAuthorization application session per UE address (that is, per IMS PDU session) that subscribes to the signalling path status; it carries no media and installs no PCC rule. " +
      "Failures are logged and never fail the registration.\n\n" +
      "The session id and the REGISTER's Call-ID are stored in htable `n5_reg` keyed by the UE address, with the registration's expiry plus 60 s. " +
      "The table is saved to the database table `n5_reg` (every 15 s when it changed, by `N5_REG_SAVE`, and at a clean shutdown) and reloaded at start, so a restarted P-CSCF still deletes its sessions and recognises the PCF's notifications for them. " +
      "Every write to `n5_reg` sets `$shv(n5_reg_dirty)`.",
    steps:
      "1. Reads the stored session for the UE (`n5_reg`).\n" +
      "2. De-registration (Expires 0 in the request or Contact): removes the entry and, if a session exists, deletes it with `N5_DELETE` (reason `de-registration`).\n" +
      "3. With `WITH_RX` too: only a UE on NR (`UE_ACCESS_FROM_TREQ`) gets an N5 session; LTE signalling is covered by `Rx_AAR_Register`.\n" +
      "4. Expiry: the 200 OK's granted expiry, else the request's, else `UE_REGISTRATION_EXPIRES`; plus 60 s.\n" +
      "5. A session already exists: only its expiry in `n5_reg` moves (re-registration).\n" +
      "6. Otherwise POSTs to the SCP at `/npcf-policyauthorization/v1/app-sessions` with afAppId `IMS Services`, dnn `ims`, the UE IPv4 or IPv6 address, " +
      "media component 0 of type CONTROL with one AF_SIGNALLING sub-component (flow 0), events FAILED_RESOURCES_ALLOCATION and ACCESS_TYPE_CHANGE, notifUri on the P-CSCF's N5 listener and suppFeat `10` (IMS_SBI). " +
      "Headers come from `N5_SBI_HEADERS`; the exchange is traced with `N5_TRACE_REQ` / `N5_TRACE_RSP`.\n" +
      "7. A 201 with a Location header: the session id (last path segment) is stored in `n5_reg`. Any other answer is logged as a warning.\n\n" +
      "Later life of the session: the PCF's notifications arrive in `event_route[nghttp2:request]`; a network de-registration (`N5_REG_NOTIFY`) and an expired registration (`htable:expired:n5_reg`) queue its delete for `N5_REAPER`.",
    ims:
      "TS 29.514 §4.2.6.7 (subscription to notification of signalling path status), §4.2.2 (Npcf_PolicyAuthorization_Create) and Annex B.4. " +
      "Open5GS 2.8 needs the CONTROL media type: it maps it to 5QI 5 and finds the ims DNN's default flow, so no N7 update or PDU session modification follows.",
    related: ["REGISTER_reply", "N5_DELETE", "N5_SBI_HEADERS", "N5_REAPER", "N5_REG_NOTIFY", "nghttp2:request", "N5_TRACE_REQ", "N5_TRACE_RSP", "UE_ACCESS_FROM_TREQ"],
  },
  {
    component: "pcscf",
    kind: "event_route",
    name: "htable:expired:n5_reg",
    title: "A registration's N5 session expired",
    purpose:
      "Runs from the htable timer when an `n5_reg` entry expires, that is when a UE's registration ran out without a de-registration. " +
      "The timer holds the htable slot lock, so the route must not wait for the PCF: it only queues the session in htable `n5_gone` " +
      "(key = session id, value `registration;<Call-ID>;<UE>;registration expired`), and `N5_REAPER` sends the delete. It also marks the table changed (`$shv(n5_reg_dirty)`) for `N5_REG_SAVE`.",
    related: ["N5_REAPER", "N5_REG_SIGNALLING", "N5_REG_SAVE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_REG_SAVE",
    title: "Save the N5 registration sessions",
    purpose:
      "`WITH_N5` + `WITH_N5_REG`. Run by the rtimer `N5_REG_SAVE` every 15 seconds in its own process. " +
      "htable's `dbmode=1` writes `n5_reg` to the database only at a clean shutdown, so a P-CSCF that was killed (a stop that ran past the unit's `TimeoutStopSec`) would come back with the table as it was at its previous start. " +
      "This route keeps the saved copy at most 15 s old.",
    steps:
      "1. On its first run after a start: `N5_REG_SWEEP`, once (`$shv(n5_reg_swept)`).\n" +
      "2. Nothing to do unless `$shv(n5_reg_dirty)` is set (every write to `n5_reg` sets it: a new or refreshed session, a de-registration, a network de-registration, an expired entry, a session the PCF ended).\n" +
      "3. Clears the flag, then calls the RPC `htable.store n5_reg` through `jsonrpc_exec()`: it deletes the table's rows and writes the live entries with their expiry.\n" +
      "4. An answer other than 200 sets the flag again (retried on the next run) and logs a warning.\n\n" +
      "The flag is cleared before the store, so a write that happens during the store is saved on the next run rather than lost.",
    related: ["N5_REG_SWEEP", "N5_REG_SIGNALLING", "htable:expired:n5_reg", "N5_SESSION_GONE", "htable:mod-init"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_REG_SWEEP",
    title: "Delete the sessions that expired while the P-CSCF was down",
    purpose:
      "`WITH_N5` + `WITH_N5_REG`. Called once per start by `N5_REG_SAVE`, before its first store. " +
      "htable skips a saved row whose expiry has passed when it loads the table (`db_expires`), so the registration sessions whose UE's registration ran out while the P-CSCF was stopped " +
      "would never reach `htable:expired:n5_reg` and would stay at the PCF. This route reads those rows from the database and queues their deletes.",
    steps:
      "1. Nothing to do if the load time `$shv(n5_reg_loaded)` (set in `htable:mod-init`) is unknown.\n" +
      "2. `sql_query()` on the P-CSCF database: the `n5_reg` rows with an expiry before the load time.\n" +
      "3. For each row with a session id that is not the UE's current one in memory (the UE may have registered again since): queues the session in `n5_gone` " +
      "(`registration;<Call-ID>;<UE>;registration expired while the P-CSCF was down`), for `N5_REAPER` to delete.\n" +
      "4. Any rows: sets `$shv(n5_reg_dirty)`, so the store right after removes them from the database, and logs how many sessions it queued.",
    ims: "TS 29.514 §4.2.4.2: the AF terminates the application session context it no longer needs.",
    related: ["N5_REG_SAVE", "N5_REAPER", "htable:mod-init", "htable:expired:n5_reg"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_REG_NOTIFY",
    title: "Network de-registration ends the N5 registration session",
    purpose:
      "`WITH_N5` + `WITH_N5_REG`. Called from `NOTIFY` after the P-CSCF's registrar accepted a reg-event NOTIFY. " +
      "It finds the UEs whose contacts the S-CSCF terminated (network de-registration) and, unless another of their contacts in the same NOTIFY is still active, " +
      "removes them from `n5_reg` and queues their session in `n5_gone` with the reason `de-registered (reg event)`.",
    steps:
      "1. Only a body of type `application/reginfo+xml`; whitespace is collapsed.\n" +
      "2. `N5_REG_NOTIFY_HOSTS` collects the hosts of contacts in state `active`, then those in state `terminated`.\n" +
      "3. For each terminated host (at most 20) not in the active list (`in_list()`): if it has an `n5_reg` entry, removes it and queues the session for `N5_REAPER`.",
    ims: "TS 24.229 §5.2.5.2 (network-initiated de-registration at the P-CSCF); reginfo body per RFC 3680.",
    related: ["NOTIFY", "N5_REG_NOTIFY_HOSTS", "N5_REAPER"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_REG_NOTIFY_HOSTS",
    title: "Contact hosts of one state in a reginfo body",
    purpose:
      "Helper of `N5_REG_NOTIFY`. Scans the collapsed reginfo XML `$var(n5x_all)` with regular-expression substitutions (`{re.subst}`) for `<contact ... state=\"<state>\"> <uri>...</uri>` " +
      "and returns in `$var(n5x_hosts)` the URI hosts (IPv6 without brackets), each followed by a comma, at most 20.",
    related: ["N5_REG_NOTIFY"],
  },

  // ------------------------------------------------------------------
  // route/mo.cfg: originating (from the UE)
  // ------------------------------------------------------------------
  {
    component: "pcscf",
    kind: "route",
    name: "MO",
    title: "Requests from the phone (originating)",
    purpose:
      "Every initial request a registered UE sends, other than REGISTER: INVITE, MESSAGE (SMS over IMS), SUBSCRIBE, OPTIONS, PUBLISH and so on. " +
      "It checks the UE is registered, replaces the identity headers with one the P-CSCF asserts, enforces the Service-Route and removes the sec-agree headers before the request goes to the S-CSCF. " +
      "The main route then adds media handling for INVITE and relays.",
    steps:
      "1. Strips `;transport=` from the R-URI; adds a Contact with the P-CSCF's own address when the request has none (needed by ims_ipsec_pcscf for the replies).\n" +
      "2. `loose_route()`.\n" +
      "3. `pcscf_is_registered(\"pcscf_location\")` fails: 403 Forbidden - You must register first with a S-CSCF.\n" +
      "4. Removes P-Asserted-Identity and P-Preferred-Identity sent by the UE.\n" +
      "5. Non-INVITE requests get a P-Charging-Vector here; an INVITE gets it at the end of the main route.\n" +
      "6. Inserts P-Asserted-Identity: the preferred identity if `pcscf_assert_identity()` accepts it, else the From URI if registered (a `tel:` From is rewritten to `sip:<number>@<domain>` for some Samsung devices), " +
      "else the default identity from the registration (`$pcscf_asserted_identity`).\n" +
      "7. `pcscf_follows_service_routes()` fails: `pcscf_force_service_routes()` replaces the Route set with the Service-Route learned at registration (the request is not rejected).\n" +
      "8. Removes `sec-agree` from Require and Proxy-Require, and removes Security-Verify: sec-agree ends at the P-CSCF.\n" +
      "9. `TRF_FUNCTION` (not defined in EasyIMS): Feature-Caps for a transit routing function.\n" +
      "10. Adds or extends P-Visited-Network-ID.\n" +
      "11. `set_dlg_profile(\"orig\")` and arms `onreply_route[MO_reply]`.",
    ims:
      "TS 24.229 §5.2.6.3 (requests initiated by the UE): identity assertion, Service-Route enforcement, removal of sec-agree option tags; §5.2.7.2 for the originating INVITE. P-Charging-Vector per TS 24.229 §5.2.6.3 and RFC 7315.",
    related: ["", "MO_reply", "NATMANAGE", "DEC_RTP"],
  },
  {
    component: "pcscf",
    kind: "onreply_route",
    name: "MO_reply",
    title: "Replies to the phone's initial requests",
    purpose:
      "Runs for every reply coming back from the core for an initial request the UE sent. It fixes the Contact so ims_ipsec_pcscf can route the reply, sends the reply into the UE's IPsec SA, " +
      "rewrites SDP through rtpengine, and requests QoS for the call (Rx to the PCRF, or N5 to the PCF).",
    steps:
      "1. A reply carrying C-Params gets its Contact rebuilt from it (an SBC feature, unused). Otherwise every reply except one to INVITE, UPDATE, SUBSCRIBE or REFER gets `Contact: <sip:$Ri:$Rp>`: " +
      "ims_ipsec_pcscf fails to forward replies without a usable Contact, but the Contact of a dialog-creating reply is the far end's remote target and is kept.\n" +
      "2. `WITH_N5`: a 4xx, 5xx or 6xx deletes the call's N5 session (`MO_N5_CALL_PCF_POLICY_AUTH_DELETE`).\n" +
      "3. `WITH_IPSEC`: when the next hop (`$nh(d)`, the UE) is in `ipsec_clients`, `ipsec_forward()` sends the reply through the UE's SA.\n" +
      "4. 1xx/2xx: `NATMANAGE` (rtpengine answer handling), then `msg_apply_changes()` so the SDP read below is the rewritten one.\n" +
      "5. 180, 183 or 200 with SDP: a retransmission of a reply still suspended by an async Rx request is dropped. The call's tags and Call-ID are kept in AVPs. " +
      "`UE_ACCESS_FROM_TREQ` and `WIFI_CALL_QOS`: a calling UE on Wi-Fi with Wi-Fi calling QoS off ends the route here (`exit`), with no Rx or N5. Then QoS:\n" +
      "   - `WITH_RX` + `WITH_N5`: a UE on NR (`UE_ACCESS_FROM_TREQ`) goes straight to `MO_N5_CALL_PCF_POLICY_AUTH`;\n" +
      "   - `WITH_RX` (LTE): once per dialog (guarded by `$dlg_var(mo_aar_dispatched)` under an htable lock) `Rx_AAR(\"MO_aar_reply\", \"orig\", \"\", -1)` sends the AA-Request and suspends the reply until `MO_aar_reply`; when it cannot be sent, N5 is tried (with `WITH_N5`) and the route exits;\n" +
      "   - `WITH_N5` only: `MO_N5_CALL_PCF_POLICY_AUTH`.",
    ims:
      "TS 24.229 §5.2.7.2 (UE-originating INVITE at the P-CSCF) and TS 29.214 §4.4.1 (initial provisioning of session information, Rx) or TS 29.514 §4.2.2 (Npcf_PolicyAuthorization_Create, N5).",
    related: ["MO", "MO_aar_reply", "MO_N5_CALL_PCF_POLICY_AUTH", "MO_N5_CALL_PCF_POLICY_AUTH_DELETE", "NATMANAGE", "UE_ACCESS_FROM_TREQ", "WIFI_CALL_QOS"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "MO_aar_reply",
    title: "Rx answer for an originating call",
    purpose:
      "`WITH_RX`. The async route named in `Rx_AAR()` from `MO_reply`: runs when the PCRF's AA-Answer arrives, with `$avp(s:aar_return_code)` 1 on success; afterwards the suspended reply continues to the UE. " +
      "On failure it logs the call's tags and then, with `WITH_N5`, falls back to N5 (`MO_N5_CALL_PCF_POLICY_AUTH`). " +
      "Without `WITH_N5` it ends the call: `dlg_get()` finds the dialog and `dlg_terminate(\"all\", \"Sorry no QoS available\")` sends BYE to both sides.",
    ims: "TS 29.214 §4.4.1. An NR UE has no Gx session, so the PCRF answers with an error (for example Experimental-Result-Code 5065, IP-CAN session not available); that is why N5 is the fallback.",
    related: ["MO_reply", "MO_N5_CALL_PCF_POLICY_AUTH"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "MO_indialog",
    title: "In-dialog requests from the phone",
    purpose:
      "Called from `WITHINDLG` for requests in a dialog the UE started (Record-Route user `mo`) or requests the UE sends in its dialogs. " +
      "`WITH_N5`: a BYE or CANCEL deletes the call's N5 session. Sets `FLT_MOBILE_ORIG`, arms `MO_indialog_reply`, adds rport for a request that came straight from the UE (one Via), " +
      "and with `WITH_IPSEC` calls `ipsec_forward()` when the next hop is an IPsec client (a request towards another UE served by this P-CSCF). " +
      "Last, `route(UE_SEND_SOCKET)` un-forces the send socket of a request towards a UE without IPsec.",
    related: ["WITHINDLG", "MO_indialog_reply", "MO_N5_CALL_PCF_POLICY_AUTH_DELETE", "UE_SEND_SOCKET"],
  },
  {
    component: "pcscf",
    kind: "onreply_route",
    name: "MO_indialog_reply",
    title: "Replies to the phone's in-dialog requests",
    purpose:
      "Replies to re-INVITE, UPDATE, PRACK, BYE and other in-dialog requests from the UE. It forwards them into the UE's SA, updates rtpengine and refreshes QoS when the media change (hold, resume, codec change).",
    steps:
      "1. `WITH_N5`: only replies that end the dialog (404, 408, 410, 416, 481, 482, 483, 484, 485, 502, 604 per RFC 5057) delete the N5 session; other errors (491 glare, 488) leave the call up.\n" +
      "2. `WITH_IPSEC`: `ipsec_forward()` when the next hop is an IPsec client.\n" +
      "3. 1xx/2xx: a retransmitted SDP reply still suspended by Rx is dropped (`t_is_retr_async_reply()`), then `NATMANAGE` and `msg_apply_changes()`.\n" +
      "4. 180/183/200 with SDP (not PRACK), or any UPDATE reply: QoS as in `MO_reply` (a UE on Wi-Fi with Wi-Fi calling QoS off exits first, `WIFI_CALL_QOS`), with `Rx_AAR(\"MO_indialog_aar_reply\", ...)` for LTE and `MO_N5_CALL_PCF_POLICY_AUTH` for NR or N5 only (it PATCHes the existing app session).",
    ims: "TS 29.214 §4.4.2 (modification of session information) or TS 29.514 §4.2.3 (Npcf_PolicyAuthorization_Update).",
    related: ["MO_indialog", "MO_indialog_aar_reply", "MO_N5_CALL_PCF_POLICY_AUTH", "NATMANAGE", "UE_ACCESS_FROM_TREQ", "WIFI_CALL_QOS"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "MO_indialog_aar_reply",
    title: "Rx answer for an originating in-dialog update",
    purpose:
      "`WITH_RX`. Async route of the in-dialog `Rx_AAR()`. Success: nothing to do. Failure: with `WITH_N5` falls back to `MO_N5_CALL_PCF_POLICY_AUTH` (an NR UE's Rx request always fails); " +
      "without it, terminates the dialog with `dlg_terminate(\"all\", \"Sorry no QoS available\")`.",
    related: ["MO_indialog_reply", "MO_N5_CALL_PCF_POLICY_AUTH"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "MO_N5_CALL_PCF_POLICY_AUTH",
    title: "N5 QoS for an originating call (PCF)",
    purpose:
      "`WITH_N5`. Asks the PCF, through the SCP, for a voice (and video) QoS flow for the calling UE, from the SDP offer and answer of a reply. " +
      "Called from `MO_reply`, `MO_indialog_reply` and the Rx fallback routes. Requests go with `http_client_request_v2pk()` (HTTP/2 without TLS) and are blocking. " +
      "A failed authorization is counted (`n5_auth_failed`) and logged; the call goes on without a dedicated flow.",
    steps:
      "1. Only on replies. At most once per Call-ID and CSeq (htable `n5_auth_dedup`, key `mo::<Call-ID>`): a reply that crosses the P-CSCF twice (both UEs on this P-CSCF) must not PATCH over a correct rule; a new CSeq (re-INVITE, UPDATE) still gets its own update.\n" +
      "2. UE IP = host of the Contact of the transaction's request; an existing app session id is looked up in `mo_call_id_to_call_app_session_and_ue_ip_map`.\n" +
      "3. Parses the request SDP (`$T_req($sdp(body))`) and the reply SDP: audio and video RTP ports, RTCP ports (`a=rtcp` or RTP + 1), `b=AS` bandwidth, connection addresses.\n" +
      "4. Builds media component 1 (AUDIO; sub-components for RTP and RTCP with `permit out/in 17` flow descriptions between the UE and the far media address, bandwidth from `b=AS`, `qosReference` from the N5 QoS reference setting), " +
      "and component 2 (VIDEO) when both sides have video. The dialog profiles decide the direction of the flow descriptions.\n" +
      "5. Builds ascReqData: afAppId = MMTel ICSI, dnn `ims`, notifUri on the P-CSCF, sponStatus SPONSOR_DISABLED, gpsi `msisdn-<From user>`, suppFeat `12`, ueIpv4; normalised with `jansson_append()`.\n" +
      "6. With an existing session: PATCH `.../app-sessions/{id}` (merge-patch); otherwise POST `.../app-sessions`. A failed PATCH clears the mapping and retries as a POST.\n" +
      "7. 200/201: on a POST the id from the Location header is stored with the UE IP and the dialog's From and To tags (`<id>;<UE IP>;<From tag>;<To tag>`), so a PCF notification can find and end the call; a missing Location is logged (the session then ends only with the PDU session). Other codes: `n5_auth_failed` + error log.",
    ims:
      "TS 29.514 §4.2.2 (Create) and §4.2.3 (Update) of Npcf_PolicyAuthorization; the PCF turns the media components into a 5QI 1 (voice) PCC rule towards the SMF.",
    related: ["MO_reply", "MO_indialog_reply", "MO_aar_reply", "MO_indialog_aar_reply", "MO_N5_CALL_PCF_POLICY_AUTH_DELETE", "N5_TRACE_REQ", "N5_TRACE_RSP"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "MO_N5_CALL_PCF_POLICY_AUTH_DELETE",
    title: "End an originating call's N5 session",
    purpose:
      "`WITH_N5`. Called on BYE or CANCEL (`MO_indialog`), on an error reply to the initial INVITE (`MO_reply`) and on dialog-ending in-dialog errors (`MO_indialog_reply`). " +
      "Looks up the app session id for the Call-ID, removes the mapping and sends `POST .../app-sessions/{id}/delete` through the SCP. " +
      "200/204 = terminated, 404 = already gone, 405 = the request was sent as an HTTP DELETE by mistake (logged as a regression); other codes are logged.",
    ims: "TS 29.514 §4.2.4.2: AF application session context termination; the PCF removes the voice PCC rule.",
    related: ["MO_reply", "MO_indialog", "MO_indialog_reply", "MO_N5_CALL_PCF_POLICY_AUTH"],
  },

  // ------------------------------------------------------------------
  // route/mt.cfg: terminating (towards the UE)
  // ------------------------------------------------------------------
  {
    component: "pcscf",
    kind: "route",
    name: "MT",
    title: "Requests to the phone (terminating)",
    purpose:
      "Initial requests from the S-CSCF towards a UE registered here (the main route found `term` in the Route header): incoming calls, MESSAGE, NOTIFY and others. " +
      "The main route has already restored the UE's address and run `NATMANAGE`; this route adjusts the INVITE for the UE and sends it into the UE's IPsec SA.",
    steps:
      "1. `set_dlg_profile(\"term\")`.\n" +
      "2. INVITE with SDP: removes the QoS precondition attributes `a=curr:qos`, `a=des:qos` and `a=conf:qos` with `sdp_remove_line_by_prefix()`.\n" +
      "3. INVITE: removes the `precondition` option tag from Require and Supported, so the UE does not wait for resource reservation signalling before alerting.\n" +
      "4. `WITH_IPSEC`: when the next hop is an IPsec client, `ipsec_forward(\"pcscf_location\", IPSEC_FORWARD_FLAGS)`. " +
      "Earlier scripts OR-ed in a bit 1024 meant to add Security-Verify to the INVITE; no ims_ipsec_pcscf implements it, and in sec-agree Security-Verify only goes from the UE to the P-CSCF, so it was removed.\n" +
      "5. `route(UE_SEND_SOCKET)`: a UE without IPsec gets no forced send socket, so a TCP connection to it leaves from an ephemeral port.\n" +
      "6. Arms `onreply_route[MT_reply]`.",
    ims: "TS 24.229 §5.2.6.4 (requests terminated by the UE) and §5.2.7.3 (UE-terminating INVITE).",
    related: ["", "MT_reply", "NATMANAGE", "ENC_RTP", "UE_SEND_SOCKET"],
  },
  {
    component: "pcscf",
    kind: "onreply_route",
    name: "MT_reply",
    title: "Replies from the phone to terminating requests",
    purpose:
      "Replies the called UE sends back for an initial request. It records the UE's media ports, updates rtpengine and requests QoS for the called UE.",
    steps:
      "1. Adds C-Params with the Contact's parameters (used only with an SBC).\n" +
      "2. `WITH_N5`: a 4xx, 5xx or 6xx deletes the call's N5 session (`MT_N5_CALL_PCF_POLICY_AUTH_DELETE`).\n" +
      "3. 1xx/2xx with SDP: saves the UE's own audio and video ports in `$dlg_var(mt_callee_*_rtp_port)` before rtpengine rewrites the SDP (the N5 flow descriptions need them), then `NATMANAGE`.\n" +
      "4. 180/183/200 with SDP: drops a retransmission still suspended by Rx, keeps tags and Call-ID in AVPs; `UE_ACCESS_FROM_MSG` and `WIFI_CALL_QOS`: a called UE on Wi-Fi with Wi-Fi calling QoS off ends the route here (`exit`), with no Rx or N5. Then QoS:\n" +
      "   - `WITH_RX` + `WITH_N5`: a UE on NR (`UE_ACCESS_FROM_MSG`) goes to `MT_N5_CALL_PCF_POLICY_AUTH`;\n" +
      "   - `WITH_RX` (LTE): once per dialog (`$dlg_var(mt_aar_dispatched)`), `Rx_AAR(\"MT_aar_reply\", \"term\", \"\", -1)`; skipped for the IMS test-number bot (Contact port 15100–15149), which has no Gx session; when the AAR cannot be sent, N5 is tried;\n" +
      "   - `WITH_N5` only: `MT_N5_CALL_PCF_POLICY_AUTH`.",
    ims: "TS 24.229 §5.2.7.3; TS 29.214 §4.4.1 (Rx) or TS 29.514 §4.2.2 (N5).",
    related: ["MT", "MT_aar_reply", "MT_N5_CALL_PCF_POLICY_AUTH", "MT_N5_CALL_PCF_POLICY_AUTH_DELETE", "NATMANAGE", "UE_ACCESS_FROM_MSG", "WIFI_CALL_QOS"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "MT_aar_reply",
    title: "Rx answer for a terminating call",
    purpose:
      "`WITH_RX`. Async route of the `Rx_AAR()` in `MT_reply`. Success: nothing more. Failure with `WITH_N5`: sets `$avp(n5_async_entry)` (so the N5 route skips a `msg_apply_changes()` that corrupts memory on the restored async message) " +
      "and falls back to `MT_N5_CALL_PCF_POLICY_AUTH`. Failure without N5: `dlg_terminate(\"all\", \"Sorry no QoS available\")` ends the call.",
    related: ["MT_reply", "MT_N5_CALL_PCF_POLICY_AUTH"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "MT_indialog",
    title: "In-dialog requests to the phone",
    purpose:
      "Called from `WITHINDLG` when the Route user is `mt`: requests from the far end towards the UE in a dialog it receives. " +
      "`WITH_N5`: BYE or CANCEL deletes the call's N5 session. Arms `MT_indialog_reply`, adds rport for a request that came straight from a UE, and with `WITH_IPSEC` sends the request into the UE's SA with `ipsec_forward()` " +
      "and, for a UE without IPsec, `route(UE_SEND_SOCKET)` un-forces the send socket.",
    related: ["WITHINDLG", "MT_indialog_reply", "MT_N5_CALL_PCF_POLICY_AUTH_DELETE", "UE_SEND_SOCKET"],
  },
  {
    component: "pcscf",
    kind: "onreply_route",
    name: "MT_indialog_reply",
    title: "Replies from the phone to in-dialog requests",
    purpose:
      "Replies the UE sends to in-dialog requests (re-INVITE, UPDATE, PRACK, BYE). Mirrors `MO_indialog_reply` for the terminating side.",
    steps:
      "1. `WITH_N5`: dialog-ending errors (RFC 5057 list) delete the N5 session.\n" +
      "2. `WITH_IPSEC`: `ipsec_forward()` when the next hop is an IPsec client.\n" +
      "3. 1xx/2xx: drops a retransmission still suspended by Rx, saves the UE's media ports in dialog variables, `NATMANAGE`.\n" +
      "4. 180/183/200 with SDP (not PRACK) or an UPDATE reply: a UE on Wi-Fi with Wi-Fi calling QoS off exits first (`WIFI_CALL_QOS`); otherwise QoS update, Rx `MT_indialog_aar_reply` for LTE (not for the test-number bot), N5 for NR or N5 only.",
    related: ["MT_indialog", "MT_indialog_aar_reply", "MT_N5_CALL_PCF_POLICY_AUTH", "NATMANAGE", "UE_ACCESS_FROM_MSG", "WIFI_CALL_QOS"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "MT_indialog_aar_reply",
    title: "Rx answer for a terminating in-dialog update",
    purpose:
      "`WITH_RX`. Async route of the in-dialog `Rx_AAR()` on the terminating side. Failure: N5 fallback with `WITH_N5`, otherwise `dlg_terminate(\"all\", \"Sorry no QoS available\")`.",
    related: ["MT_indialog_reply", "MT_N5_CALL_PCF_POLICY_AUTH"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "MT_N5_CALL_PCF_POLICY_AUTH",
    title: "N5 QoS for a terminating call (PCF)",
    purpose:
      "`WITH_N5`. The terminating counterpart of `MO_N5_CALL_PCF_POLICY_AUTH`: requests a voice (and video) QoS flow for the called UE from the PCF through the SCP, with the same dedup (`n5_auth_dedup`, key `mt::<Call-ID>`), " +
      "the same POST/PATCH life cycle and the map `mt_call_id_to_call_app_session_and_ue_ip_map`.",
    steps:
      "1. Only on replies; once per Call-ID and CSeq.\n" +
      "2. Unless entered from the async Rx callback (`$avp(n5_async_entry)`), `msg_apply_changes()` so the SDP read is rtpengine's rewritten one.\n" +
      "3. UE IP = host of the reply's Contact (the UE sent the reply).\n" +
      "4. Parses request and reply SDP; the UE's own ports come from `$dlg_var(mt_callee_audio_rtp_port)` / `mt_callee_video_rtp_port`, saved before rtpengine rewrote the reply.\n" +
      "5. Builds the AUDIO (and VIDEO) media components and ascReqData as on the MO side, then POST or PATCH, retrying a failed PATCH as POST.\n" +
      "6. Stores the new session id from Location with the UE IP and the dialog tags; failures are counted in `n5_auth_failed` and the call continues without a dedicated flow.",
    ims: "TS 29.514 §4.2.2 / §4.2.3.",
    related: ["MT_reply", "MT_indialog_reply", "MT_aar_reply", "MT_indialog_aar_reply", "MT_N5_CALL_PCF_POLICY_AUTH_DELETE", "N5_TRACE_REQ", "N5_TRACE_RSP"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "MT_N5_CALL_PCF_POLICY_AUTH_DELETE",
    title: "End a terminating call's N5 session",
    purpose:
      "`WITH_N5`. Called on BYE or CANCEL (`MT_indialog`), on error replies (`MT_reply`) and dialog-ending in-dialog errors (`MT_indialog_reply`). " +
      "Looks up and removes the mapping for the Call-ID and sends `POST .../app-sessions/{id}/delete`; 200/204 terminated, 404 already gone, 405 logged as a regression.",
    ims: "TS 29.514 §4.2.4.2.",
    related: ["MT_reply", "MT_indialog", "MT_indialog_reply", "MT_N5_CALL_PCF_POLICY_AUTH"],
  },

  // ------------------------------------------------------------------
  // route/rtp.cfg: media (rtpengine as IMS-AGW)
  // ------------------------------------------------------------------
  {
    component: "pcscf",
    kind: "route",
    name: "ENC_SRTP",
    title: "Media flags: towards a TLS UE (SRTP)",
    purpose:
      "Chosen by the main route for an MT request whose destination protocol is TLS. Adds `;rm=1` to the P-CSCF's Record-Route (the dialog is media-relayed) and sets the rtpengine flags: " +
      "offer to the UE as SRTP with ICE forced, answer back to the core as plain RTP without ICE. EasyIMS has no TLS listener (`WITH_TLS` is not defined), so this is not reached.",
    related: ["", "DEC_SRTP", "NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "DEC_SRTP",
    title: "Media flags: from a TLS UE (SRTP)",
    purpose:
      "The originating counterpart of `ENC_SRTP` (`;rm=2`): the offer from the UE becomes plain RTP towards the core, the answer to the UE becomes SRTP with ICE. Not reached in EasyIMS (no TLS listener).",
    related: ["", "ENC_SRTP", "NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "ENC_WS_RTP",
    title: "Media flags: towards a WebSocket UE",
    purpose:
      "For an MT request towards a WebSocket client (`;rm=3`): RTP/AVPF with ICE towards the client, plain RTP towards the core. EasyIMS defines no WebSocket listener (`WITH_WEBSOCKET`), so this is not reached.",
    related: ["", "DEC_WS_RTP", "NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "DEC_WS_RTP",
    title: "Media flags: from a WebSocket UE",
    purpose: "Originating counterpart of `ENC_WS_RTP` (`;rm=4`). Not reached in EasyIMS (no WebSocket listener).",
    related: ["", "ENC_WS_RTP", "NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "ENC_WSS_RTP",
    title: "Media flags: towards a secure WebSocket UE (WebRTC)",
    purpose:
      "For an MT request towards a WSS client (`;rm=5`): SRTP/AVPF with DTLS (passive) and ICE towards the client, plain RTP towards the core. Not reached in EasyIMS (no WebSocket listener).",
    related: ["", "DEC_WSS_RTP", "NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "DEC_WSS_RTP",
    title: "Media flags: from a secure WebSocket UE (WebRTC)",
    purpose: "Originating counterpart of `ENC_WSS_RTP` (`;rm=6`). Not reached in EasyIMS (no WebSocket listener).",
    related: ["", "ENC_WSS_RTP", "NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "ENC_RTP",
    title: "Media flags: towards a UE over UDP/TCP",
    purpose:
      "The case EasyIMS uses for every terminating INVITE. Adds `;rm=7` to the Record-Route and stores the rtpengine flags in AVPs: " +
      "the offer to the UE with `replace-origin replace-session-connection ICE=force RTP/AVP`, the answer towards the core with `ICE=remove`. " +
      "`NATMANAGE` passes these flags to `rtpengine_manage()` and changes `ICE=force` to `ICE=remove` for a call from a real UE.",
    related: ["", "DEC_RTP", "NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "DEC_RTP",
    title: "Media flags: from a UE over UDP/TCP",
    purpose:
      "The case EasyIMS uses for every originating INVITE. Adds `;rm=8` to the Record-Route; offer flags towards the core remove ICE, answer flags towards the UE force ICE, both RTP/AVP with origin and connection addresses replaced by rtpengine's.",
    related: ["", "ENC_RTP", "NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "failure_route",
    name: "NATMANAGE",
    title: "Release media on a failed call",
    purpose:
      "Armed by `route[NATMANAGE]` when no other failure route is set. When the INVITE transaction fails, it calls `route(NATMANAGE)`, which sees `t_is_failure_route()` and calls `rtpengine_manage()` to delete the call's rtpengine session. " +
      "Without it, failed calls left their media relays allocated.",
    related: ["NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "NATMANAGE",
    title: "Media relay through rtpengine (IMS-AGW)",
    purpose:
      "Called for initial INVITEs (MO and MT), in-dialog requests and 1xx/2xx replies. It decides whether this message is an offer or an answer for rtpengine and on which leg, calls `rtpengine_manage()` with the flags set by the `ENC_*` / `DEC_*` routes, " +
      "adds the Contact alias for NAT where needed and arms the reply and failure routes. rtpengine is the P-CSCF's IMS-AGW (ADR 0006): every call's media is anchored there (`FORCE_RTPRELAY`).",
    steps:
      "1. Logs the message, direction and flags.\n" +
      "2. In-dialog messages (request with To tag, or reply whose request had one): stop unless the Record-Route carries `rm=` or `FLT_RTP` is set; add the Contact alias once (`ADD_CONTACT_ALIAS_ONCE`) on the leg that faces the UE, decided by the `caller`/`callee` dialog profiles and `FLT_MOBILE_ORIG`.\n" +
      "3. Initial MT replies: add the Contact alias once.\n" +
      "4. rtpengine set 1, with `extra_id` `mo` or `mt`.\n" +
      "5. Arms `onreply_route[NAT_REPLY]` and `failure_route[NATMANAGE]` when no other routes are armed.\n" +
      "6. BYE or a failure route: `rtpengine_manage()` deletes the session; return.\n" +
      "7. Sets `FLT_RTP`; no SDP: return. `REMOVE_BITALIGNED` only with `REMOVE_BITALIGNED_AMR` (not defined).\n" +
      "8. Initial offer with `a=inactive`: changes it to `a=sendrecv` with the SDP iterator.\n" +
      "9. In-dialog: `rtpengine_manage()` on the leg that matches the dialog profiles and direction.\n" +
      "10. Initial dialog, MO INVITE: `set_dlg_profile(\"caller\", $fU)`; for a real UE (not the test-number bot on Contact ports 15100–15149) removes `a=des:qos`/`a=curr:qos` and switches the offer to `ICE=remove`; " +
      "then one offer per dialog (`$dlg_var(offer_registered)` under the `rtp_manage_lock` htable lock) with `rtpengine_manage(offer flags)`.\n" +
      "11. Initial dialog, MT reply: `set_dlg_profile(\"callee\", $tU)`; for a real UE caller removes the QoS preconditions and the `timer` option tag; one answer per dialog (`answer_registered`) with `rtpengine_manage(answer flags)`.\n" +
      "12. Answers from a non-UE far end (the Asterisk PSTN gateway or an AS, no `g.3gpp` in Contact): on the MO side every new CSeq/status reply with SDP is passed to rtpengine as an answer (`ast_mo_answer_done`), and the dialog joins the `as` profile under `$fU` (answered by an application server, here the PSTN gateway), which the N5 direction checks in mo.cfg test; an MT request from such an end is passed as an offer. " +
      "EasyIMS change: the `as` profile was declared and tested but never set, so those `!is_in_profile(\"as\")` tests were always true.",
    ims: "The IMS-AGW under P-CSCF control (TS 23.334); EasyIMS drives rtpengine directly instead of over Iq/H.248.",
    related: ["", "MO_reply", "MT_reply", "WITHINDLG", "NAT_REPLY", "ADD_CONTACT_ALIAS_ONCE", "REMOVE_BITALIGNED", "ENC_RTP", "DEC_RTP"],
  },
  {
    component: "pcscf",
    kind: "onreply_route",
    name: "NAT_REPLY",
    title: "Media handling for replies",
    purpose:
      "Armed by `NATMANAGE` when no other reply route is set (for example on requests whose routes did not arm one). For 1xx and 2xx replies it runs `NATMANAGE` so the SDP answer goes through rtpengine.",
    related: ["NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "RTPE_VIDEO_FLAGS",
    title: "Refuse video in the rtpengine flags (when video is blocked)",
    purpose:
      "With `VIDEO_BLOCK` (IMS setup, Services, Video calls, Allow video calls off) adds `sdp-media-remove=video` to the rtpengine offer and answer flags, once, so rtpengine takes the video stream out of the SDP (the m-line stays with port 0) and the call goes on as audio only. Without `VIDEO_BLOCK` it changes nothing.",
    related: ["NATMANAGE", "RTPE_INDIALOG"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "RTPE_INDIALOG",
    title: "rtpengine for in-dialog messages (re-INVITE, UPDATE)",
    purpose:
      "Calls `rtpengine_manage()` with no flags, as before; with `VIDEO_BLOCK` it passes `sdp-media-remove=video`, so a re-INVITE cannot add video while video is blocked.",
    related: ["NATMANAGE", "RTPE_VIDEO_FLAGS"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "REMOVE_BITALIGNED",
    title: "Remove AMR payload types with mode-change-capability (inactive)",
    purpose:
      "Walks the payload types of the SDP `m=` line and collects those whose `a=fmtp` line starts with `mode-change-capability`, then removes them with `sdp_remove_codecs_by_id(..., \"audio\")` and applies the change. " +
      "Called from `NATMANAGE` only with `REMOVE_BITALIGNED_AMR`, which EasyIMS does not define.",
    related: ["NATMANAGE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "ADD_CONTACT_ALIAS_ONCE",
    title: "Add the NAT alias to Contact, at most once",
    purpose:
      "Wraps nathelper's `add_contact_alias()`, which appends `;alias=ip~port~proto` (the address the message really came from) to the Contact every time it is called. " +
      "With both UEs of a call on this P-CSCF, a reply crosses `NATMANAGE` more than once, and a second alias (pointing at the I-CSCF) made later in-dialog requests go to the I-CSCF and fail with 477. " +
      "This route does nothing when there is no Contact or it already carries `alias=`; the first alias, written on the UE-facing leg, is the correct one.",
    related: ["NATMANAGE", "WITHINDLG_STALE_ROUTE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ACCESS_FACT",
    title: "One fact about a UE's access: the newer one wins",
    purpose: "Takes one fact about a UE's access, from its own P-Access-Network-Info (`sip`, route UE_ON_NR) or from the packet core (`rx`, `n5`, route UE_ACCESS_POLICY), and keeps the newer: a report newer than the last header replaces its access; a fresh header replaces an older report (a UE that moved names its new access in its next request, IR.51 2.2.1, IR.92). In: `$var(uaf_ip)`, `$var(uaf_acc)` (0 LTE, 1 NR, 2 Wi-Fi, -1 none named), `$var(uaf_src)`, `$var(uaf_at)`, `$var(uaf_why)`; for a report also `$var(uaf_pipcan)`, `$var(uaf_prat)`, `$var(uaf_pangw)`, `$var(uaf_puli)`. Out: `$var(uaf_applied)`.",
    steps: "1. `UE_ACCESS_REC_SPLIT`: when the UE's record holds a fact newer than this one (`$var(ur_conf)` > `$var(uaf_at)`), the fact is dropped (DEBUG log).\n2. An access named: when `ue_access` held another, the change is logged at NOTICE with its source; without `WITH_WIFI_QOS`, a UE leaving Wi-Fi also gets a QoS note: a call it has up stays on the default bearer until the UE updates it (re-INVITE or UPDATE), whose answer requests the voice bearer. `ue_access` takes the access; `$shv(ue_acc_dirty)` = 1.\n3. With a record: the access, its source and confirmation time (and the change time when it changed); a header's time in field 9; a report's source and time in fields 10 and 11, its access and AVPs in fields 12 to 16: a report that names the access replaces them, one that names none (a location report) from the same source keeps the last access, IP-CAN type, RAT type and gateway and adds what it carries. `UE_ACCESS_REC_JOIN` writes it.",
    ims: "TS 24.229 7.2A.4 (P-Access-Network-Info), TS 29.214 4.4.6.4 and TS 29.514 4.2.5.8 (the policy side's access reports).",
    related: ["UE_ON_NR", "UE_ACCESS_POLICY", "UE_ACCESS_REC_SPLIT", "UE_ACCESS_REC_JOIN"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ACCESS_REC_SPLIT",
    title: "Read a UE's access record",
    purpose: "Reads the `ue_acc` record of `$var(ur_ip)` into `$var(ur_acc)` ... `$var(ur_pani)` with `{s.select,N,|}`, one variable per field (see htable ue_acc). Out: `$var(ur_have)` 1 when there is a record in the current layout (first field `2`), else 0.",
    related: ["UE_ACCESS_REC_JOIN", "UE_ACCESS_FACT", "UE_ACCESS_RECORD"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ACCESS_REC_JOIN",
    title: "Write a UE's access record",
    purpose: "Joins `$var(ur_*)` back into the `ue_acc` record of `$var(ur_ip)` (nineteen `|`-separated fields), sets its expiry with `$shtex` to the registration's (`$var(ur_exp)` minus now, at least 60 s) and marks the tables changed (`$shv(ue_acc_dirty)`).",
    related: ["UE_ACCESS_REC_SPLIT", "UE_ACC_SAVE"],
  },
  {
    component: "pcscf",
    kind: "event_route",
    name: "pcscf:contact-removed",
    title: "A contact stopped being registered",
    purpose: "Run by ims_usrloc_pcscf (EasyIMS patch 0029) once for each contact that stops being registered, whatever the path: deleted (a de-registration, a reg-event NOTIFY that ended or rejected it, IPsec clean-up), expired, or marked not registered and kept a little longer (`pcscf_unregister` after failed keepalives or an ended N5 registration session, the end of its Rx session by ASR or by STR after a lost signalling bearer, a de-registration with delete_delay). `$xavp(ulpc)` describes it. It runs in the process that removed the contact, with the contact's usrloc slot locked and possibly inside another route, so it uses no usrloc function and only its own variables. It hands the UE address (IPv6 brackets removed), the contact and the reason to `UE_ACCESS_FORGET`. The module looks it up as `ims_usrloc_pcscf:contact-removed` or `pcscf:contact-removed`: Kamailio's config parser takes no `_` before the `:` of an event_route name (it would read the first as the second), so the config uses the short one.",
    ims: "The P-CSCF's registration state follows TS 24.229 5.2.2 and 5.2.5 (network-initiated de-registration, the reg event) and TS 29.214 4.4.6.3 / 4.4.6.6 (an Rx signalling session that ends takes the registration with it).",
    related: ["UE_ACCESS_FORGET"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ACCESS_FORGET",
    title: "Forget a UE's access with its registration",
    purpose: "Removes the access of UE address `$var(uf_ip)` (`ue_acc` and `ue_access`) when its last registered or registering contact went, in the same step: the GUI's badges and counts drop at once. Another contact from that address still registered or registering (the UE registered again from a new port) keeps it: the module counts those in memory, in every process alike.",
    steps: "1. No entry for the address in either table: return.\n2. Another contact from the address still registered or registering (`$var(uf_left)`, from `$xavp(ulpc=>others)`, counted by ims_usrloc_pcscf in memory): INFO log, the access stays.\n3. None: `sht_rm` both entries, `$shv(ue_acc_dirty)` = 1, NOTICE \"IMS: UE ... is no longer registered (contact ... <reason>): its access record is removed\".",
    related: ["pcscf:contact-removed", "UE_ACC_SAVE"],
  },
  {
    component: "pcscf",
    kind: "event_route",
    name: "qos:access-change",
    title: "The PCRF reports the UE's access (Rx RAR)",
    purpose: "`WITH_RX`. Run by ims_qos (EasyIMS patch 0030) after it answered a RAR that carries access information: Specific-Action IP-CAN_CHANGE (which the registration's Rx session subscribes to) with IP-CAN-Type, RAT-Type, AN-Trusted and AN-GW-Address, or ACCESS_NETWORK_INFO_REPORT with 3GPP-User-Location-Info. `$xavp(rxac)` holds them. Runs in the cdp worker that got the RAR. The module looks it up as `ims_qos:access-change` or `qos:access-change`: Kamailio's config parser takes no `_` before the `:` of an event_route name, so the config uses the short one.",
    steps: "1. The access from the RAT-Type (TS 29.212 5.3.31): under 1000 (WLAN, VIRTUAL, TRUSTED-N3GA, WIRELINE) and from 2000 (3GPP2) Wi-Fi; NR 1006, NR-U 1008, NR on satellite 1035 to 1038, NR-REDCAP 1039, NR-EREDCAP 1040 NR; the other 3GPP RATs LTE.\n2. Without a RAT-Type, from the IP-CAN-Type (5.3.27): 3GPP-GPRS 0 and 3GPP-EPS 5 LTE, 3GPP-5GS 8 NR, the others (DOCSIS, xDSL, WiMAX, 3GPP2, Non-3GPP-EPS, FBA, Non-3GPP-5GS) Wi-Fi; with neither, none (-1).\n3. `UE_ACCESS_POLICY` with source `rx`.",
    ims: "TS 29.214 4.4.6.4 (IP-CAN type change notification), 4.4.6.7 (access network information reporting), 5.6.3 (RAR). Open5GS's PCRF sends no RAR at all (only an ASR when the Gx session ends): with it this route never runs and the access comes from SIP.",
    related: ["UE_ACCESS_POLICY"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ACCESS_POLICY",
    title: "A packet core report about a UE's access",
    purpose: "Takes a report from the packet core (`$var(pa_src)` `rx` or `n5`, `$var(pa_ip)`, `$var(pa_acc)`, `$var(pa_ipcan)`, `$var(pa_rat)`, `$var(pa_angw)`, `$var(pa_uli)`, `$var(pa_why)`) as a fact dated now, newer than any header before it, and hands it to `UE_ACCESS_FACT` (any `|` in the AVPs becomes `/`). Logs the report at INFO, and a second line when it names no access (its AVPs are still recorded).",
    related: ["qos:access-change", "N5_ACCESS_FACT", "UE_ACCESS_FACT"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_ACCESS_FACT",
    title: "The PCF reports the UE's access (N5 ACCESS_TYPE_CHANGE)",
    purpose: "`WITH_N5`. Maps an ACCESS_TYPE_CHANGE notification to an access (TS 29.571 AccessType, RatType): `NON_3GPP_ACCESS` or a non-3GPP ratType (WLAN, VIRTUAL, TRUSTED_N3GA, TRUSTED_WLAN, WIRELINE...) is Wi-Fi; `NR` and the `NR_...` types NR; another 3GPP ratType (EUTRA, LTE-M, NBIOT...) LTE; `3GPP_ACCESS` without a ratType NR (N5 serves the UEs on 5G). Then `UE_ACCESS_POLICY` with source `n5`, the accessType, ratType and anGwAddr.",
    ims: "TS 29.514 4.2.5.8 (access type change), 5.6.2.9 (EventsNotification). Open5GS's PCF sends no EventsNotification (it has no non-3GPP 5G access): with it this route never runs.",
    related: ["N5_EVENT", "UE_ACCESS_POLICY"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ACC_SAVE",
    title: "Save the access tables",
    purpose: "Run by the rtimer `UE_ACC_SAVE` every 15 s in its own process. On its first run since start it runs `UE_ACCESS_RECONCILE`. Then, when `$shv(ue_acc_dirty)` is 1, clears it and stores `ue_acc` and `ue_access` with the `htable.store` RPC (`jsonrpc_exec`), which replaces each table's rows with its live entries and their expiry; a failed store sets the mark again and is retried on the next run (WARNING).",
    related: ["UE_ACCESS_RECONCILE", "UE_ACCESS_FACT", "UE_ACCESS_FORGET"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "UE_ACCESS_RECONCILE",
    title: "Drop stale access entries after a restart",
    purpose: "Once per start, before the first save: the access entries htable loaded from the database whose UE address has no registered or registering contact in `pcscf_location` (it de-registered or expired while the P-CSCF was down) are removed, so no stale access survives a restart.",
    steps: "1. `sht_reset` the scratch tables; query the registered addresses (a failed query logs a WARNING and changes nothing; no row means none is registered).\n2. Each address goes into `ue_acc_reg`.\n3. Walk `ue_acc`: a key not in `ue_acc_reg` whose record was registered before this run started goes into `ue_acc_stale`. Walk `ue_access`: a key not in `ue_acc_reg` goes too.\n4. Walk `ue_acc_stale` and remove each key from both tables; count them.\n5. Empty the scratch tables, mark the tables changed when something went, INFO log with the count.",
    related: ["UE_ACC_SAVE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_REG_UNREGISTER",
    title: "De-register the UEs whose N5 registration session ended",
    purpose: "`WITH_N5_REG`. Called by `N5_REAPER` (rtimer, own process, every 10 s). Takes up to 20 entries of `n5_unreg`, one per pass (open iterator, read one, close it), removes each and calls `N5_REG_UNREGISTER_UE`.",
    related: ["N5_REAPER", "N5_SESSION_GONE", "N5_REG_UNREGISTER_UE"],
  },
  {
    component: "pcscf",
    kind: "route",
    name: "N5_REG_UNREGISTER_UE",
    title: "De-register one UE's contacts",
    purpose: "`WITH_N5_REG`. For `$var(nu_ip)`: when its access record says it registered again after the PCF's notification, nothing is done (INFO). Otherwise its registered contacts are read from `pcscf_location` and each is de-registered with `pcscf_unregister` (found by its received address and port), which marks it not registered and so removes its access record (event_route[pcscf:contact-removed]); the UE registers again once it is back.",
    ims: "TS 29.514 4.2.5.3 (the PCF ends the application session) and 4.2.5.10 (signalling path lost); the Rx equivalent is the ASR of TS 29.214 4.4.6.3, after which ims_qos de-registers the contact.",
    related: ["N5_REG_UNREGISTER", "pcscf:contact-removed"],
  },
];
