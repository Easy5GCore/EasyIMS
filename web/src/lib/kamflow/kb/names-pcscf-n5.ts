// P-CSCF N5 (Npcf_PolicyAuthorization, TS 29.514) and 5G access code: the
// variables, hash tables, iterators, JSON paths, regexes and statistic of the
// N5 routes (registration session, MO/MT call sessions, PCF notifications,
// N5_REAPER, the N5 trace). The UE access helpers (UE_ON_NR, UE_ACCESS_*,
// Wi-Fi calling) are in names-pcscf-access.ts.
import type { NameDoc } from "./types.ts";

const P = "pcscf";
const SETUP = "IMS setup";
const N5_ON =
  SETUP +
  " → Packet core → N5 to the PCF (5G) switch (site `n5.enabled`, off by default)";
const N5_REG_ON =
  SETUP +
  " → Packet core → N5 to the PCF (5G) → Signalling session at registration (site `n5.registration_session`, on by default; needs N5 on)";

export const pcscfN5Names: NameDoc[] = [
  /* ---------------------------------------------------------------- */
  /* Hash tables                                                        */
  /* ---------------------------------------------------------------- */
  {
    type: "htable",
    name: "n5_reg",
    component: P,
    summary:
      "The N5 application session of each registered UE's IMS signalling: UE address => `<appSessionId>;<REGISTER Call-ID>;<registered public identity>`.",
    details:
      "Written by route N5_REG_SIGNALLING on the 200 OK of a REGISTER (created after the PCF's 201, rewritten on each re-registration) and removed on de-registration, by N5_REG_NOTIFY (network de-registration) and by N5_SESSION_GONE (the PCF ended it). Each entry's expiry is set with `$shtex` to the granted registration time plus 60 s (`autoexpire=UE_REGISTRATION_EXPIRES` otherwise); when it expires, event_route[htable:expired:n5_reg] queues the delete in `n5_gone`. Saved to its own database table `n5_reg` at shutdown and every 15 s when it changed (route N5_REG_SAVE), and reloaded at start with the expiry (`dbmode=1`, `db_expires`), so a restarted (or killed) P-CSCF still deletes and recognises its sessions; route N5_REG_SWEEP queues the deletes of the entries that expired while it was down. N5_FIND_SESSION looks notifications up in it (by key, or by appSessionId with iterator `n5f`). Only with WITH_N5_REG.",
    setting: N5_REG_ON,
    ref: "TS 29.514 4.2.6.7",
  },
  {
    type: "htable",
    name: "n5_gone",
    component: P,
    summary:
      "The queue of N5 application sessions to delete at the PCF: appSessionId => `<registration|call>;<Call-ID>;<UE address>;<why>`.",
    details:
      "Filled where waiting for the PCF is not allowed: event_route[htable:expired:n5_reg] (registration expired), route N5_REG_NOTIFY (network de-registration) and route N5_SESSION_GONE (the PCF terminated a session or reported its resources lost, from event_route[nghttp2:request]). Route N5_REAPER (rtimer, its own process, every 10 s) takes up to 20 entries per run, removes each and sends the delete (route N5_DELETE). In memory only (`size=4;autoexpire=3600`): an entry not handled within an hour is dropped.",
    setting: N5_ON,
  },
  {
    type: "htable",
    name: "n5_auth_dedup",
    component: P,
    summary:
      "Stops the same reply from being N5-authorized twice: `mo::<Call-ID>` or `mt::<Call-ID>` => the CSeq number of the last reply the leg sent an N5 authorization for.",
    details:
      "Checked and set under `sht_lock` at the start of MO_/MT_N5_CALL_PCF_POLICY_AUTH: when the stored CSeq equals the reply's `$cs` the route returns without contacting the PCF. A call looping through this P-CSCF twice (both UEs here, ims_dialog `detect_spirals=0`) ran the route twice for one 183, and the second run PATCHed the session with relay-to-relay filters. Keyed by CSeq, so a re-INVITE or UPDATE still gets its own PATCH. A htable and not a `$dlg_var` on purpose: with two identical dialogs the dialog lookup is not reliable. `size=8;autoexpire=300` (5 minutes), memory only.",
    setting: N5_ON,
  },
  {
    type: "htable",
    name: "mo_call_id_to_call_app_session_and_ue_ip_map",
    component: P,
    summary:
      "The N5 application session of each call's originating leg: Call-ID => `<appSessionId>;<UE IP>;<From tag>;<To tag>`.",
    details:
      "Stored by MO_N5_CALL_PCF_POLICY_AUTH after the PCF answers 201 to the POST (the id is the last segment of the Location header); read there again so a re-INVITE or UPDATE PATCHes the same session; read and removed by MO_N5_CALL_PCF_POLICY_AUTH_DELETE (BYE, CANCEL, error replies), removed when a PATCH fails (then a new POST) and by N5_SESSION_GONE when the PCF ends the session. N5_FIND_SESSION finds notifications in it (path `/n5/mo/<hex Call-ID>/...` or by appSessionId); the dialog tags let N5_END_CALL end the call. `size=8;autoexpire=UE_REGISTRATION_EXPIRES`, memory only.",
    setting: N5_ON,
  },
  {
    type: "htable",
    name: "mt_call_id_to_call_app_session_and_ue_ip_map",
    component: P,
    summary:
      "The N5 application session of each call's terminating leg: Call-ID => `<appSessionId>;<UE IP>;<From tag>;<To tag>`.",
    details:
      "The MT twin of `mo_call_id_to_call_app_session_and_ue_ip_map`: stored by MT_N5_CALL_PCF_POLICY_AUTH after a 201 to the POST, reused for PATCH on re-INVITE/UPDATE, read and removed by MT_N5_CALL_PCF_POLICY_AUTH_DELETE, removed on a failed PATCH and by N5_SESSION_GONE. Notifications for it come on `/n5/mt/<hex Call-ID>/...`. `size=8;autoexpire=UE_REGISTRATION_EXPIRES`, memory only.",
    setting: N5_ON,
  },
  {
    type: "htable",
    name: "ue_ip_to_call_app_session_map",
    component: P,
    summary:
      "Declared for a UE IP => call application session mapping (`autoexpire=UE_REGISTRATION_EXPIRES`), but no route reads or writes it: the call sessions are kept by Call-ID in the mo_/mt_call_id_to_call_app_session_and_ue_ip_map tables.",
  },

  /* ---------------------------------------------------------------- */
  /* Iterators                                                          */
  /* ---------------------------------------------------------------- */
  {
    type: "iterator",
    name: "n5f",
    component: P,
    summary:
      "Route N5_FIND_SESSION's walk over `n5_reg`, then the MO and MT call tables, looking for the entry whose first field (the appSessionId) is the notification's `$var(n5n_id)`.",
    details:
      "Used only when the notifUri's path did not lead to the session; a linear search (notifications are rare). Ended with `sht_iterator_end` after each table.",
  },
  {
    type: "iterator",
    name: "n5g",
    component: P,
    summary:
      "Route N5_REAPER's look at `n5_gone`: it takes the first entry only and ends the iterator at once, so no htable slot stays locked while the PCF answers the delete.",
  },
  {
    type: "iterator",
    name: "n5x",
    component: P,
    summary:
      "Route N5_REG_NOTIFY's walk over `n5_reg`, collecting the UE addresses whose registered public identity (third field) is one of the terminated registrations in the reg-event NOTIFY.",
  },

  /* ---------------------------------------------------------------- */
  /* JSON paths, HTTP header, statistic                                 */
  /* ---------------------------------------------------------------- */
  {
    type: "json",
    name: "termCause",
    component: P,
    summary:
      "The `termCause` of the PCF's TerminationInfo (POST {notifUri}/terminate): why the PCF ends the application session, e.g. `PDU_SESSION_TERMINATION` or `ALL_SDF_DEACTIVATION`. Only logged and kept as the reason; Open5GS 2.8 sends the termination without a body.",
    ref: "TS 29.514 5.6.3.10",
  },
  {
    type: "json",
    name: "evNotifs[*].event",
    component: P,
    summary:
      "The `event` of each entry of an EventsNotification's `evNotifs` array (POST {notifUri}/notify), read one index at a time (up to 10) into `$var(n5n_ev)` and handled by route N5_EVENT.",
    ref: "TS 29.514 5.6.2.11",
  },
  {
    type: "json",
    name: "ratType",
    component: P,
    summary:
      "The `ratType` of an EventsNotification (sent with ACCESS_TYPE_CHANGE when applicable): the UE's new radio access, e.g. `NR`, `EUTRA` or `WLAN` (TS 29.571 RatType). Route N5_ACCESS_FACT counts the non-3GPP RAT types (`WLAN`, `VIRTUAL`, `TRUSTED_N3GA`, `TRUSTED_WLAN`, `WIRELINE...`) as Wi-Fi, `NR` and the `NR_...` types as NR, any other 3GPP RAT type as LTE.",
    ref: "TS 29.514 5.6.2.9",
  },
  {
    type: "json",
    name: "resUri",
    component: P,
    summary:
      "The `resUri` of a TerminationInfo: the URI of the application session the PCF ends (`.../app-sessions/{appSessionId}`), used to find the session when the path does not name it.",
  },
  {
    type: "json",
    name: "evSubsUri",
    component: P,
    summary:
      "The `evSubsUri` of an EventsNotification: the URI of the events subscription (`.../app-sessions/{appSessionId}/events-subscription`), used to find the session when the path does not name it.",
  },
  {
    type: "httpheader",
    name: "Location",
    component: P,
    summary:
      "The Location header of the PCF's `201 Created`: the URI of the new application session, `.../npcf-policyauthorization/v1/app-sessions/{appSessionId}`. Its last path segment is the appSessionId the P-CSCF stores to PATCH and delete the session later.",
    details:
      'Read with `$httprhdr(Location)` (http_client `response_headers` 1) after a POST in N5_REG_SIGNALLING and MO_/MT_N5_CALL_PCF_POLICY_AUTH, and copied into the trace record by N5_TRACE_RSP. A missing header reads as `$null`, which a `$var` stores as 0: the scripts test for `"0"`.',
    ref: "TS 29.514 4.2.2.2",
  },
  {
    type: "stat",
    name: "n5_auth_failed",
    component: P,
    summary:
      "Counter of N5 call authorizations that failed: the PCF answered anything but 200/201 to the POST or PATCH, or it was not reached (a curl error). The call goes on without dedicated QoS.",
    details:
      "Incremented in the default branch of MO_/MT_N5_CALL_PCF_POLICY_AUTH. Prometheus reads it as `kamailio_script_n5_auth_failed` for the Overview's error count.",
  },
  {
    type: "stat",
    name: "n5_signalling_lost",
    component: P,
    summary:
      "Counter of lost signalling paths: the PCF sent FAILED_RESOURCES_ALLOCATION for a UE's registration session (the resources of its SIP signalling are gone). The P-CSCF then deletes that session; the UE's next REGISTER creates a new one.",
    details:
      'Incremented in N5_EVENT. The Health page shows it on the P-CSCF as "N5 signalling lost" (since the P-CSCF started); Prometheus reads it as `kamailio_script_n5_signalling_lost`, counted in the Overview\'s N5 errors.',
    ref: "TS 29.514 4.2.5.10",
  },

  /* ---------------------------------------------------------------- */
  /* AVP and dialog variables                                           */
  /* ---------------------------------------------------------------- */
  {
    type: "avp",
    name: "n5_async_entry",
    component: P,
    summary:
      "Set to 1 by route MT_aar_reply just before it falls back to MT_N5_CALL_PCF_POLICY_AUTH: the N5 route then runs in the asynchronous Rx (Diameter) continuation.",
    details:
      "MT_N5_CALL_PCF_POLICY_AUTH skips `msg_apply_changes()` when it is 1: on the restored message of an async continuation it corrupted memory and aborted the route before the N5 request. The price is that N5 then reads the SDP ports from before rtpengine's rewrite. A transaction AVP.",
    phrase: "the N5 route was entered from the asynchronous Rx callback",
    values: {
      "1": "entered from the asynchronous Rx AAR callback (MT_aar_reply)",
    },
  },
  {
    type: "dlgvar",
    name: "mt_callee_audio_rtp_port",
    component: P,
    summary:
      "The callee UE's own audio RTP port (from the first `m=audio` line of its reply SDP), saved per dialog in MT_reply / MT_indialog_reply before rtpengine rewrites the SDP.",
    details:
      "Read by MT_N5_CALL_PCF_POLICY_AUTH as `$var(callee_audio_rtp_port)`, the UE-side port of the audio flow filters sent to the PCF. Updated by each later reply with SDP.",
  },
  {
    type: "dlgvar",
    name: "mt_callee_video_rtp_port",
    component: P,
    summary:
      "The callee UE's own video RTP port (from the first `m=video` line of its reply SDP), saved per dialog before rtpengine rewrites the SDP.",
    details:
      "Read by MT_N5_CALL_PCF_POLICY_AUTH as `$var(callee_video_rtp_port)` for the video flow filters.",
  },

  {
    type: "shv",
    name: "trace_on",
    component: P,
    summary:
      "The script's copy of the SIP trace state (`siptrace.status`): 1 while tracing is on. Routes N5_TRACE_REQ/RSP report N5 traffic with `hlog()` only when it is 1, because `hlog()` sends whatever the status.",
    details:
      "A shared variable (all processes). Starts as 1 or 0 with CAPTURE_TRACE_ON (`shvset`); easyims-agent sets it with `pv.shvSet` whenever it switches or checks `siptrace.status`.",
    phrase: "SIP tracing is on",
    values: {
      "1": "tracing is on: report N5 to the trace",
      "0": "tracing is off",
    },
    setting: "SIP trace → Start tracing",
  },

  /* ---------------------------------------------------------------- */
  /* UE address (UE access helpers and N5 calls)                        */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "ue_ip",
    component: P,
    summary:
      "The UE's IP address. In UE_ACCESS_FROM_MSG / UE_ACCESS_FROM_TREQ: the source address of the UE's message (the `ue_access` key, read by UE_ON_NR and logged by WIFI_CALL_QOS). In MO_/MT_N5_CALL_PCF_POLICY_AUTH: the host of the UE's Contact, sent as `ueIpv4` and used as the UE end of every flow filter.",
    details:
      "MO: the Contact of the request (`$T_req($ct)`, the calling UE). MT: the Contact of the reply (the called UE). Also stored as the second field of the call's entry in the mo_/mt_ call tables.",
  },

  /* ---------------------------------------------------------------- */
  /* Shared N5 request / trace state                                    */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "n5_method",
    component: P,
    summary:
      "The HTTP method of the current N5 request: `POST` (create, delete, or a PCF notification) or `PATCH` (update an existing call session).",
    details:
      "Set before each request; read by N5_TRACE_REQ/RSP for the trace and, in MO_/MT_N5_CALL_PCF_POLICY_AUTH, to retry a failed PATCH as a POST and to store the new session only after a POST.",
    phrase: "the N5 request method",
    values: {
      POST: "create a session (or `.../delete`, or a PCF notification)",
      PATCH: "update the call's existing application session",
    },
  },
  {
    type: "var",
    name: "n5_url",
    component: P,
    summary:
      "The URL of the current N5 request: `http://SCP_BIND_IP:SCP_BIND_PORT/npcf-policyauthorization/v1/app-sessions[/<id>[/delete]]` through the SCP, or the P-CSCF's own notification URL for a PCF notification (trace only).",
    setting:
      SETUP + " → Packet core → N5 to the PCF (5G) → SCP address / SCP port",
  },
  {
    type: "var",
    name: "n5_body",
    component: P,
    summary:
      "The JSON body of the current N5 request (empty for a delete), as reported to the SIP trace by N5_TRACE_REQ.",
  },
  {
    type: "var",
    name: "n5_rc",
    component: P,
    summary:
      "The HTTP status of the last N5 request (`$rc` of http_client_request_v2pk), or a curl error code under 100 when the SCP/PCF was not reached.",
    details:
      "201 = session created (POST), 200 = updated (PATCH) or deleted with events, 204 = deleted, 404 = unknown or already gone, 405 = wrong method/URL for a delete. Set to 204 in event_route[nghttp2:request] for the trace of the P-CSCF's own answer to a notification.",
    phrase: "the PCF's HTTP status",
    valuesAs: "httpcode",
  },
  {
    type: "var",
    name: "n5_cid",
    component: P,
    summary:
      "The Call-ID an N5 exchange is traced under (`hlog()` correlation): the call's Call-ID, the REGISTER's Call-ID for a registration session, or `n5:<id>` / `n5:<path>` for a notification about a session the P-CSCF does not know.",
    phrase: "the Call-ID of the N5 exchange",
  },
  {
    type: "var",
    name: "n5_use",
    component: P,
    summary:
      "What the N5 exchange is for, shown in the trace (`x-easyims-n5`) and the logs: `registration`, `call`, or `unknown` (a notification for an unknown session).",
    phrase: "the kind of N5 session",
    values: {
      "": "not known yet (replaced by `unknown`)",
      registration: "a UE's IMS signalling session",
      call: "a call's media session",
      unknown: "a notification for a session the P-CSCF does not know",
    },
  },
  {
    type: "var",
    name: "n5_from",
    component: P,
    summary:
      "The PCF's address when the traced N5 request is a notification it sent; empty (or never set, reading 0) for the P-CSCF's own requests. When set, N5_TRACE_FROM adds an `x-easyims-from` line so the trace shows the request coming in.",
    phrase: "the sender of the traced N5 request",
  },
  {
    type: "var",
    name: "n5_trace",
    component: P,
    summary:
      "The text of one N5 trace record sent with `hlog()`: the request line, SBI headers and JSON body (N5_TRACE_REQ), or the status line, `x-easyims-*` lines, Location and body of the answer (N5_TRACE_RSP).",
    details:
      "Only built when CAPTURE_NODE is defined and `$shv(trace_on)` is 1.",
  },
  {
    type: "var",
    name: "n5_trace_from",
    component: P,
    summary:
      "`\\r\\nx-easyims-from: <PCF address>` when the traced request came from the PCF, else empty; appended to the trace record by N5_TRACE_REQ/RSP.",
  },
  {
    type: "var",
    name: "n5_trace_loc",
    component: P,
    summary:
      "The Location header of a `201` answer, added to the N5 trace record as `location:` (N5_TRACE_RSP).",
    phrase: "the Location of the created session",
  },
  {
    type: "var",
    name: "headers",
    component: P,
    summary:
      "The HTTP request headers of the current N5 request, one per line (CRLF between, none after the last): the SBI headers (`3gpp-sbi-discovery-target-nf-type: PCF`, `accept`, `3gpp-sbi-max-rsp-time`, `3gpp-sbi-discovery-service-names: npcf-policyauthorization`, `3gpp-sbi-sender-timestamp`) with `Content-Type` in front when a body is sent.",
    details:
      "Built by N5_SBI_HEADERS (or inline in the MO/MT routes from `$var(common_headers)`): `application/json` for a POST create, `application/merge-patch+json` for a PATCH, no Content-Type for a delete. Passed to `http_client_request_v2pk` and reported to the trace. In event_route[nghttp2:request] it is only `content-type: application/json`, for the trace of the PCF's notification.",
    ref: "TS 29.500 5.2.3",
  },
  {
    type: "var",
    name: "common_headers",
    component: P,
    summary:
      "The SBI request headers shared by the POST and the PATCH of MO_/MT_N5_CALL_PCF_POLICY_AUTH (no Content-Type); `$var(headers)` is Content-Type plus these.",
  },
  {
    type: "var",
    name: "result",
    component: P,
    summary:
      "The body of the PCF's answer to the last N5 request (http_client's result variable): the JSON of the created/updated session, or a problem+json error. Logged and reported to the trace.",
    details:
      "N5_TRACE_REQ empties it before each request, because http_client leaves it unchanged when the answer has no body it returns (5xx, no answer).",
  },
  {
    type: "var",
    name: "time_now",
    component: P,
    summary:
      "The value of the `3gpp-sbi-sender-timestamp` header: the current UTC time with milliseconds, e.g. `Mon, 07 Dec 2026 10:15:30.042 GMT`.",
    ref: "TS 29.500 5.2.3.3.2",
  },
  {
    type: "var",
    name: "n5_ms",
    component: P,
    summary:
      "The milliseconds of the current second (`$TV(u) / 1000`), for the SBI sender timestamp.",
  },
  {
    type: "var",
    name: "n5_ms_s",
    component: P,
    summary:
      "`$var(n5_ms)` padded to three digits (`007`, `042`, `123`) for the SBI sender timestamp.",
  },

  /* ---------------------------------------------------------------- */
  /* Registration session (N5_REG_SIGNALLING, N5_REG_NOTIFY)            */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "n5r_ue",
    component: P,
    summary:
      "The registering UE's address (`$T_req($si)`, the REGISTER's source): the key of its `n5_reg` entry, its `ueIpv4`/`ueIpv6` and, hex-encoded, part of its notifUri.",
  },
  {
    type: "var",
    name: "n5r_impu",
    component: P,
    summary:
      "The registered public identity: the To URI without its parameters. Stored as the third field of the UE's `n5_reg` entry, so a reg-event NOTIFY that lists only the identity finds the UE.",
  },
  {
    type: "var",
    name: "n5r_val",
    component: P,
    summary:
      "The UE's `n5_reg` entry as read (`<appSessionId>;<Call-ID>;<identity>`); 0 when there is none (a `$var` stores a missing entry as 0).",
    details: "Also used by N5_REG_NOTIFY for each de-registered UE address.",
    phrase: "the stored registration session",
  },
  {
    type: "var",
    name: "n5r_cand",
    component: P,
    summary:
      "The appSessionId in the stored `n5_reg` entry (its first field), trusted only when not empty and not `0`.",
    phrase: "the stored appSessionId",
  },
  {
    type: "var",
    name: "n5r_id",
    component: P,
    summary:
      "The appSessionId of the UE's registration session: the stored one, or the one from the Location of the PCF's 201; `0` means none (Open5GS ids are never 0).",
    phrase: "the registration session's appSessionId",
  },
  {
    type: "var",
    name: "n5r_have",
    component: P,
    summary:
      "Whether the UE already has a registration session in `n5_reg`: 1 yes, 0 no.",
    phrase: "the UE already has a registration session",
    values: {
      "1": "a session is stored: delete it (de-registration) or keep it (re-registration)",
      "0": "no stored session: create one",
    },
  },
  {
    type: "var",
    name: "n5r_exp",
    component: P,
    summary:
      "How long the UE's `n5_reg` entry lives, in seconds: the 200 OK's granted expiry (else the REGISTER's, else UE_REGISTRATION_EXPIRES) plus 60, so a late refresh does not lose the session.",
    phrase: "the registration expiry",
  },
  {
    type: "var",
    name: "n5r_addr",
    component: P,
    summary:
      'The UE-address member of the create request: `"ueIpv6": "<addr>"` when the address has a colon, else `"ueIpv4": "<addr>"`.',
  },
  {
    type: "var",
    name: "n5r_notif",
    component: P,
    summary:
      "The registration session's own notifUri, `http://N5_BIND_IP:N5_BIND_PORT/n5/reg/<hex UE address>`: the PCF's notifications for it then name the UE in their path (event_route[nghttp2:request]).",
    setting: SETUP + " → Packet core → N5 to the PCF (5G) → P-CSCF HTTP/2 port",
  },
  {
    type: "var",
    name: "n5r_loc",
    component: P,
    summary:
      "The Location header of the PCF's 201 to the registration session's POST; its last path segment is the appSessionId.",
    phrase: "the Location of the created session",
  },
  {
    type: "var",
    name: "n5x_all",
    component: P,
    summary:
      "The body of the reg-event NOTIFY (`$rb`, reginfo XML) that route N5_REG_NOTIFY reads for de-registered contacts.",
  },
  {
    type: "var",
    name: "n5x_j",
    component: P,
    summary:
      "The index of the piece of the reginfo body (split at `<`) that N5_REG_NOTIFY_HOSTS reads; it stops at an empty piece or at 2000.",
  },
  {
    type: "var",
    name: "n5x_p",
    component: P,
    summary:
      "One piece of the reginfo body: the text after a `<` up to the next one, i.e. one tag (`registration ...`, `contact ...`, `uri>...`) with the text after it.",
    phrase: "the current reginfo tag",
  },
  {
    type: "var",
    name: "n5x_aor_re",
    component: P,
    summary:
      "The substitution that takes the `aor` attribute value out of a `registration` tag (used with `{re.subst,$var(n5x_aor_re)}`).",
  },
  {
    type: "var",
    name: "n5x_aor",
    component: P,
    summary:
      'The public identity (aor) of a registration the NOTIFY marks `state="terminated"`, added to `$var(n5x_aors)`.',
    phrase: "the terminated registration's identity",
  },
  {
    type: "var",
    name: "n5x_aors",
    component: P,
    summary:
      "The identities of the terminated registrations in the NOTIFY, each followed by a comma; N5_REG_NOTIFY looks for UEs registered with them in `n5_reg`.",
    phrase: "the list of terminated identities",
  },
  {
    type: "var",
    name: "n5x_st",
    component: P,
    summary:
      "The state of the current `contact` tag: `active`, `terminated`, or empty when it has neither.",
    phrase: "the contact's state",
    values: {
      "": "the contact tag has no active/terminated state: ignored",
      active: "the contact is still registered",
      terminated: "the contact was de-registered",
    },
  },
  {
    type: "var",
    name: "n5x_u",
    component: P,
    summary:
      "The piece after a `contact` tag: its first child, expected to be `uri>` followed by the contact URI.",
  },
  {
    type: "var",
    name: "n5x_uri",
    component: P,
    summary:
      "The contact URI (the text of the `<uri>` element after `uri>`, trimmed).",
  },
  {
    type: "var",
    name: "n5x_h",
    component: P,
    summary:
      "The host of the contact URI, an IPv6 address without its brackets: the UE address that keys `n5_reg`.",
    phrase: "the contact's host",
  },
  {
    type: "var",
    name: "n5x_active",
    component: P,
    summary:
      "The hosts of the NOTIFY's active contacts, each followed by a comma: a UE with any active contact keeps its registration session.",
  },
  {
    type: "var",
    name: "n5x_list",
    component: P,
    summary:
      "The UE addresses whose registration session may go: hosts of terminated contacts plus UEs registered with a terminated identity, each followed by a comma.",
  },
  {
    type: "var",
    name: "n5x_imp",
    component: P,
    summary:
      "The registered public identity (third field) of the `n5_reg` entry the iterator is on.",
    phrase: "the entry's registered identity",
  },
  {
    type: "var",
    name: "n5x_key",
    component: P,
    summary: "The key (UE address) of the `n5_reg` entry the iterator is on.",
  },
  {
    type: "var",
    name: "n5x_i",
    component: P,
    summary: "The index of the host taken from `$var(n5x_list)` (at most 200).",
  },
  {
    type: "var",
    name: "n5x_host",
    component: P,
    summary:
      "One UE address from `$var(n5x_list)`; unless it is also in `$var(n5x_active)`, its `n5_reg` entry is removed and its session queued in `n5_gone`.",
    phrase: "the UE address",
  },

  /* ---------------------------------------------------------------- */
  /* Call sessions (MO_/MT_N5_CALL_PCF_POLICY_AUTH and _DELETE)         */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "n5_do_auth",
    component: P,
    summary:
      "Whether this reply gets an N5 authorization: 1 when `n5_auth_dedup` did not yet hold this CSeq for the call, 0 for a second pass of the same reply.",
    phrase: "this reply is to be authorized",
    values: {
      "0": "already authorized for this Call-ID and CSeq: skip",
      "1": "first time for this CSeq: authorize",
    },
  },
  {
    type: "var",
    name: "contact_uri",
    component: P,
    summary:
      "The UE's Contact URI: of the request on the MO side (`$T_req($ct)`), of the reply on the MT side. Its host is `$var(ue_ip)`.",
  },
  {
    type: "var",
    name: "n5_existing",
    component: P,
    summary:
      "The call's entry in the MO or MT call table (`<appSessionId>;<UE IP>;<From tag>;<To tag>`), or 0 when there is none (a `$var` stores a missing entry as 0).",
    phrase: "the call's stored session",
  },
  {
    type: "var",
    name: "n5_candidate_id",
    component: P,
    summary:
      "The appSessionId in the call's stored entry (first field), trusted only when not empty and not `0`.",
    phrase: "the stored appSessionId",
  },
  {
    type: "var",
    name: "n5_app_session_id",
    component: P,
    summary:
      "The appSessionId of the call's existing application session (PATCH or delete target); `0` means none.",
    phrase: "the call's appSessionId",
  },
  {
    type: "var",
    name: "n5_have_id",
    component: P,
    summary:
      "Whether the call already has an application session: 1 PATCH it, 0 POST a new one.",
    phrase: "the call already has an application session",
    values: {
      "1": "a session exists: PATCH it",
      "0": "no session: POST a new one",
    },
  },
  {
    type: "var",
    name: "req_sdp",
    component: P,
    summary:
      "The SDP of the request of the transaction (`$T_req($sdp(body))`), the offer, read line by line for its ports.",
  },
  {
    type: "var",
    name: "rep_sdp",
    component: P,
    summary:
      "The SDP of the reply being processed (`$sdp(body)`), the answer, read line by line for its ports.",
  },
  {
    type: "var",
    name: "req_sdp_lines_count",
    component: P,
    summary: "The number of lines of `$var(req_sdp)` (`{line.count}`).",
  },
  {
    type: "var",
    name: "rep_sdp_lines_count",
    component: P,
    summary: "The number of lines of `$var(rep_sdp)` (`{line.count}`).",
  },
  {
    type: "var",
    name: "req_sdp_line_num",
    component: P,
    summary: "The index of the request SDP line being read.",
  },
  {
    type: "var",
    name: "rep_sdp_line_num",
    component: P,
    summary: "The index of the reply SDP line being read.",
  },
  {
    type: "var",
    name: "sdp_line",
    component: P,
    summary:
      "The SDP line being read; tested for `m=audio`, `m=video`, `a=rtcp:` and `b=AS:`.",
    phrase: "the SDP line",
  },
  {
    type: "var",
    name: "current_media",
    component: P,
    summary:
      "Which media section the SDP loop is in: `audio`, `video`, or empty before the first audio/video `m=` line. An `a=rtcp:` or `b=AS:` line is credited to it.",
    phrase: "the current media section",
    values: {
      "": "no audio or video m= line read yet",
      audio: "inside the audio m= section",
      video: "inside the video m= section",
    },
  },
  {
    type: "var",
    name: "req_audio_rtp_port",
    component: P,
    summary:
      "The audio RTP port of the request SDP (second field of its `m=audio` line); 0 when there is none.",
    phrase: "the request's audio port",
  },
  {
    type: "var",
    name: "req_audio_rtcp_port",
    component: P,
    summary:
      "The audio RTCP port of the request SDP: the rest of its `a=rtcp:` line, else the RTP port + 1 (RFC 3550).",
  },
  {
    type: "var",
    name: "req_video_rtp_port",
    component: P,
    summary:
      "The video RTP port of the request SDP (`m=video` line); 0 when it has no video. Video is authorized only when both request and reply have it.",
    phrase: "the request's video port",
  },
  {
    type: "var",
    name: "req_video_rtcp_port",
    component: P,
    summary:
      "The video RTCP port of the request SDP: from its `a=rtcp:` line, else the RTP port + 1.",
  },
  {
    type: "var",
    name: "req_audio_rtcp_explicit",
    component: P,
    summary:
      "1 when the request SDP's audio section has an `a=rtcp:` line, else 0 (then RTCP = RTP + 1).",
    phrase: "the request gives the audio RTCP port",
    values: {
      "1": "the port came from a=rtcp:",
      "0": "no a=rtcp: line: RTCP = RTP + 1",
    },
  },
  {
    type: "var",
    name: "req_video_rtcp_explicit",
    component: P,
    summary:
      "1 when the request SDP's video section has an `a=rtcp:` line, else 0.",
    phrase: "the request gives the video RTCP port",
    values: {
      "1": "the port came from a=rtcp:",
      "0": "no a=rtcp: line: RTCP = RTP + 1",
    },
  },
  {
    type: "var",
    name: "rep_audio_rtp_port",
    component: P,
    summary:
      "The audio RTP port of the reply SDP (second field of its `m=audio` line); 0 when there is none.",
    phrase: "the reply's audio port",
  },
  {
    type: "var",
    name: "rep_audio_ip",
    component: P,
    summary:
      "The address on the audio stream's own `c=` line of the reply SDP; empty when that stream has none. rtpengine writes a `c=` line per stream, and a refused video stream ends the SDP with `0.0.0.0`, so `$sdp(c:ip)` cannot be trusted for the audio flow.",
    phrase: "the reply's audio address",
  },
  {
    type: "var",
    name: "rep_session_ip",
    component: P,
    summary:
      "The address on the session-level `c=` line of the reply SDP (before any `m=` line); empty when there is none. Used when the audio stream has no `c=` of its own.",
    phrase: "the reply's session address",
  },
  {
    type: "var",
    name: "rep_audio_rtcp_port",
    component: P,
    summary:
      "The audio RTCP port of the reply SDP: from its `a=rtcp:` line, else the RTP port + 1.",
  },
  {
    type: "var",
    name: "rep_video_rtp_port",
    component: P,
    summary: "The video RTP port of the reply SDP; 0 when it has no video.",
    phrase: "the reply's video port",
  },
  {
    type: "var",
    name: "rep_video_rtcp_port",
    component: P,
    summary:
      "The video RTCP port of the reply SDP: from its `a=rtcp:` line, else the RTP port + 1.",
  },
  {
    type: "var",
    name: "rep_audio_rtcp_explicit",
    component: P,
    summary:
      "1 when the reply SDP's audio section has an `a=rtcp:` line, else 0.",
    phrase: "the reply gives the audio RTCP port",
    values: {
      "1": "the port came from a=rtcp:",
      "0": "no a=rtcp: line: RTCP = RTP + 1",
    },
  },
  {
    type: "var",
    name: "rep_video_rtcp_explicit",
    component: P,
    summary:
      "1 when the reply SDP's video section has an `a=rtcp:` line, else 0.",
    phrase: "the reply gives the video RTCP port",
    values: {
      "1": "the port came from a=rtcp:",
      "0": "no a=rtcp: line: RTCP = RTP + 1",
    },
  },
  {
    type: "var",
    name: "req_sdp_ip",
    component: P,
    summary:
      "The connection address of the request SDP (third field of its first `c=IN` line). On the MT side the far end of the flow filters.",
  },
  {
    type: "var",
    name: "rep_sdp_ip",
    component: P,
    summary:
      "The connection address of the reply SDP (`$sdp(c:ip)`). On the MO side the far end of the flow filters.",
  },
  {
    type: "var",
    name: "audio_bw_as",
    component: P,
    summary:
      "The audio bandwidth in kbit/s from a `b=AS:` line in the audio section (the reply's overrides the request's); sent as `marBwDl`/`marBwUl` `\"<n> Kbps\"`, 0 when neither SDP gives one.",
  },
  {
    type: "var",
    name: "video_bw_as",
    component: P,
    summary:
      "The video bandwidth in kbit/s from a `b=AS:` line in the video section (the reply's overrides the request's); sent as the video `marBwDl`/`marBwUl`.",
  },
  {
    type: "var",
    name: "callee_audio_rtp_port",
    component: P,
    summary:
      "The called UE's audio RTP port for the MT flow filters: the port saved before rtpengine's rewrite (`$dlg_var(mt_callee_audio_rtp_port)`), else the reply SDP's.",
    phrase: "the callee's saved audio port",
    values: {
      "": "no saved port: the reply SDP's port is used",
      "0": "no saved port: the reply SDP's port is used",
    },
  },
  {
    type: "var",
    name: "callee_audio_rtcp_port",
    component: P,
    summary:
      "The called UE's audio RTCP port for the MT flow filters: `$var(callee_audio_rtp_port)` + 1.",
  },
  {
    type: "var",
    name: "callee_video_rtp_port",
    component: P,
    summary:
      "The called UE's video RTP port for the MT flow filters: the port saved before rtpengine's rewrite, else the reply SDP's.",
    phrase: "the callee's saved video port",
    values: {
      "": "no saved port: the reply SDP's port is used",
      "0": "no saved port: the reply SDP's port is used",
    },
  },
  {
    type: "var",
    name: "callee_video_rtcp_port",
    component: P,
    summary:
      "The called UE's video RTCP port for the MT flow filters: `$var(callee_video_rtp_port)` + 1.",
  },
  {
    type: "var",
    name: "n5_qref",
    component: P,
    summary:
      "The QoS reference set in the GUI for audio, then for video (`N5_QOS_REF_AUDIO` / `N5_QOS_REF_VIDEO`); empty when none is set.",
    phrase: "the configured QoS reference",
    values: {
      "": "no QoS reference set: the PCF maps by media type (AUDIO 5QI 1, VIDEO 5QI 2)",
    },
    setting:
      SETUP +
      " → Packet core → N5 to the PCF (5G) → Audio QoS reference / Video QoS reference",
  },
  {
    type: "var",
    name: "n5_qref_audio",
    component: P,
    summary:
      '`"qosReference": "<ref>",` for the audio media component, or empty to leave it out.',
    setting:
      SETUP + " → Packet core → N5 to the PCF (5G) → Audio QoS reference",
  },
  {
    type: "var",
    name: "n5_qref_video",
    component: P,
    summary:
      '`"qosReference": "<ref>",` for the video media component, or empty to leave it out.',
    setting:
      SETUP + " → Packet core → N5 to the PCF (5G) → Video QoS reference",
  },
  {
    type: "var",
    name: "audio_media_component_body",
    component: P,
    summary:
      "Media component `\"0\"` (medCompN 1, medType AUDIO) of the request: sub-component 0 for RTP (two `permit` filters between the UE's port and the far end's, bandwidth from `b=AS`) and sub-component 1 for RTCP.",
    details:
      "MO: UE `$var(ue_ip)` with the request's ports against `$var(rep_sdp_ip)` with the reply's. MT: UE with `$var(callee_*)` ports against `$var(req_sdp_ip)` with the request's. The `if` on the call's dialog profiles (`callee`/`caller`) that follows writes the same text again, so the result does not depend on it.",
    ref: "TS 29.514 5.6.2.7",
  },
  {
    type: "var",
    name: "video_media_component_body",
    component: P,
    summary:
      'Media component `"1"` (medCompN 2, medType VIDEO) with RTP and RTCP sub-components, built only when both SDPs have video; empty otherwise.',
    phrase: "the video media component",
    values: { "": "no video: only the audio component is sent" },
  },
  {
    type: "var",
    name: "media_components_body",
    component: P,
    summary:
      "The `medComponents` content: the audio component, plus the video one when there is video.",
  },
  {
    type: "var",
    name: "n5_notif",
    component: P,
    summary:
      "The call session's own notifUri, `http://N5_BIND_IP:N5_BIND_PORT/n5/mo/<hex Call-ID>` (or `/n5/mt/...`): the PCF's notifications then name the call leg in their path.",
    setting: SETUP + " → Packet core → N5 to the PCF (5G) → P-CSCF HTTP/2 port",
  },
  {
    type: "var",
    name: "ue_policy_authorization_body",
    component: P,
    summary:
      "The AppSessionContext request as text: `ascReqData` with afAppId (the MMTel ICSI), dnn `ims`, the FAILED_RESOURCES_ALLOCATION subscription, notifUri, the media components, sponStatus, gpsi `msisdn-<From user>`, suppFeat `12` and `ueIpv4`.",
    ref: "TS 29.514 4.2.2.2",
  },
  {
    type: "var",
    name: "ue_policy_authorization_json_body",
    component: P,
    summary:
      "The body of the POST or PATCH: `$var(ue_policy_authorization_body)` parsed by `jansson_append` and merged into this variable's top-level object, as compact JSON.",
    details:
      'Path "" means the top level: the new object\'s only key, `ascReqData`, replaces the one left from the previous call in this process (a `$var` keeps its value between messages). If the text is not valid JSON, `jansson_append` fails and the variable keeps its old value.',
  },
  {
    type: "var",
    name: "n5_location",
    component: P,
    summary:
      "The Location header of the PCF's 201 to a call session's POST; its last path segment is the new appSessionId.",
    phrase: "the Location of the created session",
  },
  {
    type: "var",
    name: "n5_new_id",
    component: P,
    summary:
      "The appSessionId of the call session just created (the last segment of the Location), stored in the MO or MT call table.",
  },
  {
    type: "var",
    name: "n5_ft",
    component: P,
    summary:
      "The reply's From tag (empty if none), stored with the call's session so a PCF notification can end the dialog.",
  },
  {
    type: "var",
    name: "n5_tt",
    component: P,
    summary:
      "The reply's To tag (empty if none), stored with the call's session so a PCF notification can end the dialog.",
  },

  /* ---------------------------------------------------------------- */
  /* PCF notifications (event_route[nghttp2:request], N5_EVENT)         */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "n5n_method",
    component: P,
    summary:
      "The HTTP method of the request on the N5 listener (`$nghttp2(method)`); a PCF notification is a POST.",
    phrase: "the HTTP method",
    values: { POST: "a notification (anything else gets 404)" },
  },
  {
    type: "var",
    name: "n5n_path",
    component: P,
    summary:
      "The path of the request on the N5 listener: `/n5/<reg|mo|mt>/<hex key>/terminate|notify` for a session's own notifUri, or a bare `/terminate` / `/notify`.",
    phrase: "the request path",
  },
  {
    type: "var",
    name: "n5n_from",
    component: P,
    summary:
      "The source address of the notification (`$nghttp2(srcip)`, the PCF), for the logs and the trace.",
  },
  {
    type: "var",
    name: "n5n_body",
    component: P,
    summary:
      "The JSON body of the notification (`$nghttp2(data)`): TerminationInfo or EventsNotification; may be empty (Open5GS 2.8 terminates without a body).",
    phrase: "the notification body",
  },
  {
    type: "var",
    name: "n5n_kind",
    component: P,
    summary:
      "Which notification it is, from the path: `terminate` (session ended by the PCF) or `notify` (events).",
    phrase: "the kind of notification",
    values: {
      terminate:
        "TerminationInfo: the PCF ends the session (TS 29.514 4.2.5.3)",
      notify: "EventsNotification: reported events (TS 29.514 4.2.5.2)",
    },
  },
  {
    type: "var",
    name: "n5n_key",
    component: P,
    summary:
      "The body member that names the session: `resUri` in a TerminationInfo, `evSubsUri` in an EventsNotification.",
  },
  {
    type: "var",
    name: "n5n_by",
    component: P,
    summary:
      "The session kind in the path's second segment: `reg` (registration session, key = UE address), `mo` or `mt` (call leg, key = Call-ID); empty for a bare path.",
    phrase: "the session kind in the path",
    values: {
      "": "the path names no session",
      reg: "a registration session",
      mo: "a call's originating leg",
      mt: "a call's terminating leg",
    },
  },
  {
    type: "var",
    name: "n5n_for",
    component: P,
    summary:
      "The key in the path's third segment, hex-decoded: the UE address (`reg`) or the Call-ID (`mo`/`mt`).",
  },
  {
    type: "var",
    name: "n5n_res",
    component: P,
    summary:
      "The resUri or evSubsUri read from the body: `.../app-sessions/{appSessionId}[/events-subscription]`.",
  },
  {
    type: "var",
    name: "n5n_id",
    component: P,
    summary:
      "The appSessionId the notification is about: from the body's URI, else from the session found by the path.",
    phrase: "the session id",
  },
  {
    type: "var",
    name: "n5n_what",
    component: P,
    summary:
      "The notification's subject for the logs: `session <id>`, or the path when no id is known.",
  },
  {
    type: "var",
    name: "n5n_cause",
    component: P,
    summary:
      "The TerminationInfo's `termCause` (e.g. `PDU_SESSION_TERMINATION`), or `no cause given`.",
    phrase: "the termination cause",
  },
  {
    type: "var",
    name: "n5n_why",
    component: P,
    summary:
      "Why the session is over, kept as the fourth field of its `n5_gone` entry and logged: `terminated by the PCF: <cause>` or `resources not allocated`.",
  },
  {
    type: "var",
    name: "n5n_i",
    component: P,
    summary:
      "The index into the notification's `evNotifs` array (at most 10 events are read).",
  },
  {
    type: "var",
    name: "n5n_more",
    component: P,
    summary:
      "Whether to read another event: 1 while `evNotifs[$var(n5n_i)].event` is found, 0 once it is not (or the body is empty).",
    phrase: "there may be more events",
    values: { "1": "read the next event", "0": "no more events" },
  },
  {
    type: "var",
    name: "n5n_ev",
    component: P,
    summary:
      "One event name from the PCF's EventsNotification, handled by route N5_EVENT.",
    phrase: "the reported event",
    values: {
      FAILED_RESOURCES_ALLOCATION:
        "one or more of the session's service data flows were deactivated at the SMF, or their resources could not be allocated: a call is ended (N5_SESSION_GONE), a registration session's loss only logged",
      ACCESS_TYPE_CHANGE:
        "the UE's access type changed: its `ratType` is recorded in `ue_access` (NR 1, WLAN 2, another RAT 0)",
    },
    ref: "TS 29.514 5.6.3.7",
  },
  {
    type: "var",
    name: "n5n_rat",
    component: P,
    summary:
      "The `ratType` of an ACCESS_TYPE_CHANGE notification: `NR` sets the UE's `ue_access` to 1, `WLAN` (Wi-Fi) to 2, any other non-empty value (EUTRA, ...) to 0; empty or `0` (absent or null) changes nothing.",
    phrase: "the new RAT type",
    values: {
      NR: "5G NR: `ue_access` 1 (N5 for its next calls)",
      WLAN: "Wi-Fi (an ePDG's or N3IWF's untrusted non-3GPP access): `ue_access` 2 (Wi-Fi calling QoS policy for its next calls)",
      "0": "`ratType` absent or null (the JSON read gives 0): nothing changes",
    },
  },

  /* ---------------------------------------------------------------- */
  /* N5_FIND_SESSION                                                    */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "n5f_use",
    component: P,
    summary:
      "What N5_FIND_SESSION found the notification to be for: `registration`, `call`, or empty (unknown).",
    phrase: "the notified session's kind",
    values: {
      "": "no session found: the P-CSCF does not know it",
      registration: "a UE's registration (signalling) session",
      call: "a call leg's session",
    },
  },
  {
    type: "var",
    name: "n5f_v",
    component: P,
    summary:
      "The table entry named by the path (`n5_reg` for `reg`, the MO or MT call table for `mo`/`mt`); 0 when there is none.",
    phrase: "the entry named by the path",
  },
  {
    type: "var",
    name: "n5f_id",
    component: P,
    summary:
      "The appSessionId in that entry (first field); the path's session is used only if the body names the same id or none.",
  },
  {
    type: "var",
    name: "n5f_map",
    component: P,
    summary:
      "The name of the call table holding the found call session (`mo_call_id_to_call_app_session_and_ue_ip_map` or the MT one); N5_SESSION_GONE removes the entry from it.",
  },
  {
    type: "var",
    name: "n5f_cid",
    component: P,
    summary:
      "The found session's Call-ID: the call's, or the REGISTER's for a registration session.",
  },
  {
    type: "var",
    name: "n5f_ue",
    component: P,
    summary:
      "The found session's UE address (the `ue_access` and `n5_reg` key).",
  },
  {
    type: "var",
    name: "n5f_ft",
    component: P,
    summary:
      "The From tag of the found call's dialog (third field of its entry), for N5_END_CALL.",
    phrase: "the call's From tag",
  },
  {
    type: "var",
    name: "n5f_tt",
    component: P,
    summary:
      "The To tag of the found call's dialog (fourth field of its entry), for N5_END_CALL, which does not end the call when it is empty or `0`.",
    phrase: "the call's To tag",
  },
  {
    type: "var",
    name: "n5f_i",
    component: P,
    summary:
      "Which call table the search by id is on: 0 the MO table, 1 the MT table.",
    phrase: "the table pass (0 MO, 1 MT)",
  },

  /* ---------------------------------------------------------------- */
  /* N5_END_CALL, N5_DELETE, N5_REAPER                                  */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "n5e_size",
    component: P,
    summary:
      "The ims_dialog hash table size (DLG_HASH_SIZE, 4096), to compute the dialog's hash entry.",
  },
  {
    type: "var",
    name: "n5e_entry",
    component: P,
    summary:
      "The dialog's hash entry (`h_entry`), the Call-ID's core hash for the table size, as ims_dialog computes it.",
  },
  {
    type: "var",
    name: "n5e_rpc",
    component: P,
    summary:
      'The JSON-RPC request `dlg2.end_dlg` with the dialog\'s h_entry, h_id and a `Reason: SIP;cause=503;text="Service Unavailable"` header: ends the call (BYE both ways, or 488 and CANCEL during setup).',
    ref: "TS 24.229 5.2.8.1.2",
  },
  {
    type: "var",
    name: "n5d_id",
    component: P,
    summary:
      "The appSessionId route N5_DELETE deletes (`POST .../app-sessions/<id>/delete`).",
    ref: "TS 29.514 4.2.4.2",
  },
  {
    type: "var",
    name: "n5d_ue",
    component: P,
    summary: "The UE address of the session N5_DELETE deletes, for its logs.",
  },
  {
    type: "var",
    name: "n5d_why",
    component: P,
    summary:
      "Why the session is deleted, for the logs: `de-registration`, `registration expired`, `de-registered (reg event)`, or the PCF's reason.",
  },
  {
    type: "var",
    name: "n5g_n",
    component: P,
    summary: "How many deletes N5_REAPER sent in this run (at most 20).",
  },
  {
    type: "var",
    name: "n5g_more",
    component: P,
    summary:
      "Whether N5_REAPER goes on: 1 while `n5_gone` had an entry, 0 once it is empty.",
    phrase: "n5_gone may hold more entries",
    values: { "1": "take the next entry", "0": "n5_gone is empty" },
  },
  {
    type: "var",
    name: "n5g_key",
    component: P,
    summary:
      "The `n5_gone` key taken: the appSessionId to delete; empty when the table is empty.",
    phrase: "the session taken from n5_gone",
    values: { "": "n5_gone is empty: stop" },
  },
  {
    type: "var",
    name: "n5g_val",
    component: P,
    summary:
      "The `n5_gone` value taken: `<registration|call>;<Call-ID>;<UE address>;<why>`, split into `$var(n5_use)`, `$var(n5_cid)`, `$var(n5d_ue)` and `$var(n5d_why)`.",
  },

  /* ---------------------------------------------------------------- */
  /* Regular expressions and substitutions                              */
  /* ---------------------------------------------------------------- */
  {
    type: "regex",
    name: "^/(n5/(reg|mo|mt)/[0-9a-fA-F]+/)?(terminate|notify)$",
    component: P,
    summary:
      "Matches a PCF notification path: `/terminate` or `/notify`, either bare or after a session's own notifUri `/n5/reg|mo|mt/<hex key>/`. Anything else on the N5 listener is answered 404.",
  },
  {
    type: "regex",
    name: "/terminate$",
    component: P,
    summary:
      "Matches a path ending in `/terminate`: a TerminationInfo (the PCF ends the session); otherwise it is an events notification.",
  },
  {
    type: "regex",
    name: "^/n5/",
    component: P,
    summary:
      "Matches a path that starts with `/n5/`: the session's own notifUri, whose next segments name the session (`reg|mo|mt` and the hex key).",
  },
  {
    type: "regex",
    name: "/app-sessions/[^/]+",
    component: P,
    summary:
      "Matches a URI that contains `/app-sessions/` followed by at least one character other than `/`, i.e. one naming an application session id.",
  },
  {
    type: "regex",
    name: String.raw`/^.*\/app-sessions\/([^\/]+).*$/\1/`,
    component: P,
    summary:
      "Replaces the whole resUri/evSubsUri with the path segment right after `/app-sessions/`: the appSessionId.",
  },
  {
    type: "regex",
    name: String.raw`/^.*\///`,
    component: P,
    summary:
      "Removes everything up to and including the last `/` (greedy `.*`), leaving the last path segment of the Location URI: the appSessionId.",
  },
  {
    type: "regex",
    name: ":",
    component: P,
    summary:
      "Matches an address containing a colon: an IPv6 address (sent as `ueIpv6`), else it is IPv4 (`ueIpv4`).",
  },
  {
    type: "regex",
    name: "^registration[[:space:]]",
    component: P,
    summary:
      "Matches a reginfo piece that is a `<registration ...>` start tag (the text after `<` begins with `registration` and whitespace).",
  },
  {
    type: "regex",
    name: String.raw`[[:space:]]state=\"terminated\"`,
    component: P,
    summary:
      'Matches a tag with the attribute `state="terminated"` (after whitespace): a terminated registration or contact.',
  },
  {
    type: "regex",
    name: String.raw`[[:space:]]state=\"active\"`,
    component: P,
    summary:
      'Matches a tag with the attribute `state="active"` (after whitespace): an active contact.',
  },
  {
    type: "regex",
    name: "^contact[[:space:]]",
    component: P,
    summary: "Matches a reginfo piece that is a `<contact ...>` start tag.",
  },
  {
    type: "regex",
    name: "^uri>",
    component: P,
    summary:
      "Matches a reginfo piece that starts with `uri>`: the `<uri>` element, whose text is the contact URI.",
  },
  {
    type: "regex",
    name: String.raw`^\[`,
    component: P,
    summary: "Matches a host that starts with `[`: a bracketed IPv6 address.",
  },
  {
    type: "regex",
    name: String.raw`/^\[(.*)\]$/\1/`,
    component: P,
    summary:
      "Replaces `[<address>]` with `<address>`: removes the brackets around an IPv6 host.",
  },
  {
    type: "regex",
    name: String.raw`/^registration([[:space:]].*)?[[:space:]]aor="([^"]*)".*$/\2/`,
    component: P,
    summary:
      'Replaces a `registration ...` tag (to the end of its line) with the value of its `aor="..."` attribute: the registration\'s public identity (then trimmed).',
  },
  {
    type: "regex",
    name: "^c=IN ",
    component: P,
    summary:
      "Matches an SDP connection line (`c=IN IP4 <address>`): the session's, before any m= line, or one stream's own.",
  },
  {
    type: "regex",
    name: "^m=audio ",
    component: P,
    summary:
      "Matches an SDP `m=audio ` line (an audio media section; its second field is the RTP port).",
  },
  {
    type: "regex",
    name: "^m=audio",
    component: P,
    summary:
      "Matches an SDP line that starts with `m=audio` (an audio media section; its second field is the RTP port).",
  },
  {
    type: "regex",
    name: "^m=video ",
    component: P,
    summary: "Matches an SDP `m=video ` line (a video media section).",
  },
  {
    type: "regex",
    name: "^m=video",
    component: P,
    summary:
      "Matches an SDP line that starts with `m=video` (a video media section).",
  },
  {
    type: "regex",
    name: "^a=rtcp:",
    component: P,
    summary:
      "Matches an SDP `a=rtcp:` line: the explicit RTCP port of the current media section (RFC 3605).",
  },
  {
    type: "regex",
    name: "^b=AS:",
    component: P,
    summary:
      "Matches an SDP `b=AS:` line: the application-specific bandwidth of the current media section, in kbit/s.",
  },
  {
    type: "regex",
    name: "[456][0-9][0-9]",
    component: P,
    summary:
      "Matches a 4xx, 5xx or 6xx status: the call attempt failed, so its N5 application session is deleted.",
  },
  {
    type: "regex",
    name: "^(404|408|410|416|481|482|483|484|485|502|604)$",
    component: P,
    summary:
      "Matches the in-dialog error replies that end the dialog (RFC 5057): 404, 408, 410, 416, 481, 482, 483, 484, 485, 502, 604. Only these delete the call's N5 session; other errors (491, 488, ...) leave the call and its QoS up.",
  },

  /* ---------------------------------------------------------------- */
  /* N5_REG_SAVE / N5_REG_SWEEP: saving n5_reg, expired sessions        */
  /* ---------------------------------------------------------------- */
  {
    type: "shv",
    name: "n5_reg_dirty",
    component: P,
    summary:
      "`1` when `n5_reg` changed since route N5_REG_SAVE last stored it to the database; `0` when the saved copy is current.",
    phrase: "the unsaved n5_reg changes mark",
    values: {
      "0": "the database copy of n5_reg is current",
      "1": "n5_reg changed (or a store failed): store it on the next run",
    },
    details:
      "Set by every write to `n5_reg` (registration, re-registration, de-registration, expiry) and by route N5_REG_SWEEP; route N5_REG_SAVE (rtimer, own process, every 15 s) clears it and runs `htable.store`, and sets it again when the store fails. Without it a P-CSCF that was killed (a stop that hung past the unit's TimeoutStopSec) would lose every change since its start, since `dbmode=1` saves only at a clean shutdown. Shared by all processes, `0` at start.",
    setting: N5_REG_ON,
  },
  {
    type: "shv",
    name: "n5_reg_swept",
    component: P,
    summary:
      "`1` once route N5_REG_SWEEP has run since this start, so it runs once, on N5_REG_SAVE's first run.",
    phrase: "the expired-sessions sweep mark",
    values: {
      "0": "the sweep has not run since this start",
      "1": "the sweep already ran",
    },
    details:
      'Initialised to `0` by `modparam("pv", "shvset", ...)`; set by route N5_REG_SAVE before it calls N5_REG_SWEEP.',
    setting: N5_REG_ON,
  },
  {
    type: "shv",
    name: "n5_reg_loaded",
    component: P,
    summary:
      "The Unix time `n5_reg` was loaded from the database at this start (`$TS`, set in event_route[htable:mod-init]); `0` until then.",
    phrase: "the n5_reg load time",
    values: { "0": "the table was not loaded yet: the sweep does nothing" },
    details:
      "Route N5_REG_SWEEP picks the saved rows that had expired by this time: htable skipped them at load (`db_expires`), but each still names a session at the PCF.",
    setting: N5_REG_ON,
  },
  {
    type: "sql",
    name: "select key_name, key_value from n5_reg where expires > 0 and expires < $shv(n5_reg_loaded)",
    component: P,
    summary:
      "Reads the saved `n5_reg` rows that had expired when the table was loaded at this start: registration sessions that expired while the P-CSCF was down, still live at the PCF.",
    details:
      "Run once per start by route N5_REG_SWEEP (from N5_REG_SAVE's first run), before the first store replaces the table's rows, into result `n5s`. `expires` is the entry's absolute expiry (Unix time, 0 for none); the table has htable's schema.",
    setting: N5_REG_ON,
  },
  {
    type: "sqlres",
    name: "n5s",
    component: P,
    summary:
      "The rows of route N5_REG_SWEEP's query, by column: 0 `key_name` (the UE's address, the `n5_reg` key) and 1 `key_value` (`<appSessionId>;<REGISTER Call-ID>;<registered public identity>`, as N5_REG_SIGNALLING wrote it).",
    details:
      '`$dbr(n5s=>rows)` is the row count. Freed with `sql_result_free("n5s")`.',
    setting: N5_REG_ON,
  },
  {
    type: "var",
    name: "n5s_i",
    component: P,
    summary:
      "Route N5_REG_SWEEP's row index into result `n5s`, from 0 to the row count.",
    phrase: "the sweep's row number",
    setting: N5_REG_ON,
  },
  {
    type: "var",
    name: "n5s_n",
    component: P,
    summary:
      "How many expired registration sessions route N5_REG_SWEEP queued in `n5_gone` for deletion; logged at the end.",
    phrase: "the number of expired sessions queued",
    setting: N5_REG_ON,
  },
  {
    type: "var",
    name: "n5s_ue",
    component: P,
    summary:
      "The saved row's key (column 0): the UE address the expired registration session was for.",
    phrase: "the expired entry's UE",
    setting: N5_REG_ON,
  },
  {
    type: "var",
    name: "n5s_val",
    component: P,
    summary:
      "The saved row's value (column 1): `<appSessionId>;<REGISTER Call-ID>;<registered public identity>`, as route N5_REG_SIGNALLING stored it in `n5_reg`.",
    phrase: "the expired entry's value",
    setting: N5_REG_ON,
  },
  {
    type: "var",
    name: "n5s_id",
    component: P,
    summary:
      "The expired entry's appSessionId (first field of `$var(n5s_val)`): the session at the PCF to delete; empty or `0` means none was created.",
    phrase: "the expired session's appSessionId",
    values: { "0": "no session was created at the PCF for this entry" },
    setting: N5_REG_ON,
  },
  {
    type: "var",
    name: "n5s_now",
    component: P,
    summary:
      "What `n5_reg` holds now for the same UE (empty if nothing). When its appSessionId equals the expired row's, the UE re-registered with that session and nothing is deleted.",
    phrase: "the UE's current n5_reg entry",
    setting: N5_REG_ON,
  },
  {
    type: "json",
    name: "accessType",
    component: P,
    summary:
      "The `accessType` of an EventsNotification, always present with ACCESS_TYPE_CHANGE: `3GPP_ACCESS` or `NON_3GPP_ACCESS` (TS 29.571 AccessType).",
    details:
      "Route N5_ACCESS_FACT takes `NON_3GPP_ACCESS` as Wi-Fi, and `3GPP_ACCESS` without a ratType as NR.",
    ref: "TS 29.514 5.6.2.9",
  },
  {
    type: "json",
    name: "anGwAddr.anGwIpv4Addr",
    component: P,
    summary:
      "The IPv4 address of the access gateway in an EventsNotification's `anGwAddr` (the ePDG or the N3IWF on a non-3GPP access), kept in the access record.",
    ref: "TS 29.514 5.6.2.9, 5.6.2.22",
  },
  {
    type: "json",
    name: "anGwAddr.anGwIpv6Addr",
    component: P,
    summary:
      "The IPv6 address of the access gateway in an EventsNotification's `anGwAddr`, read when there is no IPv4 one.",
    ref: "TS 29.514 5.6.2.9, 5.6.2.22",
  },
  {
    type: "var",
    name: "n5n_atype",
    component: P,
    summary:
      "The notification's `accessType` (`3GPP_ACCESS` or `NON_3GPP_ACCESS`), empty when absent.",
  },
  {
    type: "var",
    name: "n5n_gw",
    component: P,
    summary:
      "The notification's access gateway address (`anGwAddr`), empty when absent.",
  },
  {
    type: "regex",
    name: "^(WLAN|VIRTUAL|TRUSTED_N3GA|TRUSTED_WLAN|WIRELINE)",
    component: P,
    summary:
      "Matches an N5 ratType of a non-3GPP access (TS 29.571 RatType: WLAN, VIRTUAL, TRUSTED_N3GA, TRUSTED_WLAN, WIRELINE and its WIRELINE_CABLE / WIRELINE_BBF variants), which EasyIMS counts as Wi-Fi.",
  },
  {
    type: "regex",
    name: "^NR",
    component: P,
    summary:
      "Matches an N5 ratType of NR: `NR` and its variants (`NR_U`, `NR_REDCAP`, `NR_LEO`...).",
  },
  {
    type: "htable",
    name: "n5_unreg",
    component: P,
    summary:
      "The UEs whose N5 registration session the PCF ended or reported without a signalling path, by UE address: `<when>;<why>`.",
    details:
      "Written by route N5_SESSION_GONE for a registration session (a PCF termination, FAILED_RESOURCES_ALLOCATION on it); emptied by route N5_REG_UNREGISTER from the rtimer N5_REAPER (at most 10 s later), which de-registers the UE's contacts, as the end of a registration's Rx session does. `size=4;autoexpire=600`, memory only. Only with WITH_N5_REG.",
    setting: N5_REG_ON,
  },
  {
    type: "iterator",
    name: "nui",
    component: P,
    summary:
      "Route N5_REG_UNREGISTER's look at `n5_unreg`: it takes the first entry and ends the iterator at once, so no slot stays locked while it de-registers.",
  },
  {
    type: "var",
    name: "nu_n",
    component: P,
    summary:
      "How many `n5_unreg` entries route N5_REG_UNREGISTER handled in this run (at most 20).",
  },
  {
    type: "var",
    name: "nu_ip",
    component: P,
    summary:
      "The UE address route N5_REG_UNREGISTER is de-registering, empty when `n5_unreg` is empty.",
  },
  {
    type: "var",
    name: "nu_val",
    component: P,
    summary: "The `n5_unreg` entry's value: `<when>;<why>`.",
  },
  {
    type: "var",
    name: "nu_at",
    component: P,
    summary:
      "When the PCF's notification came (Unix seconds); a UE whose REGISTER got its 200 OK after that registered again and keeps its contacts.",
  },
  {
    type: "var",
    name: "nu_why",
    component: P,
    summary:
      "Why the registration session ended (the PCF's termCause or the event), for the log.",
  },
  {
    type: "var",
    name: "nu_on",
    component: P,
    summary:
      "The access a UE has moved to since its 5G registration session was made (`LTE` or `Wi-Fi`), for the log line that keeps its contacts.",
  },
  {
    type: "var",
    name: "nu_i",
    component: P,
    summary:
      "The row index while route N5_REG_UNREGISTER_UE de-registers the UE's contacts.",
  },
  {
    type: "var",
    name: "nu_rows",
    component: P,
    summary:
      "How many registered contacts the UE address has (0 when the query found none or failed).",
  },
  {
    type: "var",
    name: "nu_ok",
    component: P,
    summary:
      "`1` when the contacts' query returned rows, so its result is freed.",
    values: { "0": "no result to free", "1": "a result to free" },
  },
  {
    type: "var",
    name: "nu_q",
    component: P,
    summary: "The contacts' query result: 1 rows, 2 none, negative a failure.",
    values: {
      "1": "rows",
      "2": "no registered contact",
      "0": "the limit: below 0 the query failed",
      "-1": "the query failed",
    },
  },
  {
    type: "var",
    name: "nu_aor",
    component: P,
    summary:
      "One registered contact of the UE (its URI, `{nameaddr.uri}` of the stored aor), given to `pcscf_unregister`.",
  },
  {
    type: "var",
    name: "nu_port",
    component: P,
    summary:
      "The port that contact registered from (`received_port`); `pcscf_unregister` finds the contact by address and port.",
  },
  {
    type: "sql",
    name: "select aor, received_port from pcscf_location where received = '$var(nu_ip)' and reg_state = 2",
    component: P,
    summary:
      "Lists the registered contacts of a UE address whose N5 registration session ended: each is de-registered with `pcscf_unregister`.",
    details: "Run by route N5_REG_UNREGISTER_UE into result `nuq`.",
  },
  {
    type: "sqlres",
    name: "nuq",
    component: P,
    summary:
      "The registered contacts of the UE address: column 0 `aor` (the contact URI), column 1 `received_port`.",
    details: 'Freed with `sql_result_free("nuq")`.',
  },
];
