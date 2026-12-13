// Pseudo-variables and transformations used by the EasyIMS CSCF scripts
// (internal/ims/templates/kamailio_{pcscf,icscf,scscf}/). Names follow the
// inventory's normalisation: "$name" or "$name(...)", and "{class.name}"
// for transformations. Sources: Kamailio 6.0.5 module sources and docs (pv,
// tmx, htable, sdpops, uac, http_client, sqlops, corex, ims_dialog,
// ims_registrar_pcscf, rr, nghttp2, jsonrpcs) and the scripts' call sites.
import type { VarDoc } from "./types.ts";

export const vars: VarDoc[] = [
  /* ---------------------------------------------------------------- */
  /* The SIP message in hand (pv module unless noted)                  */
  /* ---------------------------------------------------------------- */
  {
    name: "$rm",
    summary: "The SIP method of the request (in a reply: the method from its CSeq).",
    details:
      "pv module. Read-only. Most branching on the method uses `is_method()` instead, which is faster and accepts lists like \"INVITE|UPDATE\"; `$rm` mostly appears in log lines and in the pike/IP-ban alerts.",
  },
  {
    name: "$ru",
    summary: "The Request-URI; writable, and the next hop when no `$du` is set.",
    details:
      "pv module. Writing it rewrites the R-URI of the request that will be relayed.\n\nEasyIMS rewrites it in several places: the P-CSCF REGISTER route strips `;transport=` and any user parameters so the I-CSCF sees `sip:<domain>` or `sip:user@domain`; the S-CSCF PSTN routes normalise dialled numbers into `sip:<E.164>@<domain>;user=phone` (route NORMALISE_RURI), turn `tel:` into `sip:`, fix `phone-context`, and save the original into `$avp(eims_ruri)` so failure_route[ONNET_failure] can restore it before the PSTN breakout.",
  },
  {
    name: "$rU",
    summary: "The user part of the Request-URI (the dialled number or user name).",
    details:
      "pv module; writable. The S-CSCF copies it to `$avp(s:cdr_dst_user)` for the CDR before any PSTN rewriting, strips separators from it (`{re.subst}`) for number normalisation, and compares it to `mo`/`mt` when it recovers a PSTN target. The P-CSCF uses it to rebuild a clean R-URI for REGISTER.",
  },
  {
    name: "$rd",
    summary: "The domain (host) part of the Request-URI.",
    details:
      "pv module; writable. The I-CSCF compares it to NETWORKNAME to tell home-domain requests from foreign ones; the S-CSCF route[PSTN] sets it to the TRF host taken from a `Feature-Caps: +g.3gpp.trf` value.",
  },
  {
    name: "$rp",
    summary: "The port of the Request-URI.",
    details: "pv module. Only logged (P-CSCF route[MT]: the terminating UE's port).",
  },
  {
    name: "$ou",
    summary: "The original Request-URI, as received, before any script change.",
    details:
      "pv module. The S-CSCF uses `$(ou{uri.params})` to carry the received URI parameters (for example `user=phone`) over to a rewritten R-URI before a PSTN or TRF relay.",
  },
  {
    name: "$du",
    summary: "The destination URI (outbound proxy): where the request is actually sent, regardless of the R-URI.",
    details:
      "pv module; writable; `$du = $null` clears it. EasyIMS sets it to force the next hop: the P-CSCF sends REGISTER to the I-CSCF (ICSCF_URI, `sip:icscf.<domain>:<port>`), the S-CSCF sends to ICSCF_URI or to the SMSC (VECTORCORE_SMSC_IP/PORT), and dispatcher/ipsec_forward()/loose_route() set it implicitly.",
  },
  {
    name: "$fs",
    summary: "The forced send socket (`proto:ip:port`) of the request, or null when Kamailio picks one.",
    details:
      "pv module; writable; `$fs = $null` un-forces it. `loose_route()` (rr `force_send_socket`) and `ipsec_forward()` force it. The P-CSCF's route UE_SEND_SOCKET clears it for requests to a UE without IPsec, so that with `tcp_reuse_port` a TCP connection to that UE does not leave from port 5060 (an unforced connection leaves from the `tcp_source_ipv4` address on an ephemeral port).",
  },
  {
    name: "$dd",
    summary: "The host part of the destination URI (`$du`).",
    details: "pv module. Only logged (P-CSCF route[MT]: the UE address the request goes to).",
  },
  {
    name: "$dP",
    summary: "The transport of the destination URI (`udp`, `tcp`, `tls`...).",
    details:
      "pv module. The P-CSCF logs it as `$(dP{s.tolower})` and tests `$dP == \"tls\"` when it builds the Contact alias towards a UE.",
  },
  {
    name: "$ai",
    summary: "The URI in the P-Asserted-Identity header (the network-asserted caller); `$null` when the request has none.",
    details:
      "pv module; read-only. The S-CSCF's route RO_ORIG charges the caller by it (else by From), and with RO_CONF_DOMAIN tests its host (`$(ai{uri.host})`): an INVITE asserting a conference URI is a conference dial-out from the MMTel conference focus.",
  },
  {
    name: "$fu",
    summary: "The From URI.",
    details:
      "pv module; writable. The P-CSCF asserts it against the registered identities (`pcscf_assert_identity(..., \"$(fu{tobody.uri})\")`) and, for Samsung phones that send a `tel:` From, rewrites it to a SIP URI before adding P-Asserted-Identity. The S-CSCF's route RO_ORIG charges the caller by it when the request has no P-Asserted-Identity.",
  },
  {
    name: "$fU",
    summary: "The user part of the From URI.",
    details:
      "pv module. The P-CSCF uses it as the key for the ims_dialog profiles (`is_in_profile(\"callee\", \"$fU\")`), the S-CSCF builds `P-Asserted-Identity: <sip:$fU@$fd>`, records it as the CDR `src_user`, and lets a MESSAGE from user `smsc` through as an MT SMS delivery.",
  },
  {
    name: "$fd",
    summary: "The domain of the From URI.",
    details: "pv module. Used by the S-CSCF to build a P-Asserted-Identity from the From user and domain.",
  },
  {
    name: "$ft",
    summary: "The From tag.",
    details:
      "pv module. The P-CSCF stores it in `$avp(FTAG_CUSTOM_AVP)` on 180/183/200 with SDP, so that a later `dlg_get()` can find the dialog (Call-ID, From tag, To tag) to end it when QoS fails.",
  },
  {
    name: "$tu",
    summary: "The To URI.",
    details:
      "pv module. In a REGISTER it is the public identity being registered. The P-CSCF logs it, and Wi-Fi calling keeps it, without parameters (`$(tu{s.select,0,;})`), as the IMPU field of the `ue_acc` record (route UE_ACCESS_RECORD, on the 200 OK, where the To of the reply is the REGISTER's) and of the `wifi_bad_apn` record (route WIFI_POOL_CHECK).",
  },
  {
    name: "$tU",
    summary: "The user part of the To URI.",
    details:
      "pv module. The P-CSCF checks it against the ims_dialog `caller` profile (`is_in_profile(\"caller\", \"$tU\")`) to spot the second leg of a call between two of its own UEs.",
  },
  {
    name: "$td",
    summary: "The domain of the To URI.",
    details:
      "pv module. The S-CSCF passes it as the realm to `ims_www_authenticate(\"$td\")`, `ims_www_challenge()` and `ims_www_resync_auth()`: for REGISTER the To URI is the public identity being registered, so its domain is the home network realm.",
  },
  {
    name: "$tt",
    summary: "The To tag (empty on an initial request).",
    details:
      "pv module. Stored in `$avp(TTAG_CUSTOM_AVP)` with the From tag and Call-ID for `dlg_get()`. In rtp.cfg `$T_req($tt) != $null` tells a reply to an in-dialog request from a reply to the initial INVITE.",
  },
  {
    name: "$ci",
    summary: "The Call-ID.",
    details:
      "pv module. Besides logging, EasyIMS keys several htables by it: `$sht(a=>$ci::start_time)` (REGISTER timing), `serviceroutes`/`associateduris` (header cache), the N5 call maps `mo_/mt_call_id_to_call_app_session_and_ue_ip_map`, and `n5_auth_dedup=>mo::$ci` / `mt::$ci`. The REGISTER's Call-ID is also kept with the N5 registration session so the SIP trace shows N5 in the registration's dialog.",
  },
  {
    name: "$cs",
    summary: "The CSeq number.",
    details:
      "pv module. The P-CSCF uses it to recognise retransmissions: `n5_auth_dedup` stores the CSeq of the reply that already ran the N5 authorisation, and the Asterisk-answer guard in rtp.cfg keys on `$cs.$rs`.",
  },
  {
    name: "$ct",
    summary: "The Contact header value (first Contact).",
    details:
      "pv module. The P-CSCF logs it, matches `;expires=0` in it to detect a de-registration, tests it for `g.3gpp` feature tags (`$ct =~ \".*g.3gpp.*\"` separates a real UE from the Asterisk B2BUA in rtp.cfg) and stores `$(T_req($ct){nameaddr.uri})` as the NAT-ping target.",
  },
  {
    name: "$cT",
    summary: "The Content-Type header value (the body's media type).",
    details:
      "pv module. The S-CSCF tests it for `application/vnd.3gpp.sms` to recognise an SMS MESSAGE and relay it to the SMSC. Not to be confused with `$ct`, the Contact.",
  },
  {
    name: "$ua",
    summary: "The User-Agent header value.",
    details: "pv module. Only logged (pike/IP-ban alerts in the P-CSCF, the S-CSCF REGISTER log line).",
  },
  {
    name: "$rb",
    summary: "The message body.",
    details:
      "pv module. The P-CSCF route N5_REG_NOTIFY reads the reginfo XML of a reg-event NOTIFY from it (`$(rb{re.subst,...})` collapses white space) to find the contacts the S-CSCF terminated, whose N5 registration sessions are then deleted.",
  },
  {
    name: "$hdr(...)",
    summary: "The value of a named header (the first one); `$null` when absent.",
    details:
      "pv module. Read-only (headers are changed with `append_hf`/`remove_hf`). Headers EasyIMS reads:\n\n- P-CSCF: `Service-Route` and `P-Associated-URI` (cached per Call-ID with WITH_IMS_HDR_CACHE), `P-Access-Network-Info` (route UE_ON_NR: `3GPP-NR...` means the UE is on 5G, `IEEE-802.11...`, `3GPP-WLAN` or `untrusted-non-3GPP-VIRTUAL-EPC` on Wi-Fi; route WIFI_POOL_CHECK), `Cellular-Network-Info` (route UE_ACCESS_RECORD: the last cell a UE on Wi-Fi saw), `Security-Client`/`Security-Verify` (IPsec ports for NAT ping), `Require`/`Proxy-Require`/`Supported` (stripping `sec-agree` and `precondition`), `WWW-Authenticate` (removing `ck=`/`ik=` before the 401 reaches the UE), `P-Preferred-Identity`, `P-Asserted-Identity`, `P-Visited-Network-ID`, `P-Route`, `Route`, `Feature-Caps`, `C-Params`, `CSeq` (log prefix), `Expires`.\n- I-CSCF: `User-Agent`, `CSeq`.\n- S-CSCF: `Privacy` (route apply_privacy), `Feature-Caps` (TRF), `User-Agent`, `CSeq`.",
  },
  {
    name: "$hdrc(...)",
    summary: "The number of headers with the given name.",
    details:
      "pv module. The P-CSCF uses `$hdrc(Via) == 1` to know a request came straight from the UE (no proxy in between) before `force_rport()`, and, on every REGISTER, `$hdrc(Security-Client) == 1` to mark the sender as an IPsec client in `$sht(ipsec_clients=>$si)` (the entry is cleared first).",
  },
  {
    name: "$rs",
    summary: "The status code of the reply in hand.",
    details: "pv module. Logged; also part of the Asterisk-answer dedup key (`$cs.$rs`) in rtp.cfg.",
  },
  {
    name: "$rr",
    summary: "The reason phrase of the reply in hand.",
    details: "pv module. Only logged.",
  },
  {
    name: "$mt",
    summary: "The message type: 1 for a request, 2 for a reply.",
    details:
      "pv module. Used in `log_prefix` of the CSCFs so every log line starts with `{<type> <CSeq> <Call-ID> <route>}`.",
  },
  {
    name: "$aa",
    summary: "The `algorithm` parameter of the Authorization header.",
    details:
      "pv module (auth attribute 6). The S-CSCF route[REGISTER] refuses with 403 any REGISTER whose algorithm is present and not `AKAv1-MD5` (EasyIMS is IMS-AKA only); a REGISTER without one is challenged with the site's algorithm (REG_AUTH_DEFAULT_ALG: HSS-Selected or AKAv1-MD5).",
  },
  {
    name: "$expires(...)",
    summary: "`$expires(min)` / `$expires(max)`: the smallest / largest expiry among the Contact `expires` parameters and the Expires header.",
    details:
      "pv module. `$null` when the message has neither. The P-CSCF treats `$expires(min) == 0` as a de-registration (no Rx_AAR_Register, IPsec client forgotten) and takes `$expires(max)` from the 200 OK (or the REGISTER via `$T_req`) as the lifetime of the N5 registration session and of the UE's `ue_acc` access record (route UE_ACCESS_RECORD).",
  },
  {
    name: "$sdp(...)",
    summary: "Parts of the SDP body: `$sdp(body)` the whole body, `$sdp(c:ip)` the session connection address.",
    details:
      "sdpops module. The P-CSCF MO/MT routes copy the request's and the reply's SDP (`$T_req($sdp(body))`, `$sdp(body)`) and the answer's `c=` address to work out the media ports and addresses for the Rx/N5 flow descriptions.",
  },
  {
    name: "$route_uri",
    summary: "The URI of the topmost Route header.",
    details:
      "rr module. This is how the CSCFs know which leg they are on: the P-CSCF and S-CSCF Record-Route with a user part (`$avp(RR_CUSTOM_USER_AVP)` = `mo`/`mt`), so in-dialog requests come back with `Route: <sip:mo@...>` or `<sip:mt@...>`. The P-CSCF tests `sip:mo@`, `sip:mt@` and `sip:term@`; the S-CSCF tests `sip:orig@` (the P-CSCF's Service-Route for originating requests).",
  },
  {
    name: "$nh(...)",
    summary: "Attributes of the next hop (`$du` if set, else the R-URI); `$nh(d)` is its host.",
    details:
      "pv module. The P-CSCF looks up `$sht(ipsec_clients=>$nh(d))`: only when the next hop is a UE that registered with IPsec does it call `ipsec_forward()`.",
  },
  /* ---------------------------------------------------------------- */
  /* Sockets and addresses                                             */
  /* ---------------------------------------------------------------- */
  {
    name: "$si",
    summary: "The source IP address of the message.",
    details:
      "pv module. For the P-CSCF this is the UE's address (inside the IPsec tunnel when one is up). It keys `ipban`, `failedauth`, `ipsec_clients`, `ue_access`, `ue_acc` and `wifi_bad_apn`, and is the UE address of the N5 registration session (`$T_req($si)` in a reply route). The S-CSCF compares it with `SMSC_SOURCE_IP`: a MESSAGE from the SMSC's address is an SMS for a phone, not one to relay to the SMSC.",
  },
  {
    name: "$sp",
    summary: "The source port of the message.",
    details: "pv module. Logged; the UE's port in the NAT-ping target when the UE has no IPsec.",
  },
  {
    name: "$pr",
    summary: "The transport protocol the message arrived on (`udp`, `tcp`, `tls`, `ws`...).",
    details:
      "pv module. The P-CSCF onreply_route[REGISTER_reply] chooses the NAT-ping record type (WITH_PING_UDP / WITH_PING_TCP / WITH_PING_TLS) from `$var(ue_pr) = $T_req($pr)`: the transport the UE's REGISTER arrived on. Route UE_ACCESS_RECORD keeps the same `$T_req($pr)` as the `<transport>` field of the UE's `ue_acc` record (the GUI shows it).\n\nIn that reply route `$pr` alone would be the transport of the I-CSCF's reply (UDP, or TCP when the forwarded REGISTER exceeded `udp_mtu` 1300), not the UE's; a UE on UDP could then get a TCP keepalive record. Earlier scripts made that mistake.",
  },
  {
    name: "$Ri",
    summary: "The local IP address the message was received on.",
    details:
      "pv module. Used by the PROMETHEUS route (`$Ri == \"127.0.0.1\"` together with `$Rp == PROM_PORT`), by the S-CSCF to build a Contact for a locally generated 403 to MESSAGE, and by the P-CSCF to record which local socket a UE pings from (`natpingfrom`).",
  },
  {
    name: "$Rp",
    summary: "The local port the message was received on.",
    details:
      "pv module. Separates the metrics listener (PROM_PORT) from the SIP listeners and, in the P-CSCF, is part of the NAT-ping source socket.",
  },
  {
    name: "$RAi",
    summary: "The advertised address of the receiving socket (or `$Ri` when none is advertised).",
    details: "pv module. Only logged (P-CSCF route[MT]).",
  },
  {
    name: "$RAp",
    summary: "The advertised port of the receiving socket (or `$Rp`).",
    details: "pv module. Only logged.",
  },
  /* ---------------------------------------------------------------- */
  /* Return codes, null                                                */
  /* ---------------------------------------------------------------- */
  {
    name: "$rc",
    summary: "The return code of the last function or route run (same as `$retcode` and `$?`).",
    details:
      "pv module. EasyIMS reads it right after `http_client_request_v2pk()`: there it is the HTTP status (201, 200, 204, 404...) or a value under 100 when curl failed. It is overwritten by the next function, so the scripts copy it at once (`$var(n5_rc) = $rc`).",
  },
  {
    name: "$retcode",
    summary: "The return code of the last function or route run (same as `$rc`).",
    details:
      "pv module. The P-CSCF switches on it after `Rx_AAR_Register()` (-1/-2: the AAR could not be sent, registration goes on without it); the S-CSCF tests `$retcode == -2` after `isc_from_as(\"term\")` (a retargeted request is treated as originating).",
  },
  {
    name: "$?",
    summary: "Short form of `$retcode`.",
    details:
      "The S-CSCF route[REGISTER] reads it after `ims_www_authenticate()`: -2 → 403, -3 → 400, -9 → re-synchronisation (`ims_www_resync_auth`), anything else → send a challenge.",
  },
  {
    name: "$null",
    summary: "The null value: compare against it to test for absence, assign it to delete.",
    details:
      "pv module. `$sht(t=>k) = $null` removes an htable item; `$du = $null` clears the destination. `$var()` cannot hold null (it reads back as 0), which is why the N5 routes test `{s.len}` and `\"0\"` instead.",
  },
  /* ---------------------------------------------------------------- */
  /* Transaction context (tmx)                                         */
  /* ---------------------------------------------------------------- */
  {
    name: "$T_req(...)",
    summary: "Evaluates a pseudo-variable against the transaction's request, from a reply or failure route.",
    details:
      "tmx module. In onreply/failure routes the message in hand is the reply; `$T_req(pv)` reads the original request instead. The P-CSCF uses it on the REGISTER reply for the UE's address and port (`$si`, `$sp`), the local socket (`$Ri`, `$Rp`), `$ct`, `$expires(min|max)`, `$hdr(Expires)`, `$hdr(Security-Client)`, `$hdr(Security-Verify)`, `$hdr(P-Access-Network-Info)`, `$hdr(Cellular-Network-Info)` and `$pr` (route UE_ACCESS_RECORD, the access record the GUI shows), `$tt`, and in MO/MT for the offer's `$sdp(body)`.",
  },
  {
    name: "$T_rpl(...)",
    summary: "Evaluates a pseudo-variable against the transaction's winning reply.",
    details: "tmx module. The P-CSCF logs `$T_rpl($ct)` (the Contact of the reply) in a failure route.",
  },
  {
    name: "$T_reply_reason",
    summary: "The reason phrase of the winning reply, in a failure route.",
    details:
      "tmx module. The S-CSCF failure_route[ONNET_failure] breaks out to the PSTN only on `604` with reason `HSS User Unknown`, which is how the I-CSCF reports a number the HSS does not know.",
  },
  /* ---------------------------------------------------------------- */
  /* Script variables                                                  */
  /* ---------------------------------------------------------------- */
  {
    name: "$var(...)",
    summary: "Private script variables of the worker process; they keep their value from one message to the next.",
    details:
      "pv module. Not shared between processes and not reset per message, so every route sets its `$var()`s before reading them; they cannot hold `$null` (a missing value reads as 0). EasyIMS uses them as route parameters and scratch space (\"In: $var(...); Out: $var(...)\" in the route comments). Main groups:\n\n- N5 call authorisation (P-CSCF MO/MT): `n5_body`, `n5_url`, `n5_method`, `headers`, `common_headers`, `result`, `n5_rc`, `n5_location`, `n5_app_session_id`, `n5_existing`, `n5_have_id`, `n5_do_auth`, `n5_qref*`, `media_components_body`, `ue_policy_authorization_*`.\n- N5 registration session and notifications: `n5r_*` (UE address, session id, expiry), `n5x_*` (reg-event NOTIFY parsing), `n5g_*` (reaper iterator), `n5n_*`, `n5f_*`, `n5d_*`, `n5e_*` (PCF notifications, session lookup, delete, call end), `n5_cid`/`n5_use`/`n5_from`/`n5_trace*` (SIP-trace reporting).\n- SDP and media ports: `req_sdp`, `rep_sdp`, `req_/rep_audio|video_rtp|rtcp_port`, `callee_*`, `tmp_m_audio`, `tmp_m_video`, `sdp_line`, `audio_bw_as`, `video_bw_as`, `current_media`.\n- IPsec and NAT ping: `sec_client`, `sec_verify`, `sc_port_c/s`, `sv_port_c/s`, `ouri`, `noalias`, `alias`, `i`.\n- UE access: `pani`, `pani_at`, `ue_ip`, `ue_nr` (route UE_ON_NR); `uaf_*` (a fact, route UE_ACCESS_FACT), `ur_*` (the record's fields, UE_ACCESS_REC_SPLIT / _JOIN), `uf_*` (UE_ACCESS_FORGET), `pa_*` (a packet core report, UE_ACCESS_POLICY), `rc_*` (UE_ACCESS_RECONCILE), `nu_*` (N5_REG_UNREGISTER).\n- Rx/RTP guards: `rx_reg`, `do_mo_aar`, `do_mt_aar`, `do_offer_manage`, `do_answer_manage`, `do_ast_answer_manage`, `ast_answer_key`.\n- Timing and memory: `start_secs`, `start_usecs`, `diff_ms`, `stat_add`, `time_now`, `n5_ms`, `used`.\n- S-CSCF: `u`, `eu`, `n`, `old` (number normalisation), `old_ruri`, `has_trf`, `ret`; online charging (WITH_RO): `ro_uri`, `ro_user`, `ro_ru`, `ro_ok`, `ro_ret`, `ro_rc`, `ro_cap`, `cc_ret`, and `code`, `reason` (route RO_REFUSED), `tag`, `f` (the out-of-credit warning).",
  },
  {
    name: "$avp(...)",
    summary: "Attribute-value pairs: per-message variables that travel with the SIP transaction into its reply and failure routes.",
    details:
      "usr_avp core / pv module. Unlike `$var()`, AVPs are bound to the transaction, so a value set on the request is still there in onreply/failure routes. Names used:\n\n- P-CSCF: `RR_CUSTOM_USER_AVP` (`mo`/`mt`, becomes the user part of Record-Route), `FTAG_CUSTOM_AVP`, `TTAG_CUSTOM_AVP`, `CALLID_CUSTOM_AVP` (dialog keys for `dlg_get`), `rtpproxy_offer_flags` / `rtpproxy_answer_flags` (rtpengine flags per transport: RTP/AVP, AVPF, SRTP, DTLS, ICE), `setid`, `extra_id`, `mline`, `sdp`, `n5_async_entry`, `s:aar_return_code` (set by ims_qos after the AAA).\n- I-CSCF: `s:uaa_return_code`, `lia_return_code` (set by ims_icscf).\n- S-CSCF: `alg` (auth algorithm), `eims_ruri`, `eims_onnet` (PSTN fallback), `s:cdr_dst_user`, `RR_CUSTOM_USER_AVP`, `i:20`, `s:saa_return_code`, `s:maa_return_code`, `s:cca_return_code`, `s:cca_result_code` (set by ims_registrar_scscf, ims_auth, ims_charging).\n\nThe `*_return_code` AVPs follow the IMS modules' convention: 1 success, -1 failure (the module usually has already replied), -2 error, 0 break.",
  },
  {
    name: "$xavp(...)",
    summary: "Extended AVPs: named lists of fields, `$xavp(name=>field)`; here the data a module hands to an event route.",
    details:
      "pv module. P-CSCF: `$xavp(ulpc=>...)` in event_route[ims_usrloc_pcscf:contact-removed] (the contact that stopped being registered: reason, aor, received_host, received_port, received_proto, state) and `$xavp(rxac=>...)` in event_route[ims_qos:access-change] (a RAR's access report: ue_ip, session_id, call_id, registration, actions, ip_can_type, rat_type, an_trusted, an_gw, uli). The modules set them just before the event route and remove them after.",
  },
  {
    name: "$dlg_var(...)",
    summary: "Variables stored on the current dialog (ims_dialog), shared by every request and reply of the call.",
    details:
      "ims_dialog module. Keys used:\n\n- P-CSCF: `offer_registered`, `answer_registered`, `ast_mo_answer_done` (each media offer/answer goes to rtpengine once; check-and-set under `sht_lock(rtp_manage_lock)`), `mo_aar_dispatched`, `mt_aar_dispatched` (Rx AAR sent once per call), `mt_callee_audio_rtp_port`, `mt_callee_video_rtp_port`, `real_ue_caller`.\n- S-CSCF: `pstn_target` (the PSTN R-URI saved before relay, restored for ACK/CANCEL that arrive with `mo`/`mt` as user).",
  },
  {
    name: "$dlg(...)",
    summary: "Attributes of the dialog selected by `dlg_get()`: `$dlg(h_entry)`, `$dlg(h_id)` (its hash coordinates).",
    details:
      "ims_dialog module. The P-CSCF reads them after `dlg_get()` to call the `dlg2.end_dlg` RPC through `jsonrpc_exec()`, which ends a call from a route that has no SIP message of the dialog (a PCF notification).",
  },
  {
    name: "$sht(...)",
    summary: "An item of a shared-memory hash table (htable module): `$sht(table=>key)`; assigning `$null` deletes it.",
    details:
      "htable module. Shared by all processes; items expire after the table's `autoexpire`. P-CSCF tables:\n\n- `ipban`, `failedauth`: anti-flood and failed-authentication counters by source IP (WITH_ANTIFLOOD / WITH_IPBLOCK).\n- `a`: `<Call-ID>::start_time` of a REGISTER, for the `register_time` statistic.\n- `serviceroutes`, `associateduris`: Service-Route and P-Associated-URI by Call-ID, re-added to a 200 OK that lacks them (WITH_IMS_HDR_CACHE).\n- `ue_access`: the access each UE (by IP) is on, 0 LTE (or another 3GPP access), 1 NR, 2 Wi-Fi; kept in the database across restarts.\n- `ue_acc`: what the GUI shows of each registered UE's access, UE IP → `2|<access>|<source>|<confirmed>|<changed>|<registered>|<expires>|<transport>|<IMPU>|<SIP at>|<policy source>|<policy at>|<policy access>|<IP-CAN type or accessType>|<RAT type>|<access gateway>|<ULI>|<Cellular-Network-Info>|<P-Access-Network-Info>` (routes UE_ACCESS_RECORD, UE_ACCESS_FACT), removed with the registration (UE_ACCESS_FORGET); `ue_acc_reg` and `ue_acc_stale` are route UE_ACCESS_RECONCILE's scratch tables.\n- `n5_unreg`: UEs whose N5 registration session ended, to de-register (route N5_REG_UNREGISTER).\n- `wifi_bad_apn`: Wi-Fi REGISTERs refused because they came from outside the declared UE pools, UE IP → `<first>|<last>|<count>|<IMPU>|<P-Access-Network-Info>` (route WIFI_POOL_CHECK, WITH_WIFI_POOL_CHECK).\n- `natping`, `natpingfail`, `natpingfrom`: NAT-ping targets, failure counts and source sockets (WITH_NATPING).\n- `ipsec_clients`: UE addresses that registered with IPsec; refilled from pcscf_location at start.\n- `n5_reg`: N5 registration sessions, UE address → `<appSessionId>;<REGISTER Call-ID>`, expiring with the registration and kept in the database across restarts (WITH_N5_REG).\n- `n5_gone`: sessions waiting to be deleted, appSessionId → `<registration|call>;<Call-ID>;<UE address>;<why>`, emptied by the rtimer route N5_REAPER.\n- `mo_/mt_call_id_to_call_app_session_and_ue_ip_map`: Call-ID → `<appSessionId>;<UE IP>;<From tag>;<To tag>` of each call's N5 session (the tags let a PCF notification end the call); `ue_ip_to_call_app_session_map` is declared but not used by the routes.\n- `n5_auth_dedup`: `mo::<Call-ID>` / `mt::<Call-ID>` → the CSeq that already ran N5 authorisation.\n- `rtp_manage_lock`: only used for `sht_lock()`.",
  },
  {
    name: "$shtex(...)",
    summary: "The expiry, in seconds, of one htable item; writing it restarts the item's lifetime.",
    details:
      "htable module. The P-CSCF sets `$shtex(n5_reg=>$var(n5r_ue))` to the granted registration time plus 60 s on every 200 OK, so the N5 registration session outlives the registration by a minute and then expires into event_route[htable:expired:n5_reg]. Routes UE_ACCESS_REC_JOIN and UE_ACCESS_RECORD do the same for `ue_acc` and `ue_access`: the UE's access lives as long as its registration plus a minute, instead of the table's `autoexpire`.",
  },
  {
    name: "$shtrecord(...)",
    summary: "`$shtrecord(key)` / `$shtrecord(value)`: the item that just expired, inside event_route[htable:expired:<table>].",
    details:
      "htable module. The P-CSCF logs expired NAT-ping records and queues an expired `n5_reg` item into `n5_gone` (split with `{s.select}`), because the expiry event runs in the htable timer with the slot locked and must not wait for the PCF; route N5_REAPER does the delete.",
  },
  {
    name: "$shtitkey(...)",
    summary: "The key at the current position of a named htable iterator.",
    details:
      "htable module. Used with `sht_iterator_start/next/end`: iterator `nat_iterator` walks the `natping` table (key = the UE's outbound URI), iterators `n5g` / `n5f` walk the N5 tables (`n5_gone`, `n5_reg`, the call maps: key = appSessionId, UE address or Call-ID).",
  },
  {
    name: "$shtitval(...)",
    summary: "The value at the current position of a named htable iterator.",
    details:
      "htable module. For `nat_iterator` it is the UE's Contact URI (the OPTIONS R-URI); for the N5 iterators it is the `;`-separated session record, split with `{s.select}`.",
  },
  {
    name: "$shv(...)",
    summary: "Shared variables: one value visible to every process.",
    details:
      "pv module. `$shv(trace_on)` mirrors `siptrace.status` (easyims-agent sets it when tracing is switched): the N5 trace routes send `hlog()` records only when it is 1. `$shv(preload_pcscf)` makes route preload_pcscf run once.",
  },
  {
    name: "$sel(...)",
    summary: "A select-framework value; here `$sel(cfg_get.system.shutdownmode)`.",
    details:
      "core select framework. `system.shutdownmode` is a custom configuration variable declared at the top of each CSCF script (default 0, changeable at run time with the `cfg.set_now_int` RPC). When it is above 0, REQINIT answers new requests (no To tag) with 503 `Server shutting down`.",
  },
  {
    name: "$stat(...)",
    summary: "A Kamailio statistic; here `$stat(free_size)` and `$stat(total_size)` of shared memory.",
    details:
      "pv module. REQINIT computes the percentage of shared memory in use and answers 503 `Server overloaded` above 95 %.\n\nAll three CSCFs compute `100 - free / (total / 100)`. The I-CSCF and S-CSCF used to compute `1 - free / total`, which in integer arithmetic is always 1 (or 0), so their overload 503 never triggered.",
  },
  {
    name: "$cfg(...)",
    summary: "Configuration-file context; `$cfg(route)` is the name of the route block running.",
    details:
      "corex module. Used in `log_prefix`, so every script log line names the route it came from.",
  },
  /* ---------------------------------------------------------------- */
  /* Time                                                              */
  /* ---------------------------------------------------------------- */
  {
    name: "$TV(...)",
    summary: "The current time: `$TV(s)` seconds, `$TV(u)` the microseconds part, `$TV(Sn)` \"seconds.microseconds\" as text.",
    details:
      "pv module. The P-CSCF stores `$TV(Sn)` at the first REGISTER of a Call-ID and computes the registration time on the 200 OK; the N5 routes take the milliseconds from `$TV(u)` for the `3gpp-sbi-sender-timestamp` header.",
  },
  {
    name: "$TS",
    summary: "The Unix time (seconds) at which this Kamailio instance started.",
    details:
      "pv module. The P-CSCF's event_route[htable:mod-init] stores it in `$shv(n5_reg_loaded)`: htable loads `n5_reg` from the database during the start, so it is the time the saved entries were loaded and every row that had expired by then was skipped.",
  },
  {
    name: "$Ts",
    summary: "The current Unix time, in seconds.",
    details:
      "pv module. Not to be confused with `$TS` (the time Kamailio started). The P-CSCF's Wi-Fi routes write it into their records: route UE_ACCESS_RECORD as the `<updated>` time of the `ue_acc` record and, plus the registration's lifetime, as its `<expires>` time; route WIFI_POOL_CHECK as the `<first>` and `<last>` times of a `wifi_bad_apn` record. The GUI reads them as Unix seconds.",
  },
  {
    name: "$utimef(...)",
    summary: "The current UTC time formatted with a strftime format.",
    details:
      "pv module. The N5 routes format `%a, %d %b %Y %H:%M:%S` and append milliseconds and `GMT` for the SBI `3gpp-sbi-sender-timestamp` header (TS 29.500 5.2.2.2).",
  },
  {
    name: "$_s(...)",
    summary: "Evaluates a format string with pseudo-variables in it and returns the text.",
    details:
      "pv module. Used to build the SBI sender timestamp from `$utimef(...)` and the millisecond string in one value.",
  },
  /* ---------------------------------------------------------------- */
  /* Module-specific variables                                         */
  /* ---------------------------------------------------------------- */
  {
    name: "$pcscf_asserted_identity",
    summary: "The default public identity of the UE's registered contact, found by the last registration lookup on this message.",
    details:
      "ims_registrar_pcscf module. Set as a side effect of the contact lookup done by `pcscf_is_registered()` / `pcscf_assert_identity()` for the same message (the contact's public identity flagged as default). The P-CSCF route[MO] puts it in `P-Asserted-Identity` when the UE sent neither a usable P-Preferred-Identity nor a From that matches a registered identity.",
  },
  {
    name: "$uac_req(...)",
    summary: "The request the uac module builds and sends with `uac_req_send()`, and the result in event_route[uac:reply].",
    details:
      "uac module. The NAT-ping route fills `method` (OPTIONS), `ruri` and `turi` (the UE's Contact), `furi` (PCSCF_URL), `ouri` (the outbound URI: the UE's received address and transport), `sock` (the local socket from `natpingfrom`) and `evroute` = 1. In event_route[uac:reply], `evtype` is 1 when a reply arrived and 2 on failure or timeout, `evcode` the status: anything but a 200 counts as a failed ping, and after more than 10 the UE is unregistered.",
  },
  {
    name: "$dbr(...)",
    summary: "Rows of an sqlops result: `$dbr(name=>rows)`, `$dbr(name=>[row,column])`.",
    details:
      "sqlops module. The P-CSCF reads result `resultset` (aor, received address, port, protocol of pcscf_location) to rebuild the NAT-ping table after a restart, and result `ipsecc` (UE addresses with an IPsec security type) to refill `ipsec_clients` in event_route[core:worker-one-init].",
  },
  {
    name: "$httprhdr(...)",
    summary: "A header of the last HTTP response received by http_client.",
    details:
      "http_client module. The N5 routes read `$httprhdr(Location)` from a 201 Created: the last path segment is the PCF's appSessionId, kept for later PATCH and delete.",
  },
  {
    name: "$nghttp2(...)",
    summary: "The HTTP/2 request in event_route[nghttp2:request]: `method`, `path`, `srcip`, `data` (the body).",
    details:
      "nghttp2 module (built by EasyIMS with the P-CSCF modules). The P-CSCF's PCF-notification listener accepts only POST to `.../terminate` or `.../notify`, reads the JSON body from `$nghttp2(data)` and answers with `nghttp2_reply()`.",
  },
  {
    name: "$jsonrpl(...)",
    summary: "The reply of the last `jsonrpc_exec()`: `$jsonrpl(code)`, `$jsonrpl(text)`, `$jsonrpl(body)`.",
    details:
      "jsonrpcs module. The P-CSCF checks `$jsonrpl(code) == 200` after asking `dlg2.end_dlg` to end a call the PCF reported gone.",
  },
  {
    name: "$sdpitval(...)",
    summary: "The current line of a named SDP line iterator.",
    details:
      "sdpops module. rtp.cfg walks the SDP with iterator `mlineit` and replaces the first `a=inactive` with `a=sendrecv` on initial INVITEs from UEs that put media on hold during precondition setup.",
  },
  /* ---------------------------------------------------------------- */
  /* Transformations                                                   */
  /* ---------------------------------------------------------------- */
  {
    name: "{s.select,...}",
    summary: "`{s.select,index,separator}`: the index-th field of a string split on a separator (negative index counts from the end).",
    details:
      "Splits the N5 records (`appSessionId;Call-ID;...` with `;`), the REGISTER start time (`sec.usec` with `.`), SDP lines on spaces (port of `m=` lines, address of `c=` lines) and the codec list of an m-line. Wi-Fi calling: `$(tu{s.select,0,;})` is the To URI without its parameters, and route WIFI_POOL_CHECK reads the first-seen time (field 0) and the count (field 2) of a `wifi_bad_apn` record with `|`.",
  },
  {
    name: "{s.replace,...}",
    summary: "`{s.replace,match,repl}`: the text with every occurrence of `match` replaced by `repl` (plain text, not a regular expression).",
    details:
      "Route UE_ACCESS_RECORD writes the REGISTER's Cellular-Network-Info with `{s.replace,|,/}`: the `ue_acc` record separates its fields with `|`, so any `|` in the header (none is expected) becomes `/` and cannot shift the fields after it.",
  },
  {
    name: "{s.substr,...}",
    summary: "`{s.substr,offset,length}`: part of a string; length 0 means to the end.",
    details:
      "Strips prefixes: `b=AS:` from bandwidth lines, `+` or the international/trunk prefix from dialled numbers in NORMALISE_RURI.",
  },
  {
    name: "{s.len}",
    summary: "The length of a string.",
    details:
      "The N5 routes use `{s.len} > 0` as a presence test, because a `$var()` cannot hold `$null`; the S-CSCF tests the auth algorithm the same way.",
  },
  {
    name: "{s.int}",
    summary: "The leading integer of a string.",
    details: "Turns SDP port fields and codec numbers into numbers for comparisons.",
  },
  {
    name: "{s.tolower}",
    summary: "The string in lower case.",
    details: "Case-insensitive comparisons: the auth algorithm (`akav1-md5`) and the destination transport.",
  },
  {
    name: "{re.subst,...}",
    summary: "`{re.subst,/regex/replacement/flags}`: regular-expression substitution (flags `g` all, `i` ignore case, `s` multiline).",
    details:
      "Used for header and URI clean-up: removing `;transport=` from the R-URI, `sec-agree` from Require/Proxy-Require, `precondition` from Require/Supported, `ck=`/`ik=` from WWW-Authenticate, `tel:` → `sip:`, `phone-context` rewriting, separator stripping in numbers, extracting `port-c`/`port-s` from Security-Client/Verify and the appSessionId from a Location URL.",
  },
  {
    name: "{line.count}",
    summary: "The number of lines in a multi-line string.",
    details: "Loops over the request and reply SDP in the P-CSCF MO/MT media-port code.",
  },
  {
    name: "{line.at,...}",
    summary: "`{line.at,n}`: line n of a multi-line string.",
    details: "Reads the SDP line by line in the MO/MT media-port code.",
  },
  {
    name: "{line.sw,...}",
    summary: "`{line.sw,prefix}`: the first line that starts with the prefix.",
    details: "Finds `m=audio`, `m=video`, `c=IN` and `a=fmtp:<codec>` lines in an SDP.",
  },
  {
    name: "{nameaddr.uri}",
    summary: "The URI of a name-addr value (`\"Name\" <uri>;params` → `uri`).",
    details:
      "Gets the bare URI out of Contact, P-Route and the `+g.3gpp.trf` Feature-Caps value, and out of the stored aor when the NAT-ping table is preloaded.",
  },
  {
    name: "{tobody.uri}",
    summary: "The URI of a To-style header body.",
    details:
      "Gets the URI from From (for `pcscf_assert_identity` and P-Asserted-Identity) and from Contact.",
  },
  {
    name: "{tobody.params}",
    summary: "The header parameters after the URI of a To-style body (e.g. Contact feature tags).",
    details: "Only in the P-CSCF WITH_SBC blocks (inactive in EasyIMS): copies Contact parameters into a C-Params header.",
  },
  {
    name: "{param.value,...}",
    summary: "`{param.value,name}`: the value of a parameter in a `;`-separated list.",
    details:
      "The S-CSCF route[PSTN] reads `+g.3gpp.trf` from Feature-Caps to send a call through a Transit and Roaming Function when one is named.",
  },
  {
    name: "{uri.host}",
    summary: "The host part of a URI.",
    details: "NAT-ping bookkeeping (host of the outbound URI), the TRF host, a contact's host.",
  },
  {
    name: "{uri.user}",
    summary: "The user part of a URI.",
    details: "The TAS takes the conference ID from a conference URI (`$(ru{uri.user})`) to remember which conference a joining call belongs to.",
  },
  {
    name: "{uri.port}",
    summary: "The port of a URI.",
    details: "NAT-ping: the UE port passed to `pcscf_unregister()` / `ipsec_destroy_by_contact()` after failed pings.",
  },
  {
    name: "{uri.transport}",
    summary: "The `transport` parameter of a URI.",
    details: "NAT-ping: chooses the alias protocol number (tcp 2, tls 3, else udp 1) of the contact to unregister.",
  },
  {
    name: "{uri.params}",
    summary: "All parameters of a URI as one string.",
    details: "The S-CSCF appends the original R-URI parameters (`$(ou{uri.params})`) to a rewritten PSTN/TRF R-URI.",
  },
  {
    name: "{s.corehash,...}",
    summary: "`{s.corehash,size}`: the number Kamailio core_hash() gives the text, reduced to 0..size-1 (size is a power of two): the hash-table slot the text falls into.",
    details: "N5 call end: the Call-ID hashed with DLG_HASH_SIZE gives the ims_dialog hash entry of the call, which the dlg2.end_dlg RPC needs (Kamailio 6.0.5 pv_trans.c TR_S_COREHASH).",
  },
  {
    name: "{s.encode.hexa}",
    summary: "The text written as hexadecimal digits, two per byte (e.g. \"ab\" becomes \"6162\").",
    details: "Makes a Call-ID or IMPU safe to put in an N5 notification URL path; the notification handler turns it back with {s.decode.hexa}.",
  },
  {
    name: "{s.decode.hexa}",
    summary: "Turns hexadecimal digits back into the original text (the reverse of {s.encode.hexa}).",
  },
  {
    name: "{s.trim}",
    summary: "The text without spaces, tabs and line breaks at its start and end.",
  },
  {
    name: "{s.unescape.user}",
    summary:
      "The text with URI escapes undone the way a SIP URI's user part is escaped: `%23` becomes `#`, `%2A` becomes `*`. The S-CSCF applies it to the dialled number before the charging exemptions and the identity charged, so `*99%23` and `*99#` are the same number.",
  },
];
