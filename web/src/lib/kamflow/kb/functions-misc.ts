// Routing-flow explanations: functions from the "utility" modules the CSCF
// scripts call (sdpops, htable, dispatcher, nathelper, rtpengine, sqlops,
// uac, xhttp, xhttp_prom, xmlrpc, siptrace, pike, enum, statistics, corex,
// ipops).
// Sources: Kamailio 6.0.5 module docs (src/modules/<mod>/doc) and source,
// read against the call sites in internal/ims/templates/kamailio_{pcscf,
// icscf,scscf}/.
import type { FnDoc } from "./types.ts";

const DOC = "https://www.kamailio.org/docs/modules/6.0.x/modules/";

export const miscFunctions: FnDoc[] = [
  /* ------------------------------------------------------------------ */
  /* sdpops: SDP body edits                                             */
  /* ------------------------------------------------------------------ */
  {
    name: "sdp_remove_line_by_prefix",
    module: "sdpops",
    summary:
      "Deletes every SDP attribute line that starts with the given text, in all media streams.",
    details:
      "EasyIMS uses it to strip the RFC 3312 QoS precondition attributes: `a=curr:qos` (current status), " +
      "`a=des:qos` (desired status) and, in route[MT], `a=conf:qos` (confirm request).\n\n" +
      "- route[MT] strips all three from every INVITE with SDP sent to the terminating UE, and also removes " +
      "`precondition` from its Require header, so the phone does not wait for a resource reservation that " +
      "nobody will confirm.\n" +
      "- route[NATMANAGE] (route/rtp.cfg) strips `a=des:qos`/`a=curr:qos` from the originating offer and from " +
      "the callee's 183/200 when both ends are real phones. Two real UEs calling each other never send the " +
      "confirming UPDATE, so the call would stick at 183 Session Progress. Contacts in the IMS Test Number " +
      "bot's port range (15100–15149) are left alone, because the bot runs the full precondition exchange.\n\n" +
      "The edit is a staged change (a lump). It is not in the message that other functions read until " +
      "`msg_apply_changes()` runs, so EasyIMS calls that straight after these lines and before " +
      "`rtpengine_manage()`.",
    params: [
      {
        name: "string",
        doc: "Line prefix to match, e.g. `a=curr:qos`.",
        as: "sdp",
      },
      {
        name: "mtype (optional)",
        doc: "Restrict to streams with this m= type. Not used by EasyIMS.",
      },
    ],
    returns:
      "1 when lines were removed; false when none matched or the message has no SDP.",
    ims:
      "IMS preconditions (TS 24.229 §6.1.2 and §5.1.4; RFC 3312/4032). A UE that offers preconditions expects " +
      "the far end to confirm, with UPDATE, that bearer resources are reserved before it alerts the user.",
    pitfalls:
      "Without `msg_apply_changes()` the change does reach the wire when the message is sent, but " +
      "`sdp_get()`, `rtpengine_manage()` and later parsing in the same pass still see the old body. " +
      "This was the cause of a live bug where the precondition lines were never removed from what rtpengine saw.",
    docUrl: DOC + "sdpops.html#sdpops.f.remove_line_by_prefix",
  },
  {
    name: "sdp_get_line_startswith",
    module: "sdpops",
    summary:
      "Copies the first SDP line that starts with the given text into an AVP and reports whether one was found.",
    details:
      "route[NATMANAGE] calls it with `a=inactive` on the initial INVITE transaction only: if the offer (or " +
      "the answer of the first transaction) contains `a=inactive`, the script rewrites that line to " +
      "`a=sendrecv` with the SDP line iterator. This is for peers that put the stream on hold until " +
      "preconditions are met (the Asterisk PSTN gateway's initial offers start as `a=inactive`). In-dialog " +
      "requests are excluded on purpose: there `a=inactive` is a real hold.\n\n" +
      "route[REMOVE_BITALIGNED] calls it with `m=` to fetch the first media line and walk its payload type " +
      "numbers. That route only runs when `REMOVE_BITALIGNED_AMR` is defined, and EasyIMS does not define it.",
    params: [
      {
        name: "avpvar",
        doc: "AVP that receives the line, here `$avp(mline)`.",
        as: "pvname",
      },
      {
        name: "string",
        doc: "Line prefix to look for (may contain variables).",
        as: "sdp",
      },
    ],
    returns:
      "1 if a line with the prefix was found; -1 on error; -2 if the message has no SDP body. Both negative " +
      "values are false in an `if`.",
    pitfalls:
      "Only the first matching line is returned. With several m= lines (audio + video) only the first stream is examined.",
    docUrl: DOC + "sdpops.html#sdpops.f.sdp_get_line_startswith",
  },
  {
    name: "sdp_iterator_start",
    module: "sdpops",
    summary: "Opens a named iterator over the lines of the message's SDP body.",
    details:
      'Used only in route[NATMANAGE] with the name `mlineit`, after `sdp_get_line_startswith("$avp(mline)", ' +
      '"a=inactive")` found an inactive stream on an initial INVITE transaction. The loop finds the first ' +
      "`a=inactive` line, removes it, appends `a=sendrecv` in its place, then stops.\n\n" +
      "Up to four iterators may be open at once, each with its own name.",
    params: [
      { name: "iname", doc: "Iterator name (`mlineit`).", as: "iterator" },
    ],
    returns: "1 on success, -1 if the body cannot be read.",
    pitfalls:
      "A newly started iterator does not point at a line yet. Call `sdp_iterator_next()` once to reach the first line.",
    docUrl: DOC + "sdpops.html#sdpops.f.sdp_iterator_start",
  },
  {
    name: "sdp_iterator_next",
    module: "sdpops",
    summary:
      "Moves the SDP iterator to the next line, which is then in `$sdpitval(iname)`; false at the end of the body.",
    details:
      'The `while(sdp_iterator_next("mlineit"))` loop in route[NATMANAGE] tests each line ' +
      '(`$sdpitval(mlineit) =~ "a=inactive"`) and stops with `break` after the first rewrite. ' +
      "`$sdpitval()` includes the line's CRLF.",
    params: [{ name: "iname", doc: "Iterator name.", as: "iterator" }],
    returns:
      "true while a line is available; false when there are no more lines.",
    docUrl: DOC + "sdpops.html#sdpops.f.sdp_iterator_next",
  },
  {
    name: "sdp_iterator_rm",
    module: "sdpops",
    summary:
      "Removes the SDP line at the iterator's position (here the `a=inactive` line).",
    details:
      "The removal is a staged change applied when the message is sent or by `msg_apply_changes()`. In " +
      "route[NATMANAGE] the change is deliberately left staged: calling `msg_apply_changes()` at this point, " +
      'before the request\'s destination is resolved, raised a CRITICAL "null send_sock" error for calls ' +
      "routed by the dispatcher to the PSTN gateway. It is applied by the `msg_apply_changes()` calls further down.",
    params: [{ name: "iname", doc: "Iterator name.", as: "iterator" }],
    returns: "1 on success, -1 on error.",
    docUrl: DOC + "sdpops.html#sdpops.f.sdp_iterator_rm",
  },
  {
    name: "sdp_iterator_append",
    module: "sdpops",
    summary:
      "Inserts text after the SDP line at the iterator's position; EasyIMS inserts `a=sendrecv\\r\\n`.",
    details:
      "Together with `sdp_iterator_rm()` this replaces `a=inactive` with `a=sendrecv` in the first stream of an " +
      "initial offer or answer, so rtpengine and the far end treat the stream as active. The text must include its own CRLF.",
    params: [
      { name: "iname", doc: "Iterator name.", as: "iterator" },
      {
        name: "text",
        doc: "Text to insert, including the line ending.",
        as: "sdp",
      },
    ],
    returns: "1 on success, -1 on error.",
    docUrl: DOC + "sdpops.html#sdpops.f.sdp_iterator_append",
  },
  {
    name: "sdp_iterator_end",
    module: "sdpops",
    summary: "Closes the named SDP iterator.",
    details:
      "Always called after the loop in route[NATMANAGE], whether or not a line was rewritten.",
    params: [
      {
        name: "iname",
        doc: "The same name given to `sdp_iterator_start()`.",
        as: "iterator",
      },
    ],
    returns: "1 on success.",
    docUrl: DOC + "sdpops.html#sdpops.f.sdp_iterator_end",
  },
  {
    name: "sdp_get",
    module: "sdpops",
    summary: "Copies the whole SDP part of the body into an AVP.",
    details:
      "Used only in route[REMOVE_BITALIGNED], which stores the SDP in `$avp(sdp)` and searches it with the " +
      "`{line.sw,...}` transformation for each payload type's `a=fmtp:` line. That route is compiled in only " +
      "with `REMOVE_BITALIGNED_AMR`, which EasyIMS does not define.",
    params: [
      {
        name: "avpvar",
        doc: "AVP that receives the SDP text (`$avp(sdp)`).",
        as: "pvname",
      },
    ],
    returns: "1 if SDP was found; -1 on error; -2 if the body has no SDP part.",
    pitfalls:
      "It reads the parsed body, which is cached. Staged edits (lumps) from earlier SDP functions are not " +
      "visible until `msg_apply_changes()` has run.",
    docUrl: DOC + "sdpops.html#sdpops.f.sdp_get",
  },
  {
    name: "sdp_remove_codecs_by_id",
    module: "sdpops",
    summary:
      "Removes the listed payload type numbers from the m= lines, together with their `a=rtpmap`, `a=fmtp` and `a=rtcp-fb` lines.",
    details:
      "route[REMOVE_BITALIGNED] builds the list from the first audio m-line. It collects each payload type " +
      "whose `a=fmtp:` line starts with `mode-change-capability`, which is how phones typically signal the " +
      "bandwidth-efficient (bit-aligned) AMR/AMR-WB variant. It then removes them with `mtype` `audio` and " +
      "applies the change with `msg_apply_changes()`, so only octet-aligned AMR is left. This route is dormant " +
      "in EasyIMS (`REMOVE_BITALIGNED_AMR` is not defined).",
    params: [
      {
        name: "list",
        doc: "One payload type number, or a comma-separated list (`$var(remove)`).",
      },
      {
        name: "mtype (optional)",
        doc: "Restrict to m=<mtype> streams; EasyIMS passes `audio`.",
        values: { audio: "only the audio stream (m=audio) is touched." },
      },
    ],
    returns: "1 on success, -1 on error (no SDP, parse failure).",
    ims:
      "AMR payload formats per RFC 4867: octet-align=1 vs. the default bandwidth-efficient mode. TS 26.114 " +
      "lets an MTSI client offer both.",
    pitfalls:
      "The detection is a heuristic: it looks at how the fmtp line starts, not for the absence of `octet-align=1`.",
    docUrl: DOC + "sdpops.html#sdpops.f.remove_codecs_by_id",
  },

  /* ------------------------------------------------------------------ */
  /* htable: shared-memory tables, locks and iterators                  */
  /* ------------------------------------------------------------------ */
  {
    name: "sht_lock",
    module: "htable",
    summary:
      "Locks the hash-table slot that holds the given key; EasyIMS uses it as a named mutex around check-and-set code.",
    details:
      "The argument is `table=>key`. htable locks per slot, not per table, so the lock only serialises code " +
      "that locks the same key. EasyIMS uses fixed lock names:\n\n" +
      "- `ipsec_clients=>ipsec_clients_lock` around reads and writes of `ipsec_clients`. That table records, " +
      "per UE source IP, that the UE's REGISTER carried Security-Client, so its traffic must go through " +
      "`ipsec_forward()`.\n" +
      "- `natping=>natpinglock` and `natpingfrom=>natpingfromlock` around the NAT keepalive tables.\n" +
      "- `rtp_manage_lock=>offer_lock`, `answer_lock`, `ast_mo_answer_lock`, `mo_aar_lock` and `mt_aar_lock` " +
      'around the "has this dialog already been sent to rtpengine or the PCRF/PCF" flags. Without them two ' +
      "workers handling a retransmission could both call `rtpengine_manage()` and get two relays for one offer.\n" +
      "- `n5_auth_dedup=>mo::<Call-ID>` and `mt::<Call-ID>`: here the locked key is the data key, so the " +
      "check of the last CSeq and the write of the new one happen as one atomic step.",
    params: [
      {
        name: "htable=>key",
        doc: "Table name and key whose slot is locked (may contain variables).",
        as: "htkey",
      },
    ],
    returns: "1 on success; -1 if the table does not exist.",
    pitfalls:
      "The lock is re-entrant only within the same process, so the same process must unlock it: always pair " +
      "it with `sht_unlock()` on every path, including early `return`s. Keep the locked section short: " +
      "EasyIMS locks only the check-and-set, never the `rtpengine_manage()` or HTTP call itself.",
    docUrl: DOC + "htable.html#htable.f.sht_lock",
  },
  {
    name: "sht_unlock",
    module: "htable",
    summary:
      "Releases a slot lock taken with `sht_lock()` on the same `table=>key`.",
    details:
      "Every `sht_lock()` in the P-CSCF script has a matching `sht_unlock()` a few lines later. If one were " +
      "missed, every other worker that needs the same lock would block, and the P-CSCF would stop processing " +
      "those requests.",
    params: [
      {
        name: "htable=>key",
        doc: "The same table and key given to `sht_lock()`.",
        as: "htkey",
      },
    ],
    returns: "1 on success; -1 if the table does not exist.",
    docUrl: DOC + "htable.html#htable.f.sht_unlock",
  },
  {
    name: "sht_rm",
    module: "htable",
    summary:
      "Deletes one item from a hash table (the same as assigning `$null` to it).",
    details:
      "P-CSCF uses (all N5):\n\n" +
      "- `mo_call_id_to_call_app_session_and_ue_ip_map` / `mt_call_id_to_call_app_session_and_ue_ip_map`, keyed " +
      "by Call-ID. The value starts `<AppSessionId>;<UE IP>`. The entry is removed when the call's session is " +
      "deleted; when a PATCH to the stored AppSession fails (the PCF has probably lost it), so the next attempt " +
      "POSTs a new session; and in route[N5_SESSION_GONE] when the PCF reports the session terminated.\n" +
      "- `n5_reg`, keyed by UE address (value `<AppSessionId>;<Call-ID>`): removed on de-registration, on a " +
      "network de-registration seen in a reg-event NOTIFY (route[N5_REG_NOTIFY]), and on a PCF termination. " +
      "Removing it explicitly means its later expiry does not queue a second delete.\n" +
      "- `n5_gone`, keyed by AppSessionId (the queue of sessions to delete at the PCF): route[N5_REAPER] " +
      "removes each entry it takes before sending the delete.\n" +
      "- `ue_acc` and `ue_access`, keyed by UE address (the access record the GUI shows, and the access the " +
      "routes use): route[UE_ACCESS_FORGET] removes both when the UE's last registered contact goes, whatever " +
      "removed it, so a UE that left stops being counted at once; route[UE_ACCESS_RECONCILE] removes those of " +
      "UEs no longer registered after a restart.\n" +
      "- `n5_unreg`, keyed by UE address: route[N5_REG_UNREGISTER] removes each entry it takes.",
    params: [
      { name: "htname", doc: "Table name.", as: "htable" },
      { name: "itname", doc: "Item key (may contain variables, e.g. `$ci`)." },
    ],
    returns:
      "1 on success (also when the key did not exist); -1 if the table is unknown.",
    docUrl: DOC + "htable.html#htable.f.sht_rm",
  },
  {
    name: "sht_reset",
    module: "htable",
    summary: "Empties a hash table: every item is deleted.",
    details:
      "Route[UE_ACCESS_RECONCILE] empties its scratch tables `ue_acc_reg` and `ue_acc_stale` before and after use.",
    params: [{ name: "htname", doc: "Table name.", as: "htable" }],
    returns: "1 on success; -1 if the table is unknown.",
    docUrl: DOC + "htable.html#htable.f.sht_reset",
  },
  {
    name: "sht_iterator_start",
    module: "htable",
    summary: "Starts a named iterator over all items of a hash table.",
    details:
      "Uses in the P-CSCF:\n\n" +
      "- route[NATPING] (rtimer, every 30 s): iterates `natping` (key: the UE's address URI, value: its Contact) " +
      "and sends each UE an OPTIONS keepalive with `uac_req_send()`.\n" +
      "- route[N5_FIND_SESSION] (iterator `n5f`): when the PCF sends a notification, finds which session its " +
      "AppSessionId belongs to. It searches `n5_reg` (registration sessions) and then the MO and MT call maps, " +
      "one item at a time. This linear search is acceptable because notifications are rare.\n" +
      "- route[N5_REAPER] (rtimer, every 10 s, iterator `n5g`): takes one entry from `n5_gone` per pass, closes " +
      "the iterator, then deletes that application session at the PCF. It handles up to 20 entries per run.\n" +
      "- route[N5_REG_UNREGISTER] (iterator `nui`): the same one-entry pattern over `n5_unreg`.\n" +
      "- route[UE_ACCESS_RECONCILE] (iterator `rci`): walks `ue_acc`, `ue_access` and then `ue_acc_stale` once after a start.",
    params: [
      {
        name: "iname",
        doc: "Iterator name (`nat_iterator`, `n5f`, `n5g`, `nui`, `rci`).",
        as: "iterator",
      },
      {
        name: "hname",
        doc: "Table to walk (may be a variable, e.g. `$var(n5f_map)`).",
        as: "htable",
      },
    ],
    returns:
      "1 on success; -1 if the table does not exist or no iterator slot is free (at most 4).",
    pitfalls:
      "While an item is held, its slot stays locked. Changing the table between start and end can deadlock. " +
      "That is why the reaper ends the iterator before it calls `sht_rm()` and sends the delete.",
    docUrl: DOC + "htable.html#htable.f.sht_iterator_start",
  },
  {
    name: "sht_iterator_next",
    module: "htable",
    summary:
      "Advances the htable iterator; the current item is in `$shtitkey(iname)` / `$shtitval(iname)`. False when the table is exhausted.",
    details:
      "In route[NATPING] the loop builds `$uac_req(...)` from the key (the UE's address, used as the " +
      "outbound proxy) and the value (the UE Contact, used as R-URI and To). In route[N5_FIND_SESSION] the " +
      "loop compares the first `;`-separated field of each value with the notified AppSessionId and stops at " +
      "the first match with `break`. In route[N5_REAPER] it is called once inside an `if`, to take a single entry.",
    params: [{ name: "iname", doc: "Iterator name.", as: "iterator" }],
    returns:
      "true when an item is available; false when there are no more items.",
    docUrl: DOC + "htable.html#htable.f.sht_iterator_next",
  },
  {
    name: "sht_iterator_end",
    module: "htable",
    summary: "Closes the htable iterator and releases the slot lock it holds.",
    params: [
      {
        name: "iname",
        doc: "The name given to `sht_iterator_start()`.",
        as: "iterator",
      },
    ],
    returns: "1 on success.",
    pitfalls:
      "If it is skipped (e.g. by an early `exit`), a slot stays locked and other workers using that table block.",
    docUrl: DOC + "htable.html#htable.f.sht_iterator_end",
  },

  /* ------------------------------------------------------------------ */
  /* dispatcher: destination sets with probing and failover             */
  /* ------------------------------------------------------------------ */
  {
    name: "ds_select_domain",
    module: "dispatcher",
    summary:
      "Picks an active destination from a dispatcher set and writes its host:port into the Request-URI; in the S-CSCF this selects the PSTN gateway.",
    details:
      "In the S-CSCF, dispatcher set 1 is the PSTN gateway `ibcf.<domain>:<port>` (the Asterisk gateway of " +
      "ADR 0025). It is present only while the PSTN gateway is enabled; the S-CSCF acts as the BGCF. " +
      'route[PSTN] calls `ds_select_domain("1", "4")` for numbers the HSS does not know ' +
      '(failure_route[ONNET_failure] on 604 "HSS User Unknown") and when no TRF is named. ' +
      "failure_route[TRF_failure] calls it after a TRF attempt fails. On success the script arms " +
      "`pstn_reply`/`PSTN_failure` and calls `t_relay()`.\n\n" +
      "Algorithm 4 is round-robin. Because the module `flags` include 2 (failover), the destinations not " +
      "chosen are stored in an XAVP for `ds_next_domain()`. The set is probed with OPTIONS every 15 s " +
      "(`ds_probing_mode` 1). A 2xx, 404 or 480 reply keeps the gateway active; a gateway that stops " +
      "answering is marked inactive and is not selected.",
    params: [
      {
        name: "set",
        doc: 'Dispatcher set id: "1" = PSTN gateway (S-CSCF dispatcher.list).',
        values: {
          "1": "dispatcher set 1, which on the S-CSCF holds the PSTN gateway(s) (dispatcher.list, written from the PSTN settings).",
        },
      },
      {
        name: "alg",
        doc: '"4" = round-robin.',
        values: {
          "4": "round-robin: each call takes the next gateway in the set.",
        },
      },
      {
        name: "limit (optional)",
        doc: "Maximum number of destinations to keep for failover. Not used.",
      },
    ],
    returns:
      "true when a destination was set; false when the set is empty or every destination is inactive. " +
      "EasyIMS then answers 503 (with Retry-After: 30 in route[PSTN]).",
    ims:
      "BGCF function (TS 24.229 §5.6): the S-CSCF chooses the breakout point to the PSTN for numbers that do " +
      "not belong to an IMS subscriber.",
    pitfalls:
      "It rewrites the R-URI host, not `$du`. The script clears `$du` first so an old outbound proxy does not " +
      "override the selection. With the gateway turned off, set 1 is empty, so the call always ends in 503 or " +
      "404 (route[PSTN] answers 404 directly when WITH_PSTN_GW is not defined).",
    docUrl: DOC + "dispatcher.html#dispatcher.f.ds_select_domain",
  },
  {
    name: "ds_next_domain",
    module: "dispatcher",
    summary:
      "Takes the next PSTN gateway from the failover list kept by `ds_select_domain()` and writes it into the Request-URI.",
    details:
      "failure_route[PSTN_failure] (S-CSCF) calls it when the gateway timed out (`t_branch_timeout()`) or " +
      "answered 503. If another destination exists, it re-arms `pstn_reply`/`PSTN_failure` and relays " +
      "again. Any other final answer (busy, unallocated number, declined) is the call's result and goes back " +
      "to the caller unchanged.",
    returns:
      "true when another destination was set; false when none is left. After a timeout with no other " +
      'gateway, EasyIMS answers 503 "PSTN gateway not answering" with Retry-After: 30.',
    pitfalls:
      "dispatcher.list has a single gateway entry, so in practice it returns false and the 503 is sent at once.",
    docUrl: DOC + "dispatcher.html",
  },
  {
    name: "ds_select_dst",
    module: "dispatcher",
    summary:
      "Picks an active destination from a dispatcher set and sets it as the outbound proxy (`$du`), leaving the Request-URI unchanged.",
    details:
      "This path is not active in EasyIMS's generated configuration:\n\n" +
      '- P-CSCF: `ds_select_dst(DISPATCHER_LIST_SBC, "4")` exists only under WITH_SBC, which EasyIMS never ' +
      "defines. Set 1 in the P-CSCF dispatcher.list is the I-CSCF; it is probed but not used for routing.\n" +
      '- I-CSCF: route[PSTN] calls `ds_select_dst("1", "4")` only under PEERING, which is not defined. ' +
      "In EasyIMS, PSTN breakout happens in the S-CSCF.",
    params: [
      {
        name: "set",
        doc: "Dispatcher set id.",
        values: {
          "1": "dispatcher set 1, which on the S-CSCF holds the PSTN gateway(s) (dispatcher.list, written from the PSTN settings).",
        },
      },
      {
        name: "alg",
        doc: '"4" = round-robin.',
        values: {
          "4": "round-robin: each call takes the next destination in the set.",
        },
      },
    ],
    returns:
      "true when `$du` was set; false when no active destination exists. The scripts then answer 503.",
    pitfalls: "With `force_dst` 1 an existing `$du` is overwritten.",
    docUrl: DOC + "dispatcher.html#dispatcher.f.ds_select_dst",
  },
  {
    name: "ds_next_dst",
    module: "dispatcher",
    summary:
      "Moves to the next destination of the failover list and sets it as `$du`.",
    details:
      "Called in failure_route[SBC_failure] (P-CSCF) and failure_route[PSTN_failure] (I-CSCF) after a timeout " +
      "or 5xx/6xx. Both run only when the dormant `ds_select_dst()` paths are compiled in (WITH_SBC / " +
      "PEERING), so it is unused in EasyIMS.",
    returns:
      "true when another destination was set; false when the list is exhausted (the scripts then reply 503/504).",
    docUrl: DOC + "dispatcher.html",
  },
  {
    name: "ds_is_from_list",
    module: "dispatcher",
    summary:
      "True when the request's source address matches a destination in the dispatcher list.",
    details:
      "Without arguments it matches the source IP and port against every set, ignoring the protocol. In the " +
      "P-CSCF it exempts trusted peers from the flood checks (WITH_ANTIFLOOD) and from the failed-auth IP ban " +
      "(WITH_IPBLOCK). With `DISPATCHER_LIST_SBC` it recognises calls returning from an SBC (WITH_SBC). " +
      "None of these defines is set by EasyIMS, so the function is dormant.",
    params: [
      { name: "groupid (optional)", doc: "Set to match; omitted = all sets." },
      {
        name: "mode (optional)",
        doc: "Bitmask for port/protocol/state matching; default ignores protocol.",
      },
    ],
    returns: "true on a match; false otherwise.",
    pitfalls:
      "dispatcher.list uses host names, so the match is against the addresses they resolved to when the list was loaded.",
    docUrl: DOC + "dispatcher.html#dispatcher.f.ds_is_from_list",
  },

  /* ------------------------------------------------------------------ */
  /* nathelper                                                          */
  /* ------------------------------------------------------------------ */
  {
    name: "add_contact_alias",
    module: "nathelper",
    summary:
      "Appends `;alias=<ip>~<port>~<proto>` (the address the message really came from) to the Contact URI, so later requests to that Contact reach the UE through its NAT or TCP connection.",
    details:
      "The P-CSCF calls it for INVITE and REGISTER from the UE (request_route, before route[MO] or " +
      "route[REGISTER]), and in route[ADD_CONTACT_ALIAS_ONCE] for replies on the terminating side " +
      "(route[NATMANAGE]). The transport code is 1 = UDP, 2 = TCP, 3 = TLS.\n\n" +
      "Without arguments the parameter is added only if the source IP, port or transport differs from the " +
      "Contact. If the Contact host is not an IP address, the alias is always added.",
    returns:
      "1 when the alias was added; 2 when it was not needed (no Contact, or the Contact already matches " +
      "the source); -1 on error, including a second call for the same message.",
    pitfalls:
      "It does not check for an earlier alias in a message that already passed through the P-CSCF. In a " +
      "UE-to-UE call both legs cross the same P-CSCF, so a reply re-entered route[NATMANAGE] and got a " +
      "second `;alias=` that pointed at the I-CSCF. Later in-dialog requests were then sent to the I-CSCF and " +
      "answered 477. route[ADD_CONTACT_ALIAS_ONCE] therefore skips the call when the Contact already contains `alias=`.",
    docUrl: DOC + "nathelper.html#nathelper.f.add_contact_alias",
  },
  {
    name: "handle_ruri_alias",
    module: "nathelper",
    summary:
      "If the Request-URI carries `;alias=`, removes it and sets `$du` to the aliased ip:port/transport, so the request goes to the UE's real address.",
    details:
      "Used in the P-CSCF for requests to the UE. In route[WITHINDLG], after `loose_route()`, it runs when no " +
      "`$du` was set. In the terminating branch of request_route it runs before route[MT]: there the script " +
      "then clears `$du` again and delivers to the R-URI host:port, keeping only the return code to set " +
      "FLT_NAT. The R-URI itself loses the alias parameter.",
    params: [
      {
        name: "mode (optional)",
        doc: "0 or omitted = use the first alias; other = the last one. Not used.",
      },
    ],
    returns:
      "1 when an alias was found, `$du` set and the R-URI rewritten; 2 when there was no alias; -1 on error. " +
      "The scripts read `$rc == 1` to set FLT_NAT.",
    pitfalls:
      "It uses the first `;alias=`. A Contact with two aliases therefore routes to the wrong host; see " +
      "`add_contact_alias()`.",
    docUrl: DOC + "nathelper.html#nathelper.f.handle_ruri_alias",
  },

  /* ------------------------------------------------------------------ */
  /* rtpengine                                                          */
  /* ------------------------------------------------------------------ */
  {
    name: "rtpengine_manage",
    module: "rtpengine",
    summary:
      "Sends the SDP to rtpengine (the IMS-AGW media relay) as an offer, answer or delete, depending on the message, and replaces the SDP's addresses with relay ports.",
    details:
      "The P-CSCF talks to one rtpengine set (`setid` 1, `ims-agw.<domain>:2223`, ng protocol). It decides " +
      "the operation itself:\n\n" +
      "- BYE, CANCEL, a reply ≥ 300, or an INVITE handled in a failure_route: **delete** (relay released).\n" +
      "- INVITE or UPDATE with SDP: **offer**.\n" +
      "- ACK or PRACK with SDP, and 1xx/2xx with SDP to an INVITE that carried SDP: **answer**.\n" +
      "- A 1xx/2xx with SDP to an INVITE without SDP: **offer** (late offer).\n\n" +
      "Flags come from the ENC_* / DEC_* routes in route/rtp.cfg, chosen by the UE's transport. For a UE on " +
      "UDP/TCP, DEC_RTP (MO) offers towards the core with `replace-origin replace-session-connection " +
      "ICE=remove RTP AVP` and answers towards the UE with `ICE=remove` too. ENC_RTP (MT) is the mirror. " +
      "`replace-origin` and `replace-session-connection` rewrite the o= and session c= addresses. " +
      "`ICE=force` makes rtpengine the only ICE candidate; `ICE=remove` strips ICE. `RTP AVP` selects plain " +
      "RTP/AVP. Phones on UDP/TCP never get ICE: not in UE-to-UE calls, and not in calls the IMS answers " +
      "itself (the test number, voicemail).\n\n" +
      "Calls without flags (in-dialog requests and replies, BYE, failure_route) reuse the call's existing " +
      "rtpengine session. Initial offers and answers are protected by `sht_lock` and dialog-variable flags, " +
      "so a retransmission does not create a second relay.",
    params: [
      {
        name: "flags (optional)",
        doc: "rtpengine flag string, here `$avp(rtpproxy_offer_flags)` or `$avp(rtpproxy_answer_flags)`.",
      },
    ],
    returns:
      "1 when rtpengine accepted the command and the SDP was rewritten; -1 for a method it does not handle " +
      "(e.g. OPTIONS), a message without SDP where SDP is needed, or no reply from rtpengine.",
    ims:
      "The P-CSCF with rtpengine provides the IMS Access Gateway (IMS-AGW) function: media anchoring and " +
      "NAT traversal at the edge of the IMS (TS 23.334 IMS-ALG/IMS-AGW).",
    pitfalls:
      "rtpengine reads the parsed SDP. Edits staged by sdpops must be committed with `msg_apply_changes()` " +
      "first, or rtpengine sees the old body. `extra_id_pv` ($avp(extra_id) = mo/mt) is set, but EasyIMS " +
      "does not pass `via-branch`, so it has no effect.",
    docUrl: DOC + "rtpengine.html#rtpengine.f.rtpengine_manage",
  },
  {
    name: "play_media",
    module: "rtpengine",
    summary:
      "S-CSCF: asks rtpengine to play a sound file into a call's media, to one side of the call.",
    details:
      "Used by route[RINGBACK_REPLY] (RINGBACK_NETWORK: the ringback played to the caller while the called phone rings) and by event_route[charging:outofcredit] (RO_WARNING_TONE): the out-of-credit warning tone, played to the subscriber who pays RO_WARNING_SECS before ims_charging ends the call. The S-CSCF doesn't relay media itself; it sends the `play media` command to the same rtpengine the P-CSCF anchors the call's media in (RTPENGINE_SOCK, ims-agw.<domain>:2223), which finds the call by Call-ID and tag.\n\n" +
      "The flags are `key=value` words separated by spaces: `call-id=` the call, `from-tag=` the side that hears the file (the caller's From tag, or the called subscriber's To tag for terminating charging), `file=` the WAV file on the relay's host (RO_TONE_FILE).",
    params: [
      {
        name: "flags",
        doc: "The rtpengine flags as one string, here `$var(f)`: `call-id=<Call-ID> from-tag=<tag> file=<RO_TONE_FILE>`.",
      },
    ],
    returns:
      "1 when rtpengine accepted the command; -1 when it refused it (no such call, no such file) or didn't answer. The script only logs a failure: the call still ends on time.",
    pitfalls:
      "The file must exist on the media relay's host, which reads it itself; the S-CSCF never opens it.",
    docUrl: DOC + "rtpengine.html#rtpengine.f.play_media",
  },

  {
    name: "stop_media",
    module: "rtpengine",
    summary:
      "S-CSCF: asks rtpengine to stop the sound file it plays into a call (the ringback).",
    details:
      "Used by route[RINGBACK_STOP]: when the called phone answers, the call ends or is refused, or the called side's own early media starts, the ringback stops. The command goes to the same rtpengine as `play_media()`, which finds the call by Call-ID and tag.",
    params: [
      {
        name: "flags",
        doc: "The rtpengine flags as one string, here `$var(f)`: `call-id=<Call-ID> from-tag=<tag>`, the call and the side that hears the file.",
      },
    ],
    returns:
      "1 when rtpengine stopped it; -1 when it refused (no such call, nothing playing) or didn't answer. The script only logs it at debug level.",
    docUrl: DOC + "rtpengine.html#rtpengine.f.stop_media",
  },

  /* ------------------------------------------------------------------ */
  /* sqlops                                                             */
  /* ------------------------------------------------------------------ */
  {
    name: "sql_query",
    module: "sqlops",
    summary:
      "Runs an SQL query on the P-CSCF's own MySQL database (connection `pcscf`) and stores the rows under a result name read with `$dbr(...)`.",
    details:
      "Two read-only uses, both to rebuild in-memory tables after a restart:\n\n" +
      "- route[preload_pcscf] (first NATPING timer run, once per process start): reads " +
      "`aor, received, received_port, received_proto` from `pcscf_location` and fills `natping`, so " +
      "keepalives resume for UEs registered before the restart.\n" +
      "- event_route[core:worker-one-init] (WITH_IPSEC): reads the distinct `received` addresses of contacts " +
      "with IPsec (`security_type = 1 or t_security_type = 1`) and refills `ipsec_clients`. This table " +
      "decides whether requests and replies go through `ipsec_forward()`.\n\n" +
      "The module is loaded only when WITH_NATPING or WITH_IPSEC needs it (WITH_SQLOPS).",
    params: [
      {
        name: "connection",
        doc: "`pcscf` (sqlcon to the local pcscf database).",
        as: "sqlcon",
      },
      { name: "query", doc: "SQL text.", as: "sql" },
      {
        name: "result (optional)",
        doc: "Result name (`resultset`, `ipsecc`).",
        as: "sqlres",
      },
    ],
    returns:
      "1 = success with at least one row; 2 = success with no rows; 3 = rows returned but no result name " +
      "given; -1 = parameter or query error.",
    pitfalls:
      "Preloaded NAT-ping entries use the received port, not the UE's IPsec protected port, and have no " +
      "`natpingfrom` socket, so after a restart those keepalives leave from the default socket until the UE " +
      "re-registers.",
    docUrl: DOC + "sqlops.html",
  },
  {
    name: "sql_result_free",
    module: "sqlops",
    summary: "Frees the stored result of an earlier `sql_query()`.",
    details:
      "Called at the end of route[preload_pcscf] (`resultset`) and event_route[core:worker-one-init] (`ipsecc`).",
    params: [{ name: "result", doc: "Result name.", as: "sqlres" }],
    returns: "1 on success.",
    pitfalls:
      "The result stays in the worker's private (pkg) memory until it is freed.",
    docUrl: DOC + "sqlops.html",
  },

  /* ------------------------------------------------------------------ */
  /* uac                                                                */
  /* ------------------------------------------------------------------ */
  {
    name: "uac_req_send",
    module: "uac",
    summary:
      "Sends a new SIP request built from the `$uac_req(...)` variables; the P-CSCF uses it for the OPTIONS NAT/IPsec keepalive to each registered UE.",
    details:
      "route[NATPING] (rtimer, every 30 s, WITH_NATPING) sets, for each `natping` entry:\n\n" +
      "- method OPTIONS\n" +
      "- R-URI and To = the UE Contact\n" +
      "- From = PCSCF_URL\n" +
      "- outbound proxy (`ouri`) = the UE's address: its IPsec protected server port when IPsec is in use, " +
      "otherwise the source port\n" +
      "- local socket (`sock`) from `natpingfrom`: the P-CSCF's protected client port under IPsec\n" +
      "- `evroute` = 1\n\n" +
      "The request runs as a tm transaction. When it completes, event_route[uac:reply] runs with " +
      "`$uac_req(evtype)` (1 = a reply arrived, 2 = no reply/failure) and `$uac_req(evcode)`. After more " +
      "than 10 consecutive pings without a reply (evtype 2) the P-CSCF tears down the UE's IPsec SAs " +
      "(`ipsec_destroy_by_contact`), unregisters the contact (`pcscf_unregister`) and removes it from the keepalive tables.",
    returns:
      "1 when the request was handed to tm; -1 on a missing field or send error.",
    ims:
      "Keeps the UE's NAT binding and the IPsec SA path alive between re-registrations, and detects UEs that " +
      "went away without de-registering.",
    pitfalls:
      "Only an OPTIONS that got no reply counts as a failure. EasyIMS: any reply proves the UE is reachable; " +
      "iPhones answer 486 during a call, and counting that de-registered them after a five-minute call.",
    docUrl: DOC + "uac.html#uac.f.uac_req_send",
  },

  /* ------------------------------------------------------------------ */
  /* xhttp / xhttp_prom / xmlrpc                                         */
  /* ------------------------------------------------------------------ */
  {
    name: "xhttp_reply",
    module: "xhttp",
    summary:
      "Sends the HTTP response for a request handled in event_route[xhttp:request].",
    details:
      "In all three CSCFs event_route[xhttp:request] first calls route(PROMETHEUS), which answers a metrics " +
      "scrape and exits. Any other HTTP request, on any socket, gets `404 Not Found` (text/plain) and the " +
      "connection is closed (`set_reply_close()`). xhttp is loaded when WITH_PROMETHEUS (or WITH_WEBSOCKET) is set.",
    params: [
      { name: "code", doc: 'HTTP status, "404".', as: "httpcode" },
      { name: "reason", doc: "Reason phrase.", as: "reason" },
      { name: "ctype", doc: "Content-Type.", as: "mime" },
      { name: "body", doc: "Response body." },
    ],
    returns: "1 when the reply was sent; -1 on error.",
    docUrl: DOC + "xhttp.html#xhttp.f.xhttp_reply",
  },
  {
    name: "prom_check_uri",
    module: "xhttp_prom",
    summary: "True when the HTTP request path is `/metrics`.",
    details:
      "route[PROMETHEUS] answers only when three things are true: the request arrived on 127.0.0.1, on the " +
      "CSCF's loopback metrics port (`PROM_PORT`), and the path is `/metrics`. Only the local Prometheus can " +
      "scrape it (ADR 0019).",
    returns: "true for /metrics; false otherwise.",
    docUrl: DOC + "xhttp_prom.html#xhttp_prom.f.prom_check_uri",
  },
  {
    name: "prom_counter_inc",
    module: "xhttp_prom",
    summary:
      "Adds a number to one of EasyIMS's own counters, for the label values given; Prometheus reads it as `kamailio_<name>`.",
    details:
      "The counters are declared with modparam `prom_counter` (only when metrics are on, `WITH_PROMETHEUS`) and " +
      "feed the IMS: VoWiFi dashboard:\n\n" +
      "- `pcscf_access_changes` (labels from, to, source): route[UE_ACCESS_FACT] adds 1 when a UE's access " +
      "changes, e.g. `nr` to `wifi` from `sip` (its own P-Access-Network-Info) or from an `rx`/`n5` report.\n" +
      "- `pcscf_answered_calls` (labels access, dir): the MO_reply and MT_reply routes add 1 for the 200 OK " +
      "of an initial INVITE (no To tag yet), with the UE's access and `mo` or `mt`. The 200 OK is counted " +
      "whether or not it carries SDP: on calls with preconditions the SDP answer comes in a 183.\n\n" +
      "Each label combination is a series of its own. The counters live in shared memory and start from 0 " +
      "when the P-CSCF restarts; Prometheus's `increase()` handles that.",
    params: [
      { name: "name", doc: "The counter, as declared with `prom_counter`." },
      {
        name: "number",
        doc: "What to add, a positive number (EasyIMS adds 1).",
      },
      {
        name: "l0",
        doc: "The first label value: `from` (pcscf_access_changes) or `access` (pcscf_answered_calls).",
      },
      {
        name: "l1 (optional)",
        doc: "The second label value: `to` or `dir` (`mo`, `mt`).",
      },
      {
        name: "l2 (optional)",
        doc: "The third label value: `source` (`sip`, `rx`, `n5`); pcscf_answered_calls has no third label.",
      },
    ],
    returns:
      "1 on success; -1 when the counter isn't declared or a label is missing.",
    docUrl: DOC + "xhttp_prom.html#xhttp_prom.f.prom_counter_inc",
  },
  {
    name: "prom_dispatch",
    module: "xhttp_prom",
    summary:
      'Answers the scrape with every Kamailio statistic in Prometheus text format (`xhttp_prom_stats` "all", plus uptime).',
    details:
      "Core, tm, sl, dialog, IMS-module and script statistics are exported, e.g. the P-CSCF's " +
      "`register_success`, `register_failed`, `register_time` and `n5_auth_failed`, which Prometheus reads as " +
      "`kamailio_script_<name>`. The route then `exit`s.",
    returns: "1 when the response was sent.",
    docUrl: DOC + "xhttp_prom.html#xhttp_prom.f.prom_dispatch",
  },
  {
    name: "nghttp2_reply",
    module: "nghttp2",
    summary:
      "Answers the HTTP/2 request handled in event_route[nghttp2:request]; the P-CSCF uses it to acknowledge the PCF's N5 notifications.",
    details:
      "With WITH_N5 the P-CSCF runs an embedded HTTP/2 server without TLS (nghttp2, in its own process) on " +
      "`N5_BIND_IP:N5_BIND_PORT`. That is the `notifUri` every application session it creates names, and " +
      "the PCF posts there directly, not through the SCP. event_route[nghttp2:request] reads `$nghttp2(method)`, " +
      "`$nghttp2(path)`, `$nghttp2(srcip)` and `$nghttp2(data)`:\n\n" +
      "- `POST {notifUri}/terminate` or `POST {notifUri}/notify`: the script looks up the session, logs it, " +
      "traces it with `hlog()`, and answers `204` with an empty body. It answers 204 even when the session is " +
      "unknown, because the session is gone either way. The work that follows (ending a call, queueing the " +
      "delete in `n5_gone`) does not wait for the PCF.\n" +
      "- Anything else: `404` with an empty body, then `exit`.",
    params: [
      {
        name: "code",
        doc: 'HTTP status as a string ("204", "404").',
        as: "httpcode",
      },
      {
        name: "body",
        doc: "Response body; EasyIMS sends an empty string.",
        values: { "": "an empty body." },
      },
    ],
    returns:
      "1 when the reply was queued for the stream; -1 on error (e.g. called outside the nghttp2 event route).",
    ims:
      "Npcf_PolicyAuthorization_Notify (TS 29.514 §4.2.5, §5.5.1): Notify for subscribed events " +
      "(e.g. FAILED_RESOURCES_ALLOCATION, ACCESS_TYPE_CHANGE) and Terminate when the PCF ends the " +
      "application session (e.g. the UE's PDU session was released). The AF answers 204 No Content.",
    pitfalls:
      "The listener has no TLS and no authentication. Bind it only to the P-CSCF's N5 address, which the " +
      "PCF can reach.",
    docUrl: DOC + "nghttp2.html#nghttp2.f.nghttp2_reply",
  },
  {
    name: "jsonrpc_exec",
    module: "jsonrpcs",
    summary:
      "Runs a Kamailio RPC command from the script; the result is read with `$jsonrpl(code)`, `$jsonrpl(text)` and `$jsonrpl(body)`.",
    details:
      "route[N5_END_CALL] (P-CSCF, WITH_N5) uses it to end a call whose N5 session the PCF terminated, or " +
      "whose media could not get its QoS (FAILED_RESOURCES_ALLOCATION). The notification arrives in the " +
      "nghttp2 process, outside any SIP message, where `dlg_terminate()` cannot be used. The script therefore " +
      "finds the dialog with `dlg_get(Call-ID, from-tag, to-tag)` and calls ims_dialog's " +
      "`dlg2.end_dlg` RPC with the dialog's `$dlg(h_entry)`, `$dlg(h_id)` and an extra header " +
      '`Reason: SIP;cause=503;text="Service Unavailable"`. ims_dialog then sends BYE to both sides of a ' +
      "confirmed call. A call still being set up gets 488 to the caller and CANCEL to the callee.",
    params: [
      {
        name: "cmd",
        doc: "A complete JSON-RPC 2.0 request document (may contain variables).",
      },
    ],
    returns:
      "1 when the command was run. Whether the RPC succeeded is in `$jsonrpl(code)`: 200 = done; e.g. 404 " +
      '"Dialog not found" when the call ended in the meantime.',
    ims: "Network-initiated session release on loss of bearer or QoS (TS 24.229 §5.2.8.1.2).",
    pitfalls:
      "`dlg2.end_dlg` takes the dialog's hash entry and id, not its Call-ID. A dialog that ended between " +
      "`dlg_get()` and the RPC returns a fault, which the script logs as a warning.",
    docUrl: DOC + "jsonrpcs.html#jsonrpcs.f.jsonrpc_exec",
  },
  {
    name: "dispatch_rpc",
    module: "xmlrpc",
    summary:
      "Runs the XML-RPC management command in an HTTP POST/GET body and sends the result.",
    details:
      "Called in route[XMLRPC] (I-CSCF, S-CSCF) for requests from whitelisted addresses. The route and the " +
      "xmlrpc module are compiled in only with WITH_XMLRPC, which EasyIMS does not define. EasyIMS manages " +
      "Kamailio over the ctl/jsonrpcs control socket instead.",
    returns: "1 after the RPC was processed.",
    docUrl: DOC + "xmlrpc.html#xmlrpc.f.dispatch_rpc",
  },

  /* ------------------------------------------------------------------ */
  /* siptrace                                                           */
  /* ------------------------------------------------------------------ */
  {
    name: "hlog",
    module: "siptrace",
    summary:
      'Sends a text log record as a HEPv3 packet (protocol type 100, "log") to the capture node, correlated to a Call-ID; the P-CSCF uses it to put N5 HTTP exchanges into the SIP trace.',
    details:
      "route[N5_TRACE_REQ] and route[N5_TRACE_RSP] (WITH_N5) build an HTTP/2-style text: the request line " +
      "or status, the SBI headers, an `x-easyims-n5: registration|call` marker, the request echo and " +
      "`location` on a 201, then the JSON body. For notifications the PCF sends to the P-CSCF, an " +
      "`x-easyims-from: <PCF address>` marker shows that the request came in. The routes call " +
      '`hlog("$var(n5_cid)", "$var(n5_trace)")`. The ' +
      "EasyIMS trace collector (`CAPTURE_NODE`, 127.0.10.80:9060) draws the record as P-CSCF ↔ PCF inside " +
      "that call's or registration's dialog.\n\n" +
      "`hlog()` sends whatever the siptrace status is, so the routes first check `$shv(trace_on)`. " +
      "easyims-agent keeps that variable equal to `siptrace.status`. N5 carries no keys or OAuth tokens, so " +
      "the bodies are sent as they are.",
    params: [
      {
        name: "correlation_id (optional)",
        doc: "Correlation id, here the Call-ID of the call or REGISTER. Without it, the current message's Call-ID is used.",
      },
      { name: "message", doc: "The text to send." },
    ],
    returns:
      "1 when the packet was sent; -1 on error (e.g. no Call-ID, send failure).",
    pitfalls:
      "It is a UDP datagram sent outside the trace_on switch and outside any transaction. It needs the " +
      "`duplicate_uri` capture node, which is why the calls are inside `#!ifdef CAPTURE_NODE`.",
    docUrl: DOC + "siptrace.html#siptrace.f.hlog",
  },
  {
    name: "sip_trace_mode",
    module: "siptrace",
    summary:
      'Mirrors the current message and the rest of its transaction ("t") to the HEP capture node.',
    details:
      "Present in the request route of all three CSCFs under `CAPTURE_SCRIPT_MODE`, after `setflag(FLT_CAPTURE)`. " +
      "EasyIMS leaves this compiled out: tracing uses `trace_mode` 1 (every message sent or received at the " +
      "network layer is mirrored while `siptrace.status` is on), which can be switched by RPC without a " +
      "restart. Script transaction tracing would keep mirroring replies even when the status is off.",
    params: [
      {
        name: "tmode",
        doc: '"m" message, "t" transaction, "d" dialog (first letter counts).',
        values: {
          t: "transaction mode: the request and every reply of its transaction are mirrored to the capture node.",
        },
      },
    ],
    returns: "1 on success, -1 on error.",
    docUrl: DOC + "siptrace.html#siptrace.f.sip_trace_mode",
  },

  /* ------------------------------------------------------------------ */
  /* pike, enum, statistics, corex                                      */
  /* ------------------------------------------------------------------ */
  {
    name: "pike_check_req",
    module: "pike",
    summary:
      "Counts requests per source IP and returns false when the IP exceeds the configured request rate.",
    details:
      "P-CSCF request_route, under WITH_ANTIFLOOD, for out-of-dialog requests from addresses that are not " +
      "the P-CSCF itself or a dispatcher destination. When it returns false the IP is put in the `ipban` " +
      "table for 300 s and the request is dropped silently with `exit`. Limits: 16 requests per 2 s unit, " +
      "with a 4 s removal latency. EasyIMS does not define WITH_ANTIFLOOD, so pike is not loaded.",
    returns:
      "1 = not over the limit (also on internal error); -1 = IP already detected as flooding; -2 = IP " +
      "detected as flooding for the first time. Both negative values are false.",
    pitfalls:
      "Many UEs behind one carrier NAT share a source IP. An IP-based limit can block all of them at once.",
    docUrl: DOC + "pike.html#pike.f.pike_check_req",
  },
  {
    name: "enum_query",
    module: "enum",
    summary:
      "Looks up an E.164 Request-URI in ENUM (NAPTR under `e164.arpa.`) and rewrites the R-URI with the result.",
    details:
      "Only in the I-CSCF's route[lir_term_user_unknown] under PEERING. If the HSS does not know a tel: " +
      "target, ENUM is tried, and on failure the call goes to route[PSTN]. EasyIMS does not define PEERING " +
      'and has no ENUM zone. PSTN breakout is decided in the S-CSCF (604 "HSS User Unknown" → ' +
      "failure_route[ONNET_failure] → route[PSTN]).",
    params: [
      {
        name: "suffix (optional)",
        doc: "ENUM domain suffix; default from `domain_suffix` (ENUM_SUFFIX = e164.arpa.).",
      },
      {
        name: "service (optional)",
        doc: "NAPTR service to match; default e2u+sip.",
      },
    ],
    returns:
      "1 when the R-URI was rewritten; negative when there is no ENUM record or the R-URI is not an E.164 number.",
    docUrl: DOC + "enum.html#enum.f.enum_query",
  },
  {
    name: "update_stat",
    module: "statistics",
    summary: "Adds a value to a script-declared statistic counter.",
    details:
      'Counters declared with `modparam("statistics", "variable", ...)`. P-CSCF:\n\n' +
      "- `register_success` +1 and `register_time` + the REGISTER transaction's duration in ms, on a 2xx in " +
      "onreply_route[REGISTER_reply]. Average registration time = register_time / register_success.\n" +
      "- `register_failed` +1, in failure_route[REGISTER_failure] for 403/5xx/6xx (WITH_IPBLOCK) and for 408.\n" +
      "- `n5_auth_failed` +1 (WITH_N5), when the PCF refused an N5 policy authorization for a call or did " +
      "not answer (route[MO/MT_N5_CALL_PCF_POLICY_AUTH]).\n\n" +
      "S-CSCF counters (WITH_RO, online charging), one per decision of the charging routes: `charging_exempt`, " +
      "`charging_uncharged`, `charging_unreachable`, `charging_late_offer`, `charging_unattributed`, `charging_rejected`, " +
      "`charging_not_applicable`, `charging_refused_4010`, `charging_refused_4012`, `charging_refused_5030`, " +
      "`charging_refused_5031`, `charging_refused_other`, `charging_announced` and `charging_warned`. The Charging page's " +
      "Status tab, Health and the Overview's charging card read them.\n\n" +
      "Prometheus scrapes them as `kamailio_script_<name>`. The Overview error count uses `n5_auth_failed`.",
    params: [
      { name: "variable", doc: "Statistic name.", as: "stat" },
      {
        name: "value",
        doc: 'Signed amount to add, as a string ("+1", "+<ms>").',
      },
    ],
    returns:
      "1 on success; -1 if the statistic is unknown or the value is not a number.",
    docUrl: DOC + "statistics.html#statistics.f.update_stat",
  },
  {
    name: "append_branch",
    module: "corex",
    summary:
      "Adds a new branch to the destination set; with no arguments it uses the current R-URI and `$du`.",
    details:
      "failure_route[WITHINDLG_STALE_ROUTE] (P-CSCF): when an in-dialog request was answered 477, the stale " +
      "route pointed at the I-CSCF. The route clears `$du`, calls `append_branch()` and `t_relay()` again, so " +
      "the request goes straight to the R-URI. In a failure route the branch that failed has already been " +
      'used, so without a new branch `t_relay()` would have nothing to send ("no branches for forwarding").',
    params: [
      {
        name: "uri (optional)",
        doc: "R-URI of the new branch; default the current R-URI.",
      },
      { name: "q (optional)", doc: "q-value of the branch." },
    ],
    returns:
      "1 when the branch was added; -1 on error (e.g. too many branches).",
    docUrl: DOC + "corex.html#corex.f.append_branch",
  },

  /* ------------------------------------------------------------------ */
  /* ipops                                                              */
  /* ------------------------------------------------------------------ */
  {
    name: "is_in_subnet",
    module: "ipops",
    summary:
      "True when an IP address is inside one of a comma-separated list of CIDR prefixes.",
    details:
      "P-CSCF route[WIFI_POOL_CHECK] (only with WITH_WIFI_POOL_CHECK, Wi-Fi calling, ADR-0028): " +
      '`is_in_subnet("$si", UE_POOLS)` asks whether a REGISTER that says Wi-Fi comes from one of the UE ' +
      "pools declared under Network. An ePDG that uses the IMS APN gives the phone an address from the IMS " +
      "pool, as on LTE; an address outside every pool means the ePDG put the phone's session on another APN, " +
      "and the REGISTER is refused with 403.\n\n" +
      "IPv4 and IPv6 both work, but an address is only compared with prefixes of its own family: an IPv6 " +
      "address against a list of IPv4 pools is never inside. Spaces around the list items are ignored. " +
      "Kamailio 6.0.5 ipops_mod.c ki_ip_is_in_subnet() stops at the first prefix that matches.",
    params: [
      {
        name: "ip",
        doc: "The address to test, as text: here `$si`, the source address of the REGISTER (the phone's address inside the ePDG's tunnel).",
      },
      {
        name: "subnets_list",
        doc: "One CIDR prefix or a comma-separated list of them: here the define UE_POOLS, every declared UE pool.",
      },
    ],
    returns:
      "1 (true) when the address is inside one of the prefixes; -1 (false) when it is in none, is not an IP address, or is an IPv6 reference (`[::1]`). 0 (which would end the script) only if the address passes the parser but not inet_pton().",
    reads: ["{0} is inside {1}", "{0} is outside {1}"],
    ims: "ADR-0028: a phone on Wi-Fi calling gets its address from the APN its tunnel names (IKEv2 IDr, normally `ims`), so the same IMS pool as on LTE (TS 23.402 7.2).",
    docUrl: DOC + "ipops.html#ipops.f.is_in_subnet",
  },
];
