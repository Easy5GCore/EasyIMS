// P-CSCF named things outside the N5 code: flags, script variables, htables,
// iterators, SQL, profiles, statistics, SDP prefixes and regular expressions.
import type { NameDoc } from "./types.ts";

const SETUP = "IMS setup";
const IPSEC = SETUP + " → Addresses → IPsec (3GPP TS 33.203) switch (site `pcscf.ipsec`, on by default)";
const NATPING =
  SETUP + " → Services → Registration → Keepalive pings (site `pcscf.nat_ping_mode`: off, auto or all; auto by default)";
const REG_EXPIRES = SETUP + " → Services → Registration → Maximum registration time (s) (site `pcscf.registration_expires`, default 7200)";
const RX = SETUP + " → Packet core → Rx to the PCRF (4G) switch (site `rx.enabled`, on by default)";

const BOT_PORTS =
  "the IMS Test Number bot's Contact port range 15100–15149 (a plain SIP UAS that runs the full precondition exchange itself and has no bearer of its own)";

export const pcscfNames: NameDoc[] = [
  /* ---------------------------------------------------------------- */
  /* Message flags                                                     */
  /* ---------------------------------------------------------------- */
  {
    type: "flag",
    name: "FLT_MOBILE_ORIG",
    component: "pcscf",
    summary:
      "Message flag 1: the transaction was started by the UE (mobile-originating), so this P-CSCF serves the caller's side.",
    phrase: ["the transaction was started by the UE (mobile-originating)", "the transaction was not started by the UE (it goes towards the UE)"],
    details:
      "Set in the main route for every initial request from the UE except REGISTER (just before route MO), and in route MO_indialog for in-dialog requests on the originating leg. Requests going to the UE (Route `sip:term@`/`sip:mt@`) never get it. Tested at the end of the main route (an MO INVITE gets its P-Charging-Vector), and in NATMANAGE to pick the side: the rtpengine offer is handled for MO requests, the answer for MT replies, `$avp(extra_id)` is `mo` or `mt`. Replies see the flags of their request (tm copies them), so the reply routes can test it too.",
  },
  {
    type: "flag",
    name: "FLT_DIALOG",
    component: "pcscf",
    summary: "Message flag 2: ims_dialog's `dlg_flag`. An INVITE carrying it gets an ims_dialog dialog when its transaction is created.",
    phrase: ["the request is marked for dialog tracking (ims_dialog)", "the request is not marked for dialog tracking"],
    details:
      "Set in the main route on every initial request (no To tag) except REGISTER and SUBSCRIBE; ims_dialog only creates dialogs for INVITEs. The dialog is what `$dlg_var(...)`, the dialog profiles (caller, callee, orig, term) and the Rx/N5 call handling hang on. Not tested in the script.",
  },
  {
    type: "flag",
    name: "FLT_NAT",
    component: "pcscf",
    summary: "Message flag 3: marks the UE side as behind NAT. In EasyIMS it has no effect, because its only test is compiled out.",
    phrase: ["the UE is marked as behind NAT", "the UE is not marked as behind NAT"],
    details:
      "Set in the main route on every initial request from the UE (after `force_rport()` and `add_contact_alias()`), and on initial requests to the UE when `$rc` is 1 after `handle_ruri_alias()`. Tested only in NATMANAGE inside `#!ifndef FORCE_RTPRELAY` (skip rtpengine unless NAT and an `rm=` route parameter); EasyIMS defines FORCE_RTPRELAY, so rtpengine is used whatever the flag says.",
  },
  {
    type: "flag",
    name: "FLT_RTP",
    component: "pcscf",
    summary: "Message flag 4: route NATMANAGE has processed this transaction for media (rtpengine), so its later messages are handled too.",
    phrase: ["NATMANAGE already handled media for this transaction", "NATMANAGE has not handled media for this transaction"],
    details:
      "Set in NATMANAGE once a message gets past the BYE/failure step (before the SDP check). Tested at the top of NATMANAGE for in-dialog messages: if the dialog's Route carries no `rm=` parameter and the flag is not set, media handling is skipped. Being a transaction flag, a reply sees it when its request went through NATMANAGE.",
  },
  {
    type: "flag",
    name: "FLT_CAPTURE",
    component: "pcscf",
    summary:
      "Message flag 5: siptrace's `trace_flag` (transaction tracing to the HEP collector). Only set inside CAPTURE_SCRIPT_MODE, which EasyIMS never defines, so it is never set.",
    phrase: ["the message is marked for siptrace transaction tracing", "the message is not marked for siptrace transaction tracing"],
    details:
      "With CAPTURE_SCRIPT_MODE, REQINIT would set it and call `sip_trace_mode(\"t\")` so the whole transaction is mirrored. EasyIMS mirrors every message with siptrace `trace_mode` 1 instead, which follows `siptrace.status`.",
  },

  /* ---------------------------------------------------------------- */
  /* AVPs                                                              */
  /* ---------------------------------------------------------------- */
  {
    type: "avp",
    name: "RR_CUSTOM_USER_AVP",
    component: "pcscf",
    summary:
      "The user part the rr module writes into the P-CSCF's Record-Route (`custom_user_avp`): `mo` on requests from the UE, `mt` on requests to the UE. Later in-dialog requests carry it back in their Route, and `$route_uri =~ \"sip:mt@.*\"` picks route MT_indialog or MO_indialog.",
    values: { mo: "originating leg: the request came from the UE", mt: "terminating leg: the request goes to the UE" },
    details:
      "Set in the main route before route MO (`mo`) or MT (`mt`); `record_route()` at the end of the main route uses it. The name is used as written: the preprocessor does not expand `RR_CUSTOM_USER_AVP` inside `$avp(...)` or in the modparam string, so this is a string-named AVP and the define's value `i:5` is not used. Per transaction.",
  },
  {
    type: "avp",
    name: "FTAG_CUSTOM_AVP",
    component: "pcscf",
    summary: "The From tag of the reply that triggers the call's QoS authorization (Rx AAR or N5), kept so the AAR reply route can find the dialog.",
    details:
      "Set in MO_reply, MT_reply and the in-dialog reply routes for 180/183/200 with SDP (and UPDATE). Read in the AAR reply routes (MO_aar_reply, MT_aar_reply, ...): logged when the AAR failed and, without WITH_N5, passed to `dlg_get()` with the Call-ID and To tag to end the call (`dlg_terminate`). Per transaction, so it survives the asynchronous AAR.",
  },
  {
    type: "avp",
    name: "TTAG_CUSTOM_AVP",
    component: "pcscf",
    summary: "The To tag of the reply that triggers the call's QoS authorization (Rx AAR or N5), kept so the AAR reply route can find the dialog.",
    details: "Set and read together with `FTAG_CUSTOM_AVP` and `CALLID_CUSTOM_AVP` (see there).",
  },
  {
    type: "avp",
    name: "CALLID_CUSTOM_AVP",
    component: "pcscf",
    summary: "The Call-ID of the reply that triggers the call's QoS authorization (Rx AAR or N5), kept so the AAR reply route can find the dialog.",
    details: "Set and read together with `FTAG_CUSTOM_AVP` and `TTAG_CUSTOM_AVP` (see there).",
  },
  {
    type: "avp",
    name: "aar_return_code",
    component: "pcscf",
    summary:
      "The result of an asynchronous Rx AA-Request, written by ims_qos before it resumes the script in the AAR reply route named in `Rx_AAR()` / `Rx_AAR_Register()`.",
    phrase: "the result of the Rx AAR",
    values: {
      "1": "success: the PCRF answered with a 2xxx result",
      "-1": "the PCRF rejected the registration AAR (non-2xxx result)",
      "-2": "error: no answer, an answer that could not be processed, or a rejected media AAR",
    },
    details:
      "Read with `switch` in REG_AAR_REPLY, MO_aar_reply, MT_aar_reply, MO_indialog_aar_reply and MT_indialog_aar_reply: only `case 1` is success; anything else continues the registration anyway (REG_AAR_REPLY), or falls back to N5 (with WITH_N5) or ends the call with `dlg_terminate` (without). Set by ims_qos `create_return_code()`; also set to 1 when no AAR had to be sent.",
    setting: RX,
  },
  {
    type: "avp",
    name: "rtpproxy_offer_flags",
    component: "pcscf",
    summary:
      "The rtpengine flags for the SDP offer of a new call, set by the ENC_*/DEC_* route chosen for the transport and used by NATMANAGE for `rtpengine_manage()` on the initial offer.",
    phrase: "the rtpengine offer flags",
    details:
      "Set in route ENC_* (requests to the UE) or DEC_* (requests from the UE); NATMANAGE returns early for an initial message when it is unset. Flag words: `replace-origin` puts rtpengine's address in the o= line; `replace-session-connection` also replaces the session-level c= line; `ICE=force` drops the offer's ICE attributes and adds rtpengine's own candidates, `ICE=remove` strips ICE; `RTP`/`SRTP` with `AVP`/`AVPF` set the outgoing profile (`RTP AVP` = RTP/AVP, `SRTP AVP` = RTP/SAVP, `RTP AVPF` = RTP/AVPF, `SRTP AVPF` = RTP/SAVPF); `DTLS=passive` makes rtpengine the passive DTLS side. For UDP/TCP UEs (EasyIMS) both DEC_RTP (from the UE) and ENC_RTP (to the UE) use `... ICE=remove RTP AVP`: phones never get ICE. NATMANAGE's rewrite of `ICE=force` to `ICE=remove` for a real-UE caller only matters for the SRTP and WebSocket variants. Per transaction.",
  },
  {
    type: "avp",
    name: "rtpproxy_answer_flags",
    component: "pcscf",
    summary:
      "The rtpengine flags for the SDP answer of a new call, set by the ENC_*/DEC_* route chosen for the transport and used by NATMANAGE for `rtpengine_manage()` on the initial answer.",
    phrase: "the rtpengine answer flags",
    details:
      "Same flag words as `rtpproxy_offer_flags` (see there), the other way round: DEC_RTP answers towards the UE and ENC_RTP towards the core, both with `ICE=remove RTP AVP`. When the caller and callee are both real UEs, NATMANAGE also rewrites any `ICE=force` to `ICE=remove` before the answer (a no-op for these two). Per transaction.",
  },
  {
    type: "avp",
    name: "setid",
    component: "pcscf",
    summary: "rtpengine's `setid_avp`: which rtpengine set the next rtpengine call uses. Always 1, the IMS-AGW (`RTPENGINE_SOCK`, `ims-agw.<domain>:2223`).",
    values: { "1": "rtpengine set 1, the IMS-AGW" },
    details: "Set in NATMANAGE for both sides (a second set for the MT side is commented out). Per transaction.",
  },
  {
    type: "avp",
    name: "extra_id",
    component: "pcscf",
    summary:
      "rtpengine's `extra_id_pv`: `mo` or `mt`, the side NATMANAGE is handling. rtpengine only sends it as the via-branch when a `via-branch=extra` flag is given, which these scripts never do, so it has no effect.",
    values: { mo: "the message belongs to the originating side (FLT_MOBILE_ORIG set)", mt: "the message belongs to the terminating side" },
    details: "Set in NATMANAGE from FLT_MOBILE_ORIG. Per transaction.",
  },
  {
    type: "avp",
    name: "mline",
    component: "pcscf",
    summary:
      "An SDP line found by `sdp_get_line_startswith()` (without its CRLF): in NATMANAGE the first `a=inactive` line (logged), in REMOVE_BITALIGNED the first `m=` line, whose payload types are checked.",
    details:
      "Each call adds a new value; reading gives the latest. REMOVE_BITALIGNED only runs with REMOVE_BITALIGNED_AMR, which EasyIMS never defines.",
  },
  {
    type: "avp",
    name: "sdp",
    component: "pcscf",
    summary: "The whole SDP body (`sdp_get()`), in route REMOVE_BITALIGNED, searched for each payload type's `a=fmtp` line. Inactive: REMOVE_BITALIGNED_AMR is never defined.",
  },

  /* ---------------------------------------------------------------- */
  /* Dialog variables                                                  */
  /* ---------------------------------------------------------------- */
  {
    type: "dlgvar",
    name: "offer_registered",
    component: "pcscf",
    summary:
      "`1` once the call's initial offer (the UE's INVITE, MO side) has been given to rtpengine, so a retransmitted or duplicate INVITE does not call `rtpengine_manage()` a second time.",
    phrase: "the offer-registered mark",
    values: { "1": "the MO-side offer was already given to rtpengine for this dialog" },
    details:
      "Checked and set in NATMANAGE under `sht_lock(\"rtp_manage_lock=>offer_lock\")` (the check-and-set was not atomic across workers). Also read in the MT-side \"Asterisk B2BUA offer\" branch: only a dialog that never went through the MO-side flow (a separate Call-ID from Asterisk) gets that extra offer. Per dialog.",
  },
  {
    type: "dlgvar",
    name: "answer_registered",
    component: "pcscf",
    summary:
      "`1` once the callee's initial answer (a reply from the UE, MT side) has been given to rtpengine, so a retransmitted reply does not call `rtpengine_manage()` again.",
    phrase: "the answer-registered mark",
    values: { "1": "the MT-side answer was already given to rtpengine for this dialog" },
    details:
      "Checked and set in NATMANAGE under `sht_lock(\"rtp_manage_lock=>answer_lock\")`. Also read in the MO-side \"Asterisk B2BUA answer\" branch, which only runs while it is unset. Per dialog.",
  },
  {
    type: "dlgvar",
    name: "ast_mo_answer_done",
    component: "pcscf",
    summary:
      "The key (`<CSeq number>.<status>`) of the last reply on an MO dialog from a non-3GPP far end (the PSTN gateway's Asterisk) that was given to rtpengine. A retransmission repeats the key and is skipped; the 183 and the 200 OK differ, so both are handled.",
    details:
      "Compared with `$var(ast_answer_key)` and set in NATMANAGE under `sht_lock(\"rtp_manage_lock=>ast_mo_answer_lock\")`. Per dialog.",
  },
  {
    type: "dlgvar",
    name: "real_ue_caller",
    component: "pcscf",
    summary:
      "`1` when the caller's initial INVITE (MO side) came from a real UE, not the IMS Test Number bot; its `a=des:qos` / `a=curr:qos` lines were then removed.",
    phrase: "the real-UE-caller mark",
    values: { "1": "the caller is a real UE whose precondition lines were removed" },
    details:
      "Set in NATMANAGE for an initial MO INVITE whose Contact is not in " +
      BOT_PORTS +
      ". Read when the callee's initial reply is handled (MT side): if `1` and the callee is not the bot either, its qos lines and the `timer` option tag in Require are removed too, and the answer flags get `ICE=remove`. Works around two real phones each waiting for the other to confirm RFC 3312 preconditions. Per dialog.",
  },
  {
    type: "dlgvar",
    name: "mo_aar_dispatched",
    component: "pcscf",
    summary:
      "`1` once the MO leg's Rx AAR for the call's media has been sent, so a retransmitted 183, or the 200 OK after it, does not send another one.",
    values: { "1": "the MO leg's Rx AAR was already dispatched for this dialog" },
    details: "Checked and set in MO_reply under `sht_lock(\"rtp_manage_lock=>mo_aar_lock\")`; the result goes into `$var(do_mo_aar)`. Per dialog.",
    setting: RX,
  },
  {
    type: "dlgvar",
    name: "mt_aar_dispatched",
    component: "pcscf",
    summary:
      "`1` once the MT leg's Rx AAR for the call's media has been sent, so the retransmitted 183s (100rel) or the 200 OK do not send another one.",
    values: { "1": "the MT leg's Rx AAR was already dispatched for this dialog" },
    details: "Checked and set in MT_reply under `sht_lock(\"rtp_manage_lock=>mt_aar_lock\")`; the result goes into `$var(do_mt_aar)`. Per dialog.",
    setting: RX,
  },

  /* ---------------------------------------------------------------- */
  /* Shared variables                                                  */
  /* ---------------------------------------------------------------- */
  {
    type: "shv",
    name: "preload_pcscf",
    component: "pcscf",
    summary: "`1` once route preload_pcscf has rebuilt the NAT-ping table from the database, so it runs once per Kamailio start.",
    phrase: "the NAT-ping preload mark",
    values: { "1": "the natping table was already rebuilt since this start" },
    details:
      "Unset at start; set by route preload_pcscf, which route NATPING (rtimer, every 30 s, one process) calls first. Shared by all processes, lost on restart.",
    setting: NATPING,
  },

  /* ---------------------------------------------------------------- */
  /* Hash tables                                                       */
  /* ---------------------------------------------------------------- */
  {
    type: "htable",
    name: "a",
    component: "pcscf",
    summary:
      "REGISTER timing: key `<Call-ID>::start_time`, value the time the REGISTER arrived (`$TV(Sn)`, `seconds.microseconds`). The 200 OK uses it for the `register_time` statistic.",
    details:
      "Set in route REGISTER when unset or 0 (so a challenged registration is timed from its first REGISTER, which shares the Call-ID); read and reset to 0 in REGISTER_reply on 200 OK. `size=8`, `autoexpire=20` s.",
  },
  {
    type: "htable",
    name: "ipban",
    component: "pcscf",
    summary: "Banned source IPs: key the IP, value 1. Requests from a banned IP are dropped in REQINIT. Entries expire after 300 s.",
    details:
      "Declared, filled and checked only with WITH_ANTIFLOOD (pike flood detection, or an INVITE/REGISTER addressed to the P-CSCF itself); WITH_IPBLOCK also bans after more than 10 failed REGISTERs (`failedauth`). EasyIMS defines neither by default.",
  },
  {
    type: "htable",
    name: "failedauth",
    component: "pcscf",
    summary:
      "Failed REGISTERs per source IP: key the IP, value the count of 403/5xx/6xx answers. Above 10 the IP goes into `ipban`; a 200 OK removes the entry. Entries expire after 120 s.",
    details:
      "Only with WITH_IPBLOCK (failure_route REGISTER_failure and SBC_failure count, REGISTER_reply clears); the table itself is declared with WITH_ANTIFLOOD. EasyIMS defines neither by default.",
  },
  {
    type: "htable",
    name: "serviceroutes",
    component: "pcscf",
    summary:
      "Cache of the Service-Route a REGISTER reply carried, by Call-ID: a later reply in that registration without one gets the cached value added back.",
    details: "Filled and read in onreply_route REGISTER_reply (WITH_IMS_HDR_CACHE, always on). `size=16`, `autoexpire` = the registration time.",
    setting: REG_EXPIRES,
  },
  {
    type: "htable",
    name: "associateduris",
    component: "pcscf",
    summary:
      "Cache of the P-Associated-URI a REGISTER reply carried, by Call-ID: a later reply in that registration without one gets the cached value added back.",
    details: "Filled and read in onreply_route REGISTER_reply (WITH_IMS_HDR_CACHE, always on). `size=16`, `autoexpire` = the registration time.",
    setting: REG_EXPIRES,
  },
  {
    type: "htable",
    name: "ipsec_clients",
    component: "pcscf",
    summary:
      "UE addresses that use IPsec: key the UE's IP, value 1. Requests and replies to an address listed here are sent through its SAs with `ipsec_forward()`.",
    details:
      "The main route clears the entry for every REGISTER's source IP and sets it when the REGISTER has exactly one Security-Client header. REGISTER_reply forwards the 200 OK through IPsec when the entry exists and clears it on de-registration (`expires` 0). MO/MT routes and their reply routes look up the next hop (`$nh(d)`). Refilled from pcscf_location at start (event_route[core:worker-one-init]). All access under `sht_lock(\"ipsec_clients=>ipsec_clients_lock\")`. `size=8`, `autoexpire` = the registration time.",
    setting: IPSEC,
  },
  {
    type: "htable",
    name: "natping",
    component: "pcscf",
    summary:
      "The NAT-ping targets: key the URI the OPTIONS is sent to (`sip:<UE IP>:<port>[;transport=tcp|tls]`, the UE's protected server port with IPsec), value the UE's Contact URI (the OPTIONS Request-URI and To).",
    details:
      "Filled in REGISTER_reply on each 200 OK and rebuilt from pcscf_location after a restart (route preload_pcscf); route NATPING walks it every 30 s. Removed on de-registration or after more than 10 failed pings (event_route[uac:reply]). Written under `sht_lock(\"natping=>natpinglock\")`. `size=8`, `autoexpire` = the registration time; expiry is logged by event_route[htable:expired:natping].",
    setting: NATPING,
  },
  {
    type: "htable",
    name: "natpingfrom",
    component: "pcscf",
    summary:
      "The local socket each NAT ping is sent from, by the same key as `natping`: `<proto>:<P-CSCF IP>:<port>`, the P-CSCF's protected client port (Security-Verify `port-c`) with IPsec, else the port the REGISTER came in on.",
    details:
      "Filled in REGISTER_reply on each 200 OK; NATPING passes it as `$uac_req(sock)`. Not rebuilt by preload_pcscf. Removed with the `natping` entry. `size=8`, `autoexpire` = the registration time.",
    setting: NATPING,
  },
  {
    type: "htable",
    name: "natpingfail",
    component: "pcscf",
    summary:
      "Failed NAT pings in a row, by ping target (the `natping` key). A successful ping removes the entry; above 10 the UE is unregistered and its IPsec SAs removed.",
    details: "Counted in event_route[uac:reply]; cleared there and on de-registration (REGISTER_reply). `size=8`, `autoexpire` = the registration time.",
    setting: NATPING,
  },
  {
    type: "htable",
    name: "rtp_manage_lock",
    component: "pcscf",
    summary:
      "Holds no data: its slot locks make the per-dialog check-and-set guards atomic across worker processes (`sht_lock`/`sht_unlock` with the fixed keys `offer_lock`, `answer_lock`, `ast_mo_answer_lock`, `mo_aar_lock`, `mt_aar_lock`).",
    details:
      "Guards `$dlg_var(offer_registered)`, `answer_registered`, `ast_mo_answer_done` (NATMANAGE) and `mo_aar_dispatched` / `mt_aar_dispatched` (MO_reply / MT_reply), so two workers cannot both call `rtpengine_manage()` or send the Rx AAR for the same event. `size=4`, no autoexpire. Declared whatever the policy interface (Rx, N5 or neither): these guards run either way. It used to be declared only with WITH_N5, so with N5 off `sht_lock()` found no table and the guards ran unlocked.",
  },

  /* ---------------------------------------------------------------- */
  /* Iterators, SQL, usrloc                                            */
  /* ---------------------------------------------------------------- */
  {
    type: "iterator",
    name: "nat_iterator",
    component: "pcscf",
    summary:
      "Walks the `natping` table in route NATPING: `$shtitkey(nat_iterator)` is the ping target (sent as the outbound proxy), `$shtitval(nat_iterator)` the UE's Contact URI.",
    details: "Run under `sht_lock(\"natping=>natpinglock\")`; one OPTIONS (`uac_req_send()`) per entry.",
    setting: NATPING,
  },
  {
    type: "iterator",
    name: "mlineit",
    component: "pcscf",
    summary:
      "An SDP line iterator in NATMANAGE: finds the first line containing `a=inactive` in an initial offer/answer and replaces it with `a=sendrecv`.",
    details:
      "Only for the initial INVITE transaction (in a dialog, `a=inactive` is a real hold). The edit is staged and applied by the next `msg_apply_changes()`.",
  },
  {
    type: "sqlcon",
    name: "pcscf",
    component: "pcscf",
    summary: "The sqlops connection to the P-CSCF's MySQL database (`SQLOPS_DBURL`, user `pcscf` on 127.0.0.1), where ims_usrloc_pcscf keeps `pcscf_location`.",
    details: "Loaded with WITH_SQLOPS, always defined. Used by routes UE_ACCESS_FORGET and UE_ACCESS_RECONCILE (the access records), preload_pcscf, N5_REG_SWEEP, N5_REG_UNREGISTER_UE and event_route[core:worker-one-init]. Connected in the SIP workers, the timer and the rtimer processes; the Diameter (cdp) processes have none.",
  },
  {
    type: "sql",
    name: "select aor, received, received_port, received_proto, security_type, port_us, port_pc from pcscf_location where reg_state = 2;",
    component: "pcscf",
    summary:
      "Reads the registered P-CSCF contacts (`reg_state` 2, PCONTACT_REGISTERED: their Contact URI, the address, port and transport they registered from, and their IPsec type and ports) to rebuild the NAT-ping tables after a restart. EasyIMS: the records the table keeps of de-registered UEs (until their registration would have expired) are left out; pinging them only logged failed TCP connects and de-registered them again.",
    details: "Run once per start by route preload_pcscf into result `resultset`. Columns 4 to 6: `security_type` (1 = IPsec), `port_us` (the UE's protected server port) and `port_pc` (the P-CSCF's protected client port). An IPsec contact is pinged on `port_us` from `port_pc`, through its restored tunnel, as route REGISTER's reply set it up; `received_port` is the UE's protected client port, which takes no requests (TS 33.203 7.1).",
    setting: NATPING,
  },
  {
    type: "sql",
    name: "select distinct received from pcscf_location where security_type = 1 or t_security_type = 1",
    component: "pcscf",
    summary:
      "Lists each UE address that has an IPsec SA (`security_type` 1 = IPsec) or a pending one from a 401 challenge (`t_security_type` 1), to refill `ipsec_clients` after a restart.",
    details: "Run in event_route[core:worker-one-init] into result `ipsecc`.",
    setting: IPSEC,
  },
  {
    type: "sqlres",
    name: "resultset",
    component: "pcscf",
    summary:
      "The rows of the NAT-ping preload query, by column: 0 `aor` (the Contact URI, with the `;alias=` that `add_contact_alias()` added), 1 `received` (UE IP), 2 `received_port`, 3 `received_proto` (1 UDP, 2 TCP, 3 TLS).",
    details: "`$dbr(resultset=>rows)` is the row count. Freed with `sql_result_free(\"resultset\")`.",
  },
  {
    type: "sqlres",
    name: "ipsecc",
    component: "pcscf",
    summary: "The rows of the IPsec client refill query: column 0 `received`, a UE IP that uses IPsec.",
    details: "Each row sets `$sht(ipsec_clients=><IP>)` to 1. Freed with `sql_result_free(\"ipsecc\")`.",
  },
  {
    type: "usrloc",
    name: "pcscf_location",
    component: "pcscf",
    summary:
      "The P-CSCF's registered-contact store (ims_usrloc_pcscf): one entry per UE contact with its received address, IPsec SAs, public identities and service routes. Also the MySQL table it writes through to (`db_mode` 1).",
    details:
      "Written by `pcscf_save_pending` (REGISTER) and `pcscf_save` (200 OK); read by `pcscf_is_registered`, `pcscf_assert_identity`, `pcscf_follows_service_routes`, the IPsec functions, `Rx_AAR_Register`, `reginfo_handle_notify` (network de-registration) and `pcscf_unregister` (dead UE). Reloaded from the database at start; sqlops reads the table directly.",
  },

  /* ---------------------------------------------------------------- */
  /* Dialog profiles                                                   */
  /* ---------------------------------------------------------------- */
  {
    type: "profile",
    name: "caller",
    component: "pcscf",
    summary: "ims_dialog profile with a value: the caller's user name (`$fU` of the initial INVITE), set on the MO side when NATMANAGE handles the offer.",
    details:
      "Read with `is_in_profile()` to tell the direction of an in-dialog message: `caller` = its From user, or `callee` = its To user, means it travels the same way as the INVITE. NATMANAGE uses that to call `rtpengine_manage()` once per side; the N5 routes use it for the media flow direction.",
  },
  {
    type: "profile",
    name: "callee",
    component: "pcscf",
    summary: "ims_dialog profile with a value: the callee's user name (`$tU`), set on the MT side when NATMANAGE handles the callee's initial reply.",
    details: "Read with `is_in_profile()` together with `caller` (see there) to tell which way an in-dialog message travels.",
  },
  {
    type: "profile",
    name: "as",
    component: "pcscf",
    summary:
      "ims_dialog profile with a value, declared in `profiles_with_value` but never set by any P-CSCF route, so `is_in_profile(\"as\", ...)` is always false.",
    details: "Tested in MO_N5_CALL_PCF_POLICY_AUTH (`!is_in_profile(\"as\", \"$fU\")`), which is therefore always true.",
  },
  {
    type: "profile",
    name: "orig",
    component: "pcscf",
    summary: "ims_dialog profile without a value: marks a dialog started by the UE (set in route MO). Not read anywhere in the P-CSCF script.",
  },
  {
    type: "profile",
    name: "term",
    component: "pcscf",
    summary: "ims_dialog profile without a value: marks a dialog going to the UE (set in route MT). Not read anywhere in the P-CSCF script.",
  },

  /* ---------------------------------------------------------------- */
  /* Statistics                                                        */
  /* ---------------------------------------------------------------- */
  {
    type: "stat",
    name: "register_success",
    component: "pcscf",
    summary: "Script statistic: the number of REGISTERs answered 200 OK (registrations, re-registrations and de-registrations).",
    details: "Incremented in REGISTER_reply. With monitoring on, Prometheus reads it as `kamailio_script_register_success`.",
  },
  {
    type: "stat",
    name: "register_time",
    component: "pcscf",
    summary:
      "Script statistic: the total time, in milliseconds, of the successful registrations, from the first REGISTER to the 200 OK. Divide by `register_success` for the average.",
    details: "REGISTER_reply adds `$var(stat_add)` (`+<ms>`) on each 200 OK.",
  },
  {
    type: "stat",
    name: "register_failed",
    component: "pcscf",
    summary: "Script statistic: failed REGISTERs, counted in failure_route REGISTER_failure.",
    details:
      "Incremented on a 408 (the I-CSCF/S-CSCF did not answer in time, or answered 408), which the UE gets as 504, and, only with WITH_IPBLOCK, on 403/5xx/6xx.",
  },

  /* ---------------------------------------------------------------- */
  /* SDP lines                                                         */
  /* ---------------------------------------------------------------- */
  {
    type: "sdp",
    name: "a=inactive",
    component: "pcscf",
    summary: "The SDP media direction attribute `inactive` (no media either way). NATMANAGE looks for the first line starting with it in an initial offer/answer.",
    ref: "RFC 4566 6",
  },
  {
    type: "sdp",
    name: "a=sendrecv",
    component: "pcscf",
    summary: "The SDP media direction attribute `sendrecv` (media both ways): NATMANAGE puts it in place of the first `a=inactive` line of an initial offer/answer.",
    ref: "RFC 4566 6",
  },
  {
    type: "sdp",
    name: "m=",
    component: "pcscf",
    summary: "An SDP media line (`m=<media> <port> <proto> <payload types>`). REMOVE_BITALIGNED takes the first one to check its payload types.",
  },
  {
    type: "sdp",
    name: "a=des:qos",
    component: "pcscf",
    summary: "The RFC 3312 precondition attribute for the desired QoS status. Removed from the SDP so the call does not wait for QoS preconditions.",
    details:
      "Removed in route MT from every initial INVITE with SDP to the UE, and in NATMANAGE between two real UEs (caller's INVITE and callee's reply), not when the IMS Test Number bot is involved.",
    ref: "RFC 3312 5",
  },
  {
    type: "sdp",
    name: "a=curr:qos",
    component: "pcscf",
    summary: "The RFC 3312 precondition attribute for the current QoS status. Removed together with `a=des:qos`.",
    details: "Removed in route MT from initial INVITEs to the UE, and in NATMANAGE between two real UEs.",
    ref: "RFC 3312 5",
  },
  {
    type: "sdp",
    name: "a=conf:qos",
    component: "pcscf",
    summary: "The RFC 3312 precondition attribute asking the peer to confirm when its QoS is reserved. Removed in route MT from initial INVITEs to the UE.",
    ref: "RFC 3312 5",
  },

  /* ---------------------------------------------------------------- */
  /* $var: request and registration handling                           */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "used",
    component: "pcscf",
    summary: "The percentage of shared memory in use, computed in REQINIT from `$stat(free_size)` and `$stat(total_size)`. Above 95 the request gets 503 Server overloaded.",
    phrase: "the percentage of shared memory in use",
  },
  {
    type: "var",
    name: "rx_reg",
    component: "pcscf",
    summary: "Whether route REGISTER subscribes to the UE's signalling bearer over Rx (`Rx_AAR_Register`): 1 yes, 0 no.",
    phrase: "the Rx-at-registration switch",
    values: { "1": "subscribe over Rx (the default)", "0": "skip Rx: the UE is on NR (5G), which has no PCRF session" },
    details: "Set to 1, then to 0 with WITH_N5 when route UE_ACCESS_FROM_MSG finds the UE on NR. Only with WITH_RX; the AAR is also skipped for a de-registration (`$expires(min)` 0).",
    setting: RX,
  },
  {
    type: "var",
    name: "new_hdr",
    component: "pcscf",
    summary: "Scratch value for a header the script rebuilds and adds again.",
    details:
      "REGISTER_CONTINUE and route MO: the P-Visited-Network-ID value with the IMS domain put first. Route MO: a P-Asserted-Identity built from a `tel:` From URI (`<tel URI>@<domain>`, `tel:` turned into `sip:`; the domain is the IMS domain, or with additional home domains `$var(home_domain)`, the one the phone registered in), and Require / Proxy-Require without `sec-agree`. REGISTER_reply (401): WWW-Authenticate without the `ck`/`ik` parameters. An empty Require/Proxy-Require/WWW-Authenticate is not added back.",
  },
  {
    type: "var",
    name: "home_domain",
    component: "pcscf",
    route: "MO",
    summary:
      "Only with additional home domains: the home domain the phone registered in, for the `sip:` identity built from a `tel:` From URI.",
    details:
      "The host of `$pcscf_asserted_identity` (the phone's default registered public identity, which `pcscf_is_registered()` found at the start of route MO): one of the additional home domains for a SIM of another PLMN, else the IMS domain. When that identity is a `tel:` URI (no host) the IMS domain (NETWORKNAME) is used, as on a site with one home domain.",
    setting: "IMS setup → Network identity → Additional home domains",
  },
  {
    type: "var",
    name: "trf",
    component: "pcscf",
    summary:
      "The TRF address (`TRF_FUNCTION`) that route MO adds to Feature-Caps as `+g.3gpp.trf`. Inactive: EasyIMS never defines TRF_FUNCTION.",
  },
  {
    type: "var",
    name: "rq",
    component: "pcscf",
    summary: "The Require header of an initial INVITE to the UE (route MT) with the `precondition` option tag removed; added back only if something is left.",
    phrase: "the Require value without precondition",
  },
  {
    type: "var",
    name: "sp",
    component: "pcscf",
    summary: "The Supported header of an initial INVITE to the UE (route MT) with the `precondition` option tag removed; added back only if something is left.",
    phrase: "the Supported value without precondition",
  },
  {
    type: "var",
    name: "sec_client",
    component: "pcscf",
    summary: "The Security-Client header of the REGISTER (from the transaction): the UE's IPsec parameters (`ipsec-3gpp; alg=...; spi-c=...; spi-s=...; port-c=...; port-s=...`).",
    details: "Set in REGISTER_reply: on 200 OK when it names `ipsec-3gpp` (NAT ping), on 401 when the UE is an IPsec client. The ports are taken out of it.",
    ref: "TS 33.203 7.2",
  },
  {
    type: "var",
    name: "sc_port_c",
    component: "pcscf",
    summary: "The UE's protected client port (`port-c` of its Security-Client). Only logged.",
  },
  {
    type: "var",
    name: "sc_port_s",
    component: "pcscf",
    summary: "The UE's protected server port (`port-s` of its Security-Client): with IPsec, the port the NAT pings are sent to.",
    details: "Set in REGISTER_reply on 200 OK (and logged on 401); used to build `$var(ouri)`.",
  },
  {
    type: "var",
    name: "sec_verify",
    component: "pcscf",
    summary: "The Security-Verify header of the REGISTER: the P-CSCF's own IPsec parameters, echoed back by the UE in the protected REGISTER.",
    details: "Set in REGISTER_reply on 200 OK when it names `ipsec-3gpp`; the ports are taken out of it.",
    ref: "TS 33.203 7.2",
  },
  {
    type: "var",
    name: "sv_port_c",
    component: "pcscf",
    summary: "The P-CSCF's protected client port (`port-c` of Security-Verify): with IPsec, the local port the NAT pings are sent from (`natpingfrom`).",
  },
  {
    type: "var",
    name: "sv_port_s",
    component: "pcscf",
    summary: "The P-CSCF's protected server port (`port-s` of Security-Verify). Only logged.",
  },
  {
    type: "var",
    name: "ue_pr",
    component: "pcscf",
    summary:
      "The transport the UE registered over (`$T_req($pr)`: `udp`, `tcp` or `tls`), which picks the NAT-ping entry REGISTER_reply makes.",
    phrase: "the UE's transport",
    values: { udp: "the UE registered over UDP", tcp: "the UE registered over TCP", tls: "the UE registered over TLS" },
    details:
      "Read from the REGISTER held by the transaction, not from `$pr`: in this reply route `$pr` is the transport the 200 OK arrived on from the I-CSCF, not the UE's.",
    setting: NATPING,
  },
  {
    type: "var",
    name: "ouri",
    component: "pcscf",
    summary:
      "The NAT-ping target URI, `sip:<UE IP>:<port>[;transport=tcp|tls]` (the UE's protected server port with IPsec): the key of `natping`, `natpingfrom` and `natpingfail`.",
    phrase: "the NAT-ping target",
    details:
      "REGISTER_reply empties it on each 200 OK and builds it for the UE's transport (`$var(ue_pr)`, the REGISTER's); empty means no ping entry was made, so a de-registration has nothing to remove. Route preload_pcscf builds it from each database row (`received`, `received_proto`, and `port_us` for an IPsec contact, else `received_port`).",
    setting: NATPING,
  },
  {
    type: "var",
    name: "start_secs",
    component: "pcscf",
    summary: "The seconds part of the REGISTER's start time (`$sht(a=><Call-ID>::start_time)`), for the `register_time` statistic.",
  },
  {
    type: "var",
    name: "start_usecs",
    component: "pcscf",
    summary: "The microseconds part of the REGISTER's start time, for the `register_time` statistic.",
  },
  {
    type: "var",
    name: "diff_secs",
    component: "pcscf",
    summary: "Whole seconds between the REGISTER's start time and the 200 OK (`$TV(s)` minus `start_secs`).",
  },
  {
    type: "var",
    name: "diff_usecs",
    component: "pcscf",
    summary: "The microseconds difference (`$TV(u)` minus `start_usecs`); may be negative, which the sum in `diff_ms` corrects.",
  },
  {
    type: "var",
    name: "diff_ms",
    component: "pcscf",
    summary: "How long the registration took, in milliseconds: `diff_secs`×1000 + `diff_usecs`/1000 (integer division).",
  },
  {
    type: "var",
    name: "stat_add",
    component: "pcscf",
    summary: "`+<diff_ms>`: the text `update_stat()` needs to add the registration time to the `register_time` statistic.",
  },
  {
    type: "var",
    name: "i",
    component: "pcscf",
    summary: "Row counter for the SQL result loops (route preload_pcscf and event_route[core:worker-one-init]); at the end of the IPsec refill it is the number of clients restored.",
    phrase: "the row number",
  },
  {
    type: "var",
    name: "host",
    component: "pcscf",
    summary: "The contact's address (column `received`) in route preload_pcscf, in brackets when it is IPv6: the host of the ping's next hop (`ouri`).",
    phrase: "the contact's address",
    setting: NATPING,
  },
  {
    type: "var",
    name: "port",
    component: "pcscf",
    summary: "The port the contact is pinged on in route preload_pcscf: the UE's protected server port (`port_us`) for an IPsec contact, else the port it registered from (`received_port`).",
    phrase: "the ping port",
    setting: NATPING,
  },
  {
    type: "var",
    name: "proto",
    component: "pcscf",
    summary: "The contact's transport in route preload_pcscf (`udp`, `tcp` or `tls`, from `received_proto` 1, 2 or 3): the `;transport=` of the ping's next hop and the protocol of its send socket.",
    phrase: "the contact's transport",
    setting: NATPING,
  },
  {
    type: "var",
    name: "ipsec",
    component: "pcscf",
    summary: "1 when route preload_pcscf found the contact registered with IPsec (`security_type` 1) and both protected ports stored; it is then pinged through its tunnel and gets a `natpingfrom` entry.",
    phrase: "whether the contact uses IPsec",
    setting: NATPING,
  },
  {
    type: "var",
    name: "from_host",
    component: "pcscf",
    summary: "The P-CSCF's IPsec listen address (`IPSEC_LISTEN_ADDR`), in brackets when it is IPv6: the host of the ping's send socket in route preload_pcscf.",
    phrase: "the P-CSCF's IPsec address",
    setting: NATPING,
  },
  {
    type: "var",
    name: "from",
    component: "pcscf",
    summary: "The send socket for an IPsec contact's ping, `proto:address:port_pc` (the P-CSCF's protected client port), stored in `natpingfrom` so route NATPING sends through the tunnel.",
    phrase: "the protected send socket",
    setting: NATPING,
  },
  {
    type: "var",
    name: "n_ipsec",
    component: "pcscf",
    summary: "How many of the preloaded contacts route preload_pcscf set up to be pinged through their IPsec tunnel; logged with the row count.",
    phrase: "the IPsec contact count",
    setting: NATPING,
  },
  {
    type: "var",
    name: "np_add",
    component: "pcscf",
    summary: "1 when route REGISTER's 200 OK makes a NAT-ping entry for the UE; keepalive mode auto (NATPING_SKIP_IPSEC) sets 0 for a UE that registered with IPsec.",
    phrase: "whether the UE gets keepalives",
    setting: NATPING,
  },
  {
    type: "var",
    name: "np_skip",
    component: "pcscf",
    summary: "1 when route preload_pcscf leaves a stored contact out of the NAT-ping tables after a restart: an IPsec contact (`security_type` 1) in keepalive mode auto (NATPING_SKIP_IPSEC).",
    phrase: "whether the contact is left out",
    setting: NATPING,
  },
  {
    type: "var",
    name: "noalias",
    component: "pcscf",
    summary: "A stored contact (column `aor`) without its `;alias=...` part, reduced to the URI: the `natping` value (the OPTIONS Request-URI) when preload_pcscf rebuilds the table.",
    setting: NATPING,
  },
  {
    type: "var",
    name: "alias",
    component: "pcscf",
    summary:
      "`alias=<host>~<port>~<proto>` (1 UDP, 2 TCP, 3 TLS) built from a dead UE's ping target, appended to its Contact URI so `ipsec_destroy_by_contact()` and `pcscf_unregister()` find the stored contact.",
    details: "Set in event_route[uac:reply] after more than 10 failed pings. The format is nathelper's `add_contact_alias()` parameter.",
    setting: NATPING,
  },

  /* ---------------------------------------------------------------- */
  /* $var: media handling (NATMANAGE, MO/MT replies)                   */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "do_offer_manage",
    component: "pcscf",
    summary: "Result of the locked offer check in NATMANAGE: 1 if this worker marked `offer_registered` and must call `rtpengine_manage()` for the offer.",
    phrase: "the offer-to-rtpengine decision",
    values: { "0": "the offer was already given to rtpengine: skip (retransmission or duplicate)", "1": "give the offer to rtpengine now" },
  },
  {
    type: "var",
    name: "do_answer_manage",
    component: "pcscf",
    summary: "Result of the locked answer check in NATMANAGE: 1 if this worker marked `answer_registered` and must call `rtpengine_manage()` for the callee's answer.",
    phrase: "the answer-to-rtpengine decision",
    values: { "0": "the answer was already given to rtpengine: skip (retransmitted reply)", "1": "give the answer to rtpengine now" },
  },
  {
    type: "var",
    name: "ast_answer_key",
    component: "pcscf",
    summary: "`<CSeq number>.<status>` of the reply in hand, the per-reply key stored in `$dlg_var(ast_mo_answer_done)` for the Asterisk B2BUA answer branch of NATMANAGE.",
  },
  {
    type: "var",
    name: "do_ast_answer_manage",
    component: "pcscf",
    summary: "Result of the locked check in NATMANAGE's Asterisk-answer branch: 1 if this reply's key is new and `rtpengine_manage()` must run for it.",
    phrase: "the Asterisk-answer-to-rtpengine decision",
    values: { "0": "this reply was already given to rtpengine: skip (retransmission)", "1": "give this reply to rtpengine now" },
  },
  {
    type: "var",
    name: "do_mo_aar",
    component: "pcscf",
    summary: "Result of the locked check in MO_reply: 1 if this reply is the first to set `mo_aar_dispatched` and must send the MO leg's Rx AAR.",
    phrase: "the send-the-MO-AAR decision",
    values: { "0": "the Rx AAR was already sent for this dialog: skip", "1": "send the Rx AAR now" },
    setting: RX,
  },
  {
    type: "var",
    name: "do_mt_aar",
    component: "pcscf",
    summary: "Result of the locked check in MT_reply: 1 if this reply is the first to set `mt_aar_dispatched` and must send the MT leg's Rx AAR.",
    phrase: "the send-the-MT-AAR decision",
    values: { "0": "the Rx AAR was already sent for this dialog: skip", "1": "send the Rx AAR now" },
    setting: RX,
  },
  {
    type: "var",
    name: "tmp_sdp_save",
    component: "pcscf",
    summary: "A copy of the reply's SDP body (`$sdp(body)`) in MT_reply / MT_indialog_reply, taken before NATMANAGE lets rtpengine rewrite it.",
  },
  {
    type: "var",
    name: "tmp_m_audio",
    component: "pcscf",
    summary: "The first `m=audio` line of the callee's reply SDP; its second field (the port) goes into `$dlg_var(mt_callee_audio_rtp_port)`.",
    phrase: "the reply's m=audio line",
  },
  {
    type: "var",
    name: "tmp_m_video",
    component: "pcscf",
    summary: "The first `m=video` line of the callee's reply SDP; its second field (the port) goes into `$dlg_var(mt_callee_video_rtp_port)`.",
    phrase: "the reply's m=video line",
  },

  /* ---------------------------------------------------------------- */
  /* $var: route REMOVE_BITALIGNED (inactive: REMOVE_BITALIGNED_AMR)   */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "x",
    component: "pcscf",
    route: "REMOVE_BITALIGNED",
    summary:
      "Field index into the `m=` line, counted from the end (-1 = the last payload type), stepping one field to the left per pass.",
    details:
      "It is decremented after the next field is read, so the last payload type is examined twice. The route only runs with REMOVE_BITALIGNED_AMR, which EasyIMS never defines.",
  },
  {
    type: "var",
    name: "codec",
    component: "pcscf",
    summary: "The payload type number being checked in REMOVE_BITALIGNED; the loop stops at the first field that is not a positive number (the `RTP/AVP` part).",
  },
  {
    type: "var",
    name: "s",
    component: "pcscf",
    summary: "`a=fmtp:<payload type>`: the line prefix REMOVE_BITALIGNED looks up in the SDP.",
  },
  {
    type: "var",
    name: "fmtp",
    component: "pcscf",
    summary: "The payload type's `a=fmtp` line (first SDP line starting with `$var(s)`); a payload type is removed when it continues with ` mode-change-capability`.",
  },
  {
    type: "var",
    name: "remove",
    component: "pcscf",
    summary: "Comma-separated payload types REMOVE_BITALIGNED removes from the audio stream (`sdp_remove_codecs_by_id`); empty means nothing to remove.",
    phrase: "the payload types to remove",
  },

  /* ---------------------------------------------------------------- */
  /* Regular expressions and substitutions                             */
  /* ---------------------------------------------------------------- */
  {
    type: "regex",
    name: "sip:mo@.*",
    component: "pcscf",
    summary: "Matches a Route URI containing `sip:mo@` (any case): the P-CSCF's own `mo` Record-Route, i.e. the originating leg. Used only in the inactive WITH_SBC code.",
  },
  {
    type: "regex",
    name: "sip:mt@.*",
    component: "pcscf",
    summary:
      "Matches a Route URI containing `sip:mt@` (any case): the P-CSCF's own `mt` Record-Route, so the in-dialog request is on the terminating leg (route MT_indialog, else MO_indialog).",
  },
  {
    type: "regex",
    name: "sip:term@.*",
    component: "pcscf",
    summary:
      "Matches a Route URI containing `sip:term@` (any case): the Path the P-CSCF added at registration (`<sip:term@pcscf...;lr>`), so the request is a terminating request to a UE (route MT).",
  },
  {
    type: "regex",
    name: "/;transport=[A-Za-z]*//g",
    component: "pcscf",
    summary: "Substitution: removes every `;transport=<letters>` parameter (e.g. `;transport=tcp`) from the Request-URI.",
  },
  {
    type: "regex",
    name: "sip:.*",
    component: "pcscf",
    summary: "Matches a value containing `sip:` (any case): the P-Preferred-Identity or P-Asserted-Identity is a SIP URI, so it is passed on as P-Asserted-Identity.",
  },
  {
    type: "regex",
    name: "tel:.*",
    component: "pcscf",
    summary: "Matches a From header containing `tel:` (any case): the UE used a tel URI (seen on Samsung devices), so the asserted identity is rebuilt as a SIP URI.",
  },
  {
    type: "regex",
    name: "/tel:/sip:/g",
    component: "pcscf",
    summary: "Substitution: replaces every `tel:` with `sip:` (case-sensitive), turning `tel:<number>@<domain>` into a SIP URI.",
  },
  {
    type: "regex",
    name: ".*sec-agree.*",
    component: "pcscf",
    summary: "Matches a Require or Proxy-Require header containing the option tag `sec-agree` (any case).",
    ref: "RFC 3329",
  },
  {
    type: "regex",
    name: "/[, ]*sec-agree//gi",
    component: "pcscf",
    summary:
      "Substitution: removes every `sec-agree` (any case) together with the commas and spaces before it, so the header keeps its other option tags; the P-CSCF ends sec-agree and does not pass it on.",
    ref: "RFC 3329",
  },
  {
    type: "regex",
    name: "^(INVITE|UPDATE|SUBSCRIBE|REFER)$",
    component: "pcscf",
    summary:
      "Matches the reply's method exactly INVITE, UPDATE, SUBSCRIBE or REFER (any case): its Contact is the dialog's remote target, so MO_reply keeps it instead of replacing it with the P-CSCF's address.",
  },
  {
    type: "regex",
    name: "[12][0-9][0-9]",
    component: "pcscf",
    summary: "Matches a 1xx or 2xx status: provisional or success replies, which go through NATMANAGE for media handling.",
  },
  {
    type: "regex",
    name: "rm=",
    component: "pcscf",
    summary:
      "Matches route parameters containing `rm=`: the P-CSCF's own Record-Route carries the media-mode parameter (`;rm=1`…`;rm=8`) that the ENC_*/DEC_* routes add, so rtpengine handles this dialog's media.",
    details: "`rm=7` is ENC_RTP (to the UE) and `rm=8` DEC_RTP (from the UE), the ones UDP/TCP UEs get; 1–6 are the SRTP and WebSocket variants.",
  },
  {
    type: "regex",
    name: "a=inactive",
    component: "pcscf",
    summary: "Matches an SDP line containing `a=inactive` (any case), the line NATMANAGE replaces with `a=sendrecv`.",
  },
  {
    type: "regex",
    name: ":151[0-4][0-9]",
    component: "pcscf",
    summary: "Matches a Contact containing `:15100` to `:15149`: " + BOT_PORTS + ". Real-UE-only workarounds (precondition removal, Rx AAR) skip it.",
  },
  {
    type: "regex",
    name: "/ICE=force/ICE=remove/",
    component: "pcscf",
    summary: "Substitution: replaces the first `ICE=force` in the rtpengine flags with `ICE=remove`, so rtpengine strips ICE instead of adding its own candidates.",
  },
  {
    type: "regex",
    name: String.raw`/,\s*timer//`,
    component: "pcscf",
    summary: "Substitution: removes the first `,` + optional whitespace + `timer` (case-sensitive) in each Require header, dropping a `timer` option tag that follows another one.",
    ref: "RFC 4028",
  },
  {
    type: "regex",
    name: String.raw`/timer\s*,\s*//`,
    component: "pcscf",
    summary: "Substitution: removes the first `timer` + optional whitespace + `,` + optional whitespace (case-sensitive) in each Require header, dropping a `timer` option tag that comes first.",
    ref: "RFC 4028",
  },
  {
    type: "regex",
    name: ".*g.3gpp.*",
    component: "pcscf",
    summary:
      "Matches a Contact containing `g`, any one character and `3gpp` (any case), i.e. a `+g.3gpp.*` feature tag that IMS UEs send. Its absence marks a non-3GPP far end such as the PSTN gateway's Asterisk.",
  },
  {
    type: "regex",
    name: "a=fmtp:",
    component: "pcscf",
    summary:
      "Start of the pattern `a=fmtp:<payload type> mode-change-capability.*` built at run time in REMOVE_BITALIGNED: an fmtp line for that payload type whose first parameter is `mode-change-capability`.",
  },
  {
    type: "regex",
    name: "alias=",
    component: "pcscf",
    summary: "Matches a Contact that already contains `alias=` (any case), so ADD_CONTACT_ALIAS_ONCE does not add a second alias parameter.",
  },
  {
    type: "regex",
    name: ".*ipsec-3gpp.*",
    component: "pcscf",
    summary: "Matches a Security-Client or Security-Verify header containing the mechanism `ipsec-3gpp` (any case): the UE registered with IPsec.",
    ref: "TS 33.203 7.2",
  },
  {
    type: "regex",
    name: String.raw`response=\"[^\"]+\"`,
    component: "pcscf",
    summary:
      "Matches an Authorization header with a non-empty `response` parameter (any case; `\\\"` is a double quote inside the config string, `[^\"]+` one or more characters that are not one): the REGISTER answers the S-CSCF's challenge. The first REGISTER of a registration sends `response=\"\"` or no Authorization at all.",
    details:
      "Only this REGISTER sends the registration's Rx AAR (the signalling session is opened after authentication, TS 23.228 5.2.2.3 step 15; patch 0033 has the history).",
    ref: "TS 24.229 5.1.1.2.1, RFC 2617 3.2.2",
  },
  {
    type: "regex",
    name: String.raw`/.*port-c=([0-9]*).*$/\1/s`,
    component: "pcscf",
    summary:
      "Substitution: replaces the whole header value with the digits after `port-c=` (the protected client port). `s` lets `.` match line breaks; the greedy `.*` takes the last `port-c=` when there are several. Without `port-c=` the value is left unchanged.",
  },
  {
    type: "regex",
    name: String.raw`/.*port-s=([0-9]*).*$/\1/s`,
    component: "pcscf",
    summary:
      "Substitution: replaces the whole header value with the digits after `port-s=` (the protected server port). `s` lets `.` match line breaks; the greedy `.*` takes the last `port-s=` when there are several. Without `port-s=` the value is left unchanged.",
  },
  {
    type: "regex",
    name: ";[ ]*expires=0([; ,]|$)",
    component: "pcscf",
    summary:
      "Matches a Contact with the parameter `expires=0` (spaces allowed after the `;`, then `;`, space, comma or the end): the UE is de-registering that contact.",
  },
  {
    type: "regex",
    name: String.raw`/(, *)?(ck|ik)=\"\w+\"//gi`,
    component: "pcscf",
    summary:
      "Substitution: removes every `ck=\"...\"` and `ik=\"...\"` parameter (any case, the quoted value made of word characters), with the comma and spaces before it, from WWW-Authenticate. The P-CSCF keeps the IPsec keys and never passes them to the UE.",
    ref: "TS 24.229 5.2.2.1",
  },
  {
    type: "regex",
    name: String.raw`/^(.*);alias=.*/\1/`,
    component: "pcscf",
    summary: "Substitution: keeps what comes before `;alias=` and drops it and everything after, giving the stored contact without its NAT alias.",
  },
  {
    type: "regex",
    name: "precondition",
    component: "pcscf",
    summary: "Matches a Require or Supported header containing `precondition` (any case) on an initial INVITE to the UE.",
    ref: "RFC 3312",
  },
  {
    type: "regex",
    name: "/precondition//",
    component: "pcscf",
    summary: "Substitution: removes the first `precondition` (case-sensitive) from the header value.",
  },
  {
    type: "regex",
    name: "/, *,/,/",
    component: "pcscf",
    summary: "Substitution: turns the first `,` + spaces + `,` (left where an option tag was removed) into a single comma.",
  },
  {
    type: "regex",
    name: "/^, *//",
    component: "pcscf",
    summary: "Substitution: removes a leading comma and the spaces after it.",
  },
  {
    type: "regex",
    name: "/, *$//",
    component: "pcscf",
    summary: "Substitution: removes a trailing comma and the spaces after it.",
  },
];
