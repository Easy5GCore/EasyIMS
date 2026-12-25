// Named things of the S-CSCF and I-CSCF scripts (kamailio_scscf.cfg, pstn.cfg, kamailio_icscf.cfg): flags, variables, AVPs, dialog profiles, the usrloc domain, regexes and the PSTN values written in from the site settings.
import type { NameDoc } from "./types.ts";

const NUMBERING = "PSTN Breakout → Numbers → Numbering plan";
const EMERG = "PSTN Breakout → Emergency → Emergency numbers and response";
const S_COUNTRY = `${NUMBERING} → Country code (site \`pstn.numbering.country_code\`, default 1)`;
const S_INTL = `${NUMBERING} → International prefix (site \`pstn.numbering.intl_prefix\`, default 011)`;
const S_NATLEN = `${NUMBERING} → National number length (site \`pstn.numbering.national_length\`, default 10)`;
const S_TRUNK = `${NUMBERING} → Trunk prefix and National number length (site \`pstn.numbering.trunk_prefix\`, default 1, and \`pstn.numbering.national_length\`)`;
const S_NUMBERS = `${EMERG} → Emergency numbers (site \`pstn.emergency.numbers\`, default 911 and 933)`;
const S_CODE = `${EMERG} → SIP response (site \`pstn.emergency.response_code\`, default 380)`;
const S_REASON = `${EMERG} → Reason phrase (site \`pstn.emergency.response_reason\`, default "Emergency calls are not supported")`;

export const scscfIcscfNames: NameDoc[] = [
  /* ---------------------------------------------------------------- */
  /* Flags                                                             */
  /* ---------------------------------------------------------------- */
  {
    type: "flag",
    name: "FLT_CAPTURE",
    component: ["scscf", "icscf"],
    summary: "Message flag 1, siptrace's `trace_flag`: marks the transaction for mirroring to the EasyIMS SIP-trace collector (HEP).",
    phrase: ["the transaction is marked for SIP-trace capture", "the transaction is not marked for SIP-trace capture"],
    details:
      "Only set in REQINIT inside `#!ifdef CAPTURE_SCRIPT_MODE`, which EasyIMS never defines (with `sip_trace_mode(\"t\")`), so it stays unused. Tracing is done by siptrace `trace_mode` 1, which mirrors every message sent or received and is switched at run time with the `siptrace.status` RPC.",
  },
  {
    type: "flag",
    name: "FLT_DIALOG",
    component: "scscf",
    summary:
      "Message flag 2, ims_dialog's `dlg_flag`: on an INVITE it makes ims_dialog create a dialog when the transaction is created. The `orig`/`term` dialog profiles and `$dlg_var(pstn_target)` need that dialog.",
    phrase: ["ims_dialog tracks this request's dialog", "ims_dialog does not track a dialog for this request"],
    details:
      "Set in the main route for every request except REGISTER and SUBSCRIBE (CANCEL and ACK have already been relayed by then). ims_dialog creates dialogs only for INVITE, so on other methods the flag has no effect.",
  },
  {
    type: "flag",
    name: "FLT_ACCT",
    component: "scscf",
    summary:
      "Message flag 3, acc's `db_flag` and `db_missed_flag`: a flagged transaction gets a call detail record in the S-CSCF database. That is an `acc` row when it ends with a 2xx, and a `missed_calls` row when an INVITE ends with a final reply of 300 or higher.",
    phrase: ["the transaction is accounted (acc writes a CDR row)", "the transaction is not accounted"],
    details:
      "Set together with `$avp(s:cdr_dst_user)` in the main route for every request except REGISTER and SUBSCRIBE, under `WITH_CDR` (always defined). acc's `db_extra` adds the columns `src_user` = `$fU` and `dst_user` = `$avp(s:cdr_dst_user)`.",
  },

  /* ---------------------------------------------------------------- */
  /* Dialog profiles and the usrloc domain                             */
  /* ---------------------------------------------------------------- */
  {
    type: "profile",
    name: "orig",
    component: "scscf",
    summary:
      "ims_dialog profile (a profile without values, `profiles_no_value`) for dialogs this S-CSCF serves on the caller's side. `route[orig]` puts the dialog in it.",
    details:
      "The main route reads it: `(is_in_profile(\"orig\") || has_totag())` together with a Route user `mo` sends an in-dialog request to `route[orig_subsequent]`.",
  },
  {
    type: "profile",
    name: "term",
    component: "scscf",
    summary:
      "ims_dialog profile (a profile without values, `profiles_no_value`) for dialogs this S-CSCF serves on the callee's side. `route[term]` puts the dialog in it.",
    details:
      "The main route reads it: `(is_in_profile(\"term\") || has_totag())` together with a Route user `mt` sends an in-dialog request to `route[term_subsequent]`.",
  },
  {
    type: "usrloc",
    name: "location",
    component: "scscf",
    summary:
      "The S-CSCF's registrar table (ims_usrloc_scscf). It has one record per public identity (IMPU), holding its contacts, Path, registration state and the service profile with the iFCs that the HSS sent in the SAA.",
    details:
      "Written by `save()` (REGISTER) and `assign_server_unreg()` (an unregistered identity this S-CSCF was assigned for a terminating request). Read by `impu_registered`, `term_impu_registered`, `lookup`, `isc_match_filter`, `can_subscribe_to_reg`/`subscribe_to_reg` and `can_publish_reg`/`publish_reg`. With `db_mode` 1 (write-through), every change is also written to the `scscf` database (`impu`, `impu_contact`, `contact`), so registrations survive a restart. One contact per identity (`maxcontact` 1; a new one overwrites the old).",
  },

  /* ---------------------------------------------------------------- */
  /* S-CSCF: $var                                                      */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "retry_after",
    component: ["icscf", "pcscf"],
    summary:
      "Seconds for the Retry-After of the 503 the CSCF answers a REGISTER with when the next hop refused it for now (failure_route register_failure on the I-CSCF, REGISTER_failure on the P-CSCF): the refusing hop's own Retry-After (its leading number, `{s.int}`), or 5 when it gave none.",
    phrase: "the Retry-After seconds",
    details:
      "The S-CSCF refuses new requests with 503 and Retry-After 5 while it shuts down for the restart of a default iFC change (scscf-profile-reset). Relayed, the 503 became a 500 (RFC 3261 16.7) without Retry-After and the UE waited its own back-off; answered with 503 and Retry-After it registers again as soon as the new process is up.",
    ref: "TS 24.229 5.1.1.2.1, RFC 3261 20.33",
  },
  {
    type: "var",
    name: "used",
    component: ["scscf", "icscf"],
    summary:
      "REQINIT's memory check: meant to be the percentage of shared memory in use, `1 - free_size / total_size`. Above 95, new requests get 503 \"Server overloaded\".",
    phrase: "the shared-memory use",
    details:
      "Kamailio script arithmetic is integer: `free_size / total_size` is 0 whenever any memory is in use. The value is therefore 1 (logged as \"1% used\"), and the `> 95` test never fires. Per message.",
  },
  {
    type: "var",
    name: "ret",
    component: "scscf",
    summary:
      "The result of `publish_reg(\"location\")` (route PUBLISH) or `subscribe_to_reg(\"location\")` (routes SUBSCRIBE and SUBSCRIBE_UNREG_SAR_REPLY), checked by the `switch` after it.",
    phrase: "the result of the reg-event PUBLISH/SUBSCRIBE handling",
    values: {
      "1": "success: the module has already sent 200 OK (for a SUBSCRIBE it also queues the reg-event NOTIFY)",
      "-1": "failure: the script sends 500",
      "-2": "subscribe_to_reg sent 200 OK but could not queue the NOTIFY; only logged",
    },
    details:
      "Copied from `$rc` right after the call, so it is the function's own return code. Used as a value (`$var(ret) = subscribe_to_reg(...)`) the call would give only 1 or 0 under Kamailio's default `return_mode`, and the `-1`/`-2` cases could never match: a failure then got no reply at all. Per message.",
  },
  {
    type: "var",
    name: "cc_ret",
    component: "scscf",
    summary:
      "What `Ro_CCR()` returned when no CCR went out (routes RO_ORIG and RO_TERM, WITH_RO): copied from `$rc` right after the call.",
    phrase: "the result of sending the Ro CCR",
    details:
      "When the CCR goes out, `Ro_CCR()` returns 0, which ends the script at the call; the call resumes in route RO_ORIG_REPLY or RO_TERM_REPLY with the answer. So this line is reached only without a CCR on its way: a negative value (no charging peer connected, no dialog) is counted in `charging_unreachable` and goes to the failure policy (route RO_FAILED); 1 (the dialog already has an Ro session) lets the call go on. Copied from `$rc` because a call assigned straight to a variable gives only 1 or 0 under Kamailio's default `return_mode`, so `< 0` would never match.",
  },
  {
    type: "var",
    name: "old_ruri",
    component: "scscf",
    summary: "The R-URI before `;phone-context=` was removed from it (main route, originating requests). It is kept only for the log line that follows.",
  },
  {
    type: "var",
    name: "sub_rr",
    component: "scscf",
    summary:
      "The header line `Record-Route: <sip:scscf.<IMS domain>:<port>;lr>` (with CRLF) that route SUBSCRIBE adds to the 200 OK of an initial reg-event SUBSCRIBE that arrived with no Record-Route.",
    details:
      "With it, the subscriber's in-dialog SUBSCRIBEs (refresh, un-SUBSCRIBE) come back to this S-CSCF instead of going to the home domain, the I-CSCF. Used with `append_to_reply()`; the 200 OK itself is sent by `subscribe_to_reg()`. Per message.",
  },
  {
    type: "var",
    name: "has_trf",
    component: "scscf",
    summary: "In route PSTN: whether the call was handed to a Transit and Roaming Function named in `Feature-Caps` (`+g.3gpp.trf`) instead of the PSTN gateway.",
    phrase: "whether a transit function took the call",
    values: {
      "0": "no transit function took the call: it goes to dispatcher set 1, the PSTN gateway",
      "1": "the call was relayed to the transit function from `Feature-Caps`",
    },
    details: "The TRF branch is dormant in EasyIMS (no P-CSCF adds `+g.3gpp.trf`), so in practice it stays 0. Per message.",
  },

  /* pstn.cfg (route EMERGENCY, route NORMALISE_RURI) */
  {
    type: "var",
    name: "eu",
    component: "scscf",
    summary: "In route EMERGENCY: the R-URI user with `-`, `.`, `(`, `)` and spaces removed. It is compared with the emergency numbers.",
    phrase: "the dialled number without separators",
  },
  {
    type: "var",
    name: "gwu",
    component: "scscf",
    summary: "In route GW_CONTACT: the URI given to the phone in place of the PSTN gateway's loopback Contact, `sip:gw@<S-CSCF address:port>`.",
    phrase: "the stand-in Contact URI for the gateway",
  },
  {
    type: "var",
    name: "gwc",
    component: "scscf",
    summary: "In route GW_CONTACT: the whole `Contact:` header line (the stand-in URI in angle brackets) appended after the gateway's own Contact is removed.",
    phrase: "the stand-in Contact header line",
  },
  {
    type: "var",
    name: "u",
    component: "scscf",
    summary: "In route NORMALISE_RURI: the R-URI user with `-`, `.`, `(`, `)` and spaces removed, the number that the numbering-plan tests look at.",
    phrase: "the dialled number without separators",
  },
  {
    type: "var",
    name: "n",
    component: "scscf",
    summary:
      "In route NORMALISE_RURI: the dialled number in international digits without `+`. It stays empty when the plan can't place the number (short codes, names).",
    phrase: "the normalised number",
    details:
      "When it isn't empty and differs from the R-URI user, or the URI is still `tel:`, the R-URI becomes `sip:<n>@<IMS domain>;user=phone`.",
  },
  {
    type: "var",
    name: "old",
    component: "scscf",
    summary: "In route NORMALISE_RURI: the R-URI before it was rewritten, kept only for the \"Dialled …: normalised to …\" log line.",
  },

  /* ---------------------------------------------------------------- */
  /* S-CSCF: $avp, $dlg_var                                            */
  /* ---------------------------------------------------------------- */
  {
    type: "avp",
    name: "RR_CUSTOM_USER_AVP",
    component: "scscf",
    summary:
      "The AVP named in rr's `custom_user_avp` (`$avp(i:2)`). `record_route()` uses its value as the user part of the Record-Route it inserts. Route orig sets `mo` and route term sets `mt`, for INVITE, SUBSCRIBE and REFER.",
    values: {
      mo: "the caller's side: the Record-Route is `sip:mo@…`, so in-dialog requests of that leg come back with Route user `mo` and go to `route[orig_subsequent]`",
      mt: "the callee's side: the Record-Route is `sip:mt@…`, so in-dialog requests come back with Route user `mt` and go to `route[term_subsequent]`",
    },
    details:
      "When a phone sends an in-dialog request whose R-URI is that `mo`/`mt` entry, the main route's self-relay recovery sends it to `$dlg_var(pstn_target)` instead. Per transaction.",
  },
  {
    type: "avp",
    name: "i:20",
    component: "scscf",
    summary:
      "A numeric AVP that route term sets to `mt` next to RR_CUSTOM_USER_AVP. Nothing in the S-CSCF script or its module parameters reads it. It comes from the upstream Kamailio IMS example configuration and has no effect.",
  },
  {
    type: "avp",
    name: "alg",
    component: "scscf",
    summary:
      "The authentication algorithm the S-CSCF challenges with. Route REGISTER sets it to `AKAv1-MD5` for every REGISTER and passes it to `ims_www_challenge()` (again from REG_RESYNC_REPLY). So the MAR asks the HSS for IMS-AKA vectors and the 401 offers AKAv1-MD5.",
    details:
      "EasyIMS allows IMS-AKA only. A REGISTER naming another algorithm gets 403 first. One naming none is challenged with AKAv1-MD5, not the module's `registration_default_algorithm`. Per transaction, so it is still set when the resync continuation runs.",
  },
  {
    type: "avp",
    name: "saa_return_code",
    component: "scscf",
    summary:
      "The result of the Server-Assignment-Request to the HSS (Cx SAR/SAA). ims_registrar_scscf sets it before the script resumes in the route named in `save()` or `assign_server_unreg()`.",
    phrase: "the result of the SAR",
    values: {
      "1": "success: the HSS assigned this S-CSCF and the user profile is stored in `location` (for a REGISTER the module has already sent 200 OK)",
      "-1": "the HSS answered success but sent no user data where it was required",
      "-2": "error: Diameter error, timeout, no answer or an SAA the module couldn't use",
    },
    details:
      "Set to -2 before the SAR goes out and overwritten when the SAA arrives. For a REGISTER (`save()`), the module has already sent the SIP reply (200 OK or an error) when the route runs. For `assign_server_unreg()` it sends none: UNREG_SAR_REPLY then only logs on -1/-2, and SUBSCRIBE_UNREG_SAR_REPLY answers 403.",
    ref: "TS 29.228 6.1.2",
  },
  {
    type: "avp",
    name: "maa_return_code",
    component: "scscf",
    summary:
      "The result of the Multimedia-Auth-Request to the HSS (Cx MAR/MAA) that `ims_www_challenge()` sends. It is read when the script resumes in route REG_MAR_REPLY.",
    phrase: "the result of the MAR",
    values: {
      "1": "success: the HSS sent authentication vectors and the module has sent the 401 challenge",
      "-1": "the HSS refused or sent nothing usable (user unknown, identities don't match, no auth data…): the module has already replied, mostly 403 (480 or 500 in a few cases)",
      "-2": "error: no MAA (timeout or the request could not be sent); nothing has been replied, so the script sends 500 \"MAR failed\"",
    },
    ref: "TS 29.228 6.3",
  },
  {
    type: "avp",
    name: "cca_return_code",
    component: "scscf",
    summary:
      "Set by ims_charging when the call resumes after its CCR-Initial: how the credit request went. Route RO_ANSWER reads it as `$var(ro_ret)` (WITH_RO).",
    phrase: "the result of the Ro credit request",
    values: {
      "1": "credit granted (Result-Code 2001 with time): the call goes on charged",
      "-1": "an answer that refuses: a Result-Code other than 2001, or a 2001 that grants no time; `$avp(cca_result_code)` says which",
      "-2": "no usable answer: no answer within Tx, or one that couldn't be read; the failure policy decides",
    },
    details: "ims_charging stores it as text (\"1\", \"-1\", \"-2\"); the script reads it with `{s.int}`.",
  },
  {
    type: "avp",
    name: "cca_result_code",
    component: "scscf",
    summary:
      "The Diameter Result-Code of the charging system's answer to the CCR-Initial (0 when there was no answer). Route RO_ANSWER reads it as `$var(ro_rc)`: 3xxx is the failure policy, 4011 lets the call go on uncharged, other refusals go to route RO_REFUSED (WITH_RO).",
    phrase: "the charging system's Result-Code",
    ref: "RFC 4006 9.1; RFC 6733 7.1",
  },
  {
    type: "avp",
    name: "cdr_start",
    component: "scscf",
    summary:
      "The time (Unix seconds) the request reached the S-CSCF, saved in the main route. acc writes it to the `start_ts` column, from which the call record's start time comes.",
    details: "Only under `WITH_CDR` (always defined). Per transaction, so it is still there when acc writes the row. Part of the call records (ADR-0036).",
  },
  {
    type: "avp",
    name: "cdr_pani_a",
    component: "scscf",
    summary:
      "The caller's `P-Access-Network-Info` on an INVITE (first 200 characters), saved in the main route; acc writes it to `pani_a`. The call record's caller access (VoLTE, VoNR, VoWiFi) comes from it.",
    details: "Only under `WITH_CDR` (always defined). Per transaction, so it is still there when acc writes the row. Part of the call records (ADR-0036).",
  },
  {
    type: "avp",
    name: "cdr_pani_b",
    component: "scscf",
    summary:
      "The answering side's `P-Access-Network-Info` on the 2xx to an INVITE, saved in the INVITE reply routes; acc writes it to `pani_b`. The call record's callee access comes from it.",
    details: "Only under `WITH_CDR` (always defined). Per transaction, so it is still there when acc writes the row. Part of the call records (ADR-0036).",
  },
  {
    type: "avp",
    name: "cdr_hist",
    component: "scscf",
    summary:
      "The `History-Info` of an INVITE (first 500 characters), saved in the main route; acc writes it to `hist`. A diversion (call forwarding, voicemail) shows as a later entry; the call record's forwarded-to number comes from it.",
    details: "Only under `WITH_CDR` (always defined). Per transaction, so it is still there when acc writes the row. Part of the call records (ADR-0036).",
  },
  {
    type: "avp",
    name: "cdr_video_o",
    component: "scscf",
    summary:
      "Set to 1 in the main route when the INVITE's SDP offers video (an `m=video` line with a non-zero port); acc writes it to `video_o`.",
    details: "Only under `WITH_CDR` (always defined). Per transaction, so it is still there when acc writes the row. Part of the call records (ADR-0036).",
  },
  {
    type: "avp",
    name: "cdr_video_a",
    component: "scscf",
    summary:
      "Set to 1 in the INVITE reply routes when the 2xx's SDP accepts video; acc writes it to `video_a`. A call record has video when the offer and the answer both had it.",
    details: "Only under `WITH_CDR` (always defined). Per transaction, so it is still there when acc writes the row. Part of the call records (ADR-0036).",
  },
  {
    type: "avp",
    name: "cdr_dir",
    component: "scscf",
    summary:
      "Which way a call went through the PSTN gateway: `gw_out` (route PSTN sent it to the gateway) or `gw_in` (an INVITE that came from the gateway); acc writes it to `dir`. Empty for calls between subscribers.",
    details: "Only under `WITH_CDR` (always defined). Per transaction, so it is still there when acc writes the row. Part of the call records (ADR-0036).",
  },
  {
    type: "avp",
    name: "cdr_dst_user",
    component: "scscf",
    summary:
      "The R-URI user as the request arrived, saved in the main route (with FLT_ACCT) before any PSTN rewriting. acc writes it to the `dst_user` column of the CDR row (`db_extra`).",
    details: "Only under `WITH_CDR` (always defined). Per transaction, so it is still there when acc writes the row at the end of the transaction.",
  },
  {
    type: "avp",
    name: "eims_onnet",
    component: "scscf",
    summary:
      "Set to 1 in route PSTN_handling when the callee of an INVITE has no record on this S-CSCF. Route FINAL_ORIG then arms `failure_route[ONNET_failure]`.",
    phrase: "the callee is not registered on this S-CSCF",
    values: {
      "1": "the call goes to the I-CSCF for an HSS lookup; a 604 \"HSS User Unknown\" back from it breaks out to the PSTN gateway",
    },
    details: "Per transaction.",
  },
  {
    type: "avp",
    name: "eims_ruri",
    component: "scscf",
    summary:
      "The normalised R-URI of an INVITE whose callee has no record on this S-CSCF, saved in route PSTN_handling. `failure_route[ONNET_failure]` puts it back into the R-URI before route PSTN, so the gateway gets the normalised number.",
    details: "Per transaction.",
  },
  {
    type: "dlgvar",
    name: "gw_contact",
    component: "scscf",
    summary:
      "The PSTN gateway's real Contact URI (loopback, e.g. `sip:127.0.1.4:5060`), saved on the dialog by route[GW_CONTACT] when it replaced the Contact sent to the phone by `sip:gw@<S-CSCF>`.",
    phrase: "the gateway's real Contact of this dialog",
    details:
      "Read by the main route: a phone's in-dialog request whose R-URI user is `gw` (and host is this S-CSCF) gets this as R-URI and is relayed to the gateway. Without a dialog the Contact is not replaced.",
  },
  {
    type: "dlgvar",
    name: "pstn_target",
    component: "scscf",
    summary:
      "The R-URI the call was sent to on PSTN breakout (the number at the gateway, or the TRF target), saved on the dialog in route PSTN just before the relay.",
    phrase: "the saved PSTN target of this dialog",
    details:
      "Read by the main route's self-relay recovery. An in-dialog request (ACK, BYE…) whose R-URI user is `mo` or `mt` (this S-CSCF's own Record-Route entry left in the R-URI), in a dialog that has this variable, gets it back as the R-URI and is relayed, instead of being relayed to the S-CSCF itself. Lives as long as the ims_dialog dialog.",
  },

  /* ---------------------------------------------------------------- */
  /* I-CSCF: $avp                                                      */
  /* ---------------------------------------------------------------- */
  {
    type: "avp",
    name: "uaa_return_code",
    component: "icscf",
    summary:
      "The result of the User-Authorization-Request to the HSS (Cx UAR/UAA). The I-CSCF sends it for a REGISTER when no S-CSCF list is stored, and reads it in route REG_UAR_REPLY.",
    phrase: "the result of the UAR",
    values: {
      "1": "success: the HSS named the S-CSCF (or the capabilities to choose one) and ims_icscf stored the S-CSCF list for this Call-ID; `I_scscf_select(\"0\")` picks one",
      "-1": "the HSS refused (user unknown, identities don't match, roaming not allowed…) or the answer was unusable: the module has already replied (403, 480, 500 or 600)",
      "-2": "error: no UAA (timeout or the request could not be sent); nothing has been replied, so the script sends 500 \"UAR failed\"",
    },
    ref: "TS 29.228 6.1.1",
  },
  {
    type: "avp",
    name: "lia_return_code",
    component: "icscf",
    summary:
      "The result of the Location-Info-Request to the HSS (Cx LIR/LIA) for an initial request, read in route LIR_REPLY. It tells whether the HSS named the S-CSCF serving the callee.",
    phrase: "the result of the LIR",
    values: {
      "1": "success: the HSS named the serving S-CSCF (or the capabilities to choose one) and the list is stored for this Call-ID; the script relays with `I_scscf_select(\"0\")`",
      "0": "the module has already answered: 604 \"Does not exist anywhere - HSS User Unknown\" (the HSS doesn't know the identity), 480 (not registered), 600 (no S-CSCF), or 500/403 (other Diameter errors)",
      "-1": "the LIA had no result code: the module has already answered 480",
      "-2": "error: no LIA (timeout or the request could not be sent); nothing has been replied, so the script sends 500 \"Server error on LIR\"",
    },
    details:
      "The 604 goes back to the originating S-CSCF, whose `failure_route[ONNET_failure]` breaks the call out to the PSTN. With PEERING (never defined), the HSS's user-unknown would run `route[lir_term_user_unknown]` instead of this route.",
    ref: "TS 29.228 6.1.4",
  },

  /* ---------------------------------------------------------------- */
  /* Regular expressions (S-CSCF)                                      */
  /* ---------------------------------------------------------------- */
  {
    type: "regex",
    name: "m=video [1-9]",
    component: "scscf",
    summary:
      "Matches an SDP `m=video` line with a port other than 0: the body offers (or accepts) a video stream, so the call record marks the call as video. A port of 0 would mean the stream was declined.",
  },
  {
    type: "regex",
    name: "sip:orig@.*",
    component: "scscf",
    summary:
      "Matches when the first Route URI contains `sip:orig@`: the S-CSCF's own Service-Route (`sip:orig@scscf.<IMS domain>…`), which the P-CSCF puts on requests from a registered phone. The request is originating and goes to `route[orig]`.",
    details: "Unanchored and case-insensitive (`=~`); the trailing `.*` adds nothing.",
  },
  {
    type: "regex",
    name: "sip:orig@",
    component: "scscf",
    summary:
      "The first piece of the pattern `\"sip:orig@\" + HOSTNAME_ESC + \".*\"`. The strings are joined before matching, giving `sip:orig@scscf\\.<IMS domain>` followed by anything: this S-CSCF's own Service-Route.",
    details: "Anything it matches is already matched by the `sip:orig@.*` test before it in the same condition.",
  },
  {
    type: "regex",
    name: "sip:mo@",
    component: "scscf",
    summary:
      "The first piece of `\"sip:mo@\" + \".*\"` (joined: `sip:mo@.*`). It matches when the first Route URI contains `sip:mo@`, the Record-Route this S-CSCF inserted on the caller's side (`$avp(RR_CUSTOM_USER_AVP)` = `mo`). Such an in-dialog request goes to `route[orig_subsequent]`.",
  },
  {
    type: "regex",
    name: "sip:mt@",
    component: "scscf",
    summary:
      "The first piece of `\"sip:mt@\" + \".*\"` (joined: `sip:mt@.*`). It matches when the first Route URI contains `sip:mt@`, the Record-Route this S-CSCF inserted on the callee's side (`$avp(RR_CUSTOM_USER_AVP)` = `mt`). Such an in-dialog request goes to `route[term_subsequent]`.",
  },
  {
    type: "regex",
    name: "^application/vnd.3gpp.sms",
    component: "scscf",
    summary:
      "Matches a Content-Type that starts with `application/vnd.3gpp.sms`: a MESSAGE carrying SMS over IP (RP and TP layers, TS 24.341), whether a phone's submitted message or its RP-ACK/RP-ERROR for a delivered one. Such a MESSAGE from anywhere but the SMSC is relayed to the SMSC (ROUTE_SMS_TO_VECTORCORE).",
    details: "Anchored at the start, case-insensitive (`=~`); the dots match any character, which only widens the match to look-alike types no phone sends.",
    ref: "TS 24.341 5.3.1.2",
  },
  {
    type: "regex",
    name: "tel:.*",
    component: "scscf",
    summary:
      "Matches an R-URI that contains `tel:` (unanchored, case-insensitive), in practice a `tel:` URI. In the main route, a tel: R-URI counts as served by this S-CSCF, like `uri == myself` or the IMS domain, for the terminating checks.",
  },
  {
    type: "regex",
    name: "tel:.*",
    component: "icscf",
    summary:
      "Matches an R-URI that contains `tel:` (unanchored, case-insensitive), in practice a `tel:` URI. In route lir_term_user_unknown, a tel: number the HSS doesn't know is looked up in ENUM. Only with PEERING, never defined: inactive.",
  },
  {
    type: "regex",
    name: String.raw`^sips?:[^@]*;phone-context=`,
    component: "scscf",
    summary:
      "Matches a `sip:` or `sips:` URI with `;phone-context=` in its user part (before any `@`), such as `sip:5550100;phone-context=…@ims…;user=phone`: a number the phone sent in local form.",
  },
  {
    type: "regex",
    name: "/;phone-context=[^;@]*//g",
    component: "scscf",
    summary:
      "Removes every `;phone-context=<value>` from the R-URI (the value runs up to the next `;` or `@`; `g`: all of them). For example, `sip:5550100;phone-context=ims…@ims…;user=phone` becomes `sip:5550100@ims…;user=phone`. Route NORMALISE_RURI then puts the number in international form.",
  },
  {
    type: "regex",
    name: "(^|[;, ])id([;, ]|$)",
    component: "scscf",
    summary:
      "Matches the priv-value `id` as a whole word in the Privacy header: at the start or after `;`, `,` or a space, and followed by `;`, `,`, a space or the end. `id`, `id;critical` and `header; id` match; `identity` does not. Case-insensitive.",
    ref: "RFC 3325 9.3",
  },
  {
    type: "regex",
    name: "HSS User Unknown",
    component: "scscf",
    summary:
      "Matches a reply reason that contains `HSS User Unknown` (case-insensitive). That is the I-CSCF's 604 \"Does not exist anywhere - HSS User Unknown\", sent when the HSS answers the LIR with user unknown: the number is not an IMS subscriber.",
  },
  {
    type: "regex",
    name: String.raw`^(Event|o)([ \t]*):([ \t]*)reg`,
    component: "scscf",
    summary:
      "Matches a header line `Event: reg` (or the compact form `o: reg`), with optional spaces or tabs around the colon: a SUBSCRIBE or PUBLISH for the reg event package. `search()` tries it on every line of the message, case-insensitively.",
    details: "Only the start of the value is checked (`reg` followed by anything).",
    ref: "RFC 3680",
  },
  {
    type: "regex",
    name: String.raw`^(Event|o)([ \t]*):([ \t]*)presence([ \t;]|$)`,
    component: "scscf",
    summary:
      "Matches a header line `Event: presence` (or the compact form `o: presence`), with optional spaces or tabs around the colon: a SUBSCRIBE for the presence event package. `search()` tries it on every line of the message, case-insensitively.",
    details:
      "`presence` must end the event name: the last group accepts a space, a tab, a `;` (event parameters follow) or the end of the line (`$`), so `presence.winfo` does not match. EasyIMS has no presence server, so the S-CSCF answers these with 489 Bad Event instead of routing them to the phone.",
    ref: "RFC 3856, RFC 6665",
  },
  {
    type: "regex",
    name: String.raw`^(Event|o)([ \t]*):([ \t]*)reg`,
    component: "icscf",
    summary:
      "Matches a header line `Event: reg` (or the compact form `o: reg`), with optional spaces or tabs around the colon: a NOTIFY for the reg event package, which the main route relays as is. `search()` tries it on every line of the message, case-insensitively.",
    details: "Only the start of the value is checked (`reg` followed by anything).",
    ref: "RFC 3680",
  },
  {
    type: "regex",
    name: "xmlrpclib",
    component: ["scscf", "icscf"],
    summary:
      "Matches a User-Agent that contains `xmlrpclib` (Python's XML-RPC client, which waits for the connection to close before it reads the reply): the connection is closed after the reply. Route XMLRPC exists only with WITH_XMLRPC, which is never defined: inactive.",
  },
  {
    type: "regex",
    name: String.raw`^(\*|#|%23)`,
    component: "scscf",
    summary:
      "Matches an R-URI user that starts with `*`, `#` or `%23` (a `#` escaped in the URI): a short code such as `*999`. These go to the PSTN gateway's test services (route PSTN).",
  },
  {
    type: "regex",
    name: "^tel:",
    component: "scscf",
    summary:
      "Matches a URI that starts with `tel:`. In route PSTN_handling it makes `tel2sip2()` turn the R-URI into a `sip:` URI. In route NORMALISE_RURI it forces the rewrite to `sip:` even when the number itself didn't change.",
  },
  {
    type: "regex",
    name: "/[-.() ]//g",
    component: "scscf",
    summary:
      "Removes every `-`, `.`, `(`, `)` and space from the R-URI user (`g`: all of them), so `+1 (512) 555-0100` becomes `+15125550100`. The R-URI itself is not changed; only the copy in the variable is.",
  },
  {
    type: "regex",
    name: "^urn:service:sos",
    component: "scscf",
    summary:
      "Matches an R-URI that starts with `urn:service:sos`: the emergency service URN, including sub-services such as `urn:service:sos.police`. These calls are refused.",
    ref: "RFC 5031",
  },
  {
    type: "regex",
    name: String.raw`^\+[0-9]+$`,
    component: "scscf",
    summary: "Matches `+` followed by digits only: a number already in international (E.164) form. The `+` is dropped.",
  },
  {
    type: "regex",
    name: "^[0-9]+$",
    component: "scscf",
    summary:
      "Matches digits only, of any length. As the last numbering-plan test, it takes any other all-digit number as already international and keeps it as it is.",
  },

  /* ---------------------------------------------------------------- */
  /* pstn.cfg values written in from the PSTN settings                 */
  /* ---------------------------------------------------------------- */
  {
    type: "regex",
    name: String.raw`\^\\\+\?\([0-9]+(?:\|[0-9]+)*\)\$`,
    pattern: true,
    route: "EMERGENCY",
    component: "scscf",
    summary:
      "Matches a number that is exactly one of the emergency numbers, with or without a leading `+`; it is tested on `$var(eu)`, the dialled number without separators. The numbers in the parentheses come from the Emergency numbers setting, joined with `|`.",
    setting: S_NUMBERS,
    details:
      "Anchored at both ends, so `9110` or `1911` don't match. With no emergency numbers set, this test is left out and only `urn:service:sos` is refused.",
  },
  {
    type: "literal",
    name: "[0-9]{3}",
    pattern: true,
    route: "EMERGENCY",
    component: "scscf",
    summary:
      "The SIP status code sent back for emergency calls, from the SIP response setting: 380 Alternative Service by default, or 403, 404, 488, 500 or 503. `send_reply` answers the emergency request with it, and the call goes nowhere else.",
    setting: S_CODE,
  },
  {
    type: "literal",
    name: String.raw`(?![0-9]+$|\^|L_[A-Z]+$|application/)[^\r\n;\[\]"\\<>&$]{1,64}`,
    pattern: true,
    route: "EMERGENCY",
    component: "scscf",
    summary:
      "The reason phrase sent with the emergency refusal, from the Reason phrase setting (default \"Emergency calls are not supported\"). With 380, the same text also goes in the `<reason>` of the alternative-service body.",
    setting: S_REASON,
  },
  {
    type: "literal",
    name: String.raw`Emergency call to \$ru from \$fu refused: emergency calls are not supported \([0-9]{3}\)(?:\\n|\n)`,
    pattern: true,
    route: "EMERGENCY",
    component: "scscf",
    summary:
      "The warning logged for every refused emergency call: the R-URI, the caller's From URI and, in brackets, the status code sent back. The code comes from the SIP response setting.",
    setting: S_CODE,
  },
  {
    type: "literal",
    name: String.raw`<\?xml version=\\?"1\.0\\?" encoding=\\?"UTF-8\\?"\?>(?:\\n|\n)<ims-3gpp version=\\?"1\\?"><alternative-service><type>emergency</type><reason>[^<]*</reason></alternative-service></ims-3gpp>(?:\\n|\n)`,
    pattern: true,
    route: "EMERGENCY",
    component: "scscf",
    summary:
      "The 3GPP IMS XML body sent with a 380 reply. `<alternative-service>` with `<type>emergency</type>` tells the phone this network won't take the emergency call, so it should try another domain (for example the circuit-switched network). `<reason>` carries the Reason phrase setting.",
    setting: S_REASON,
    details: "Only written into the script when the SIP response setting is 380.",
    ref: "TS 24.229 7.6",
  },
  {
    type: "regex",
    name: String.raw`\^[0-9]+\[0-9\]\{7,\}\$`,
    pattern: true,
    route: "NORMALISE_RURI",
    component: "scscf",
    summary:
      "Matches the international prefix followed by at least 7 more digits and nothing else: an international number dialled with the prefix. The prefix comes from the International prefix setting (011 by default). It is then cut off, leaving country code + number.",
    setting: S_INTL,
  },
  {
    type: "regex",
    name: String.raw`\^\[0-9\]\{[0-9]+\}\$`,
    pattern: true,
    route: "NORMALISE_RURI",
    component: "scscf",
    summary:
      "Matches exactly N digits, where N is the National number length setting (10 by default): a national number dialled without the trunk prefix. The country code is put in front of it.",
    setting: S_NATLEN,
  },
  {
    type: "regex",
    name: String.raw`\^[0-9]+\[0-9\]\{[0-9]+\}\$`,
    pattern: true,
    route: "NORMALISE_RURI",
    component: "scscf",
    summary:
      "Matches the trunk prefix followed by exactly N digits, where N is the National number length: a national number dialled with its trunk prefix (such as 0 + 10 digits). The prefix is cut off and the country code put in front.",
    setting: S_TRUNK,
    details:
      "Only written into the script when a trunk prefix is set and it differs from the country code. In the USA both are 1, so `1` + 10 digits is already international form and this test is left out.",
  },
  {
    type: "literal",
    name: "[0-9]{1,3}",
    pattern: true,
    route: "NORMALISE_RURI",
    component: "scscf",
    summary:
      "The country code, from the Country code setting (1 by default). It is put in front of a national number so the number becomes international digits without `+`.",
    setting: S_COUNTRY,
  },
  {
    type: "literal",
    name: String.raw`\{s\.substr,[0-9]+,0\}`,
    pattern: true,
    route: "NORMALISE_RURI",
    component: "scscf",
    summary:
      "Drops the first N characters of the number and keeps the rest. After a leading `+`, N is 1. After the international prefix, N is that prefix's length; after the trunk prefix, N is the trunk prefix's length. Those two lengths come from the numbering plan.",
    setting: `${NUMBERING} → International prefix and Trunk prefix (their lengths; site \`pstn.numbering.intl_prefix\`, \`pstn.numbering.trunk_prefix\`)`,
  },
  /* ---------------------------------------------------------------- */
  /* Online charging (ADR-0031, WITH_RO): AVPs, variables, statistics  */
  /* ---------------------------------------------------------------- */
  {
    type: "avp",
    name: "ro_dialled",
    component: "scscf",
    summary:
      "The number as the caller dialled it, unescaped and without the separators `-`, `.`, `(`, `)` and spaces, kept in route PSTN_handling before number normalisation. Route RO_ORIG matches it against the exempt numbers (RO_EXEMPT), so `*99#` or `999` is exempt however it was written.",
  },
  {
    type: "avp",
    name: "ro_done",
    component: "scscf",
    summary:
      "`1` once this INVITE has been through charging. The call comes back through route PSTN_handling (or route term) after the charging system's answer; this mark makes the second pass skip charging.",
    values: { "1": "charging is done for this INVITE" },
  },
  {
    type: "avp",
    name: "ro_retarget",
    component: "scscf",
    summary:
      "`1` when a terminating application server retargeted the request (`isc_from_as(\"term\")` returned -2: call forwarding) and the S-CSCF sends it on as originating. Route RO_ORIG then treats the call as a forwarded leg, charged to the subscriber who forwarded it, not to the caller.",
    values: { "1": "a forwarded leg" },
  },
  {
    type: "avp",
    name: "ro_charge_to",
    component: "scscf",
    summary:
      "The subscriber who pays, from the X-EasyIMS-Charge-To header the TAS put on the request (its URI): the forwarding subscriber for a forwarded leg, the conference's creator for a conference dial-out. Taken only from the TAS's address (RO_TAS_IP); `$null` when there is none.",
  },
  {
    type: "avp",
    name: "ro_role",
    component: "scscf",
    summary:
      "Why the TAS named a payer: the `role` parameter of X-EasyIMS-Charge-To. Route RO_ORIG also sets `conf` itself for an INVITE that asserts a conference URI without a header.",
    values: {
      fwd: "a forwarded leg: the subscriber who forwarded the call pays (Role-Of-Node FORWARDING)",
      conf: "a conference dial-out: the conference's creator pays",
    },
  },
  {
    type: "avp",
    name: "ro_dir",
    component: "scscf",
    summary: "The direction of this call's CCR, passed to `Ro_CCR()` and shown in the charging log lines.",
    values: {
      orig: "originating: the caller pays (also a conference dial-out, charged to its creator)",
      fwd: "a forwarded leg, charged to the subscriber who forwarded it",
      term: "terminating: the called subscriber pays (WITH_RO_TERM)",
    },
  },
  {
    type: "avp",
    name: "ro_why",
    component: "scscf",
    summary:
      "Why a call couldn't be charged, in words, for the log line of route RO_FAILED: no charging peer connected, no answer, the Result-Code the charging system answered, no SDP offer, or nobody to charge a forwarded leg or a conference dial-out to.",
  },
  {
    type: "avp",
    name: "ro_charged",
    component: "scscf",
    summary:
      "The identity charged, built by route RO_IDENTITY: `tel:+<MSISDN>` (sent as END_USER_E164 digits, the `+` stripped), `imsi:<digits>` (END_USER_IMSI) or a SIP URI (END_USER_SIP_URI). ims_charging's `custom_user_avp`, used for every CCR of the call.",
  },
  {
    type: "avp",
    name: "ro_called",
    component: "scscf",
    summary:
      "The called party sent to the charging system: `tel:+<digits>` for a number (international after number normalisation), else the Request-URI. ims_charging's `app_provided_party_avp` (Application-Provided-Called-Party-Address); the charging system rates the call on it.",
  },
  {
    type: "avp",
    name: "ro_callid",
    component: "scscf",
    route: "charging:outofcredit",
    summary: "Set by ims_charging for event_route[charging:outofcredit]: the Call-ID of the call that is about to be ended for lack of credit.",
  },
  {
    type: "avp",
    name: "ro_from_tag",
    component: "scscf",
    route: "charging:outofcredit",
    summary: "Set by ims_charging for the out-of-credit warning: the dialog's From tag (the caller's side). The tone is played there when the caller pays.",
  },
  {
    type: "avp",
    name: "ro_to_tag",
    component: "scscf",
    route: "charging:outofcredit",
    summary: "Set by ims_charging for the out-of-credit warning: the dialog's To tag (the called subscriber's side). The tone is played there when the called subscriber pays.",
  },
  {
    type: "avp",
    name: "ro_remaining",
    component: "scscf",
    route: "charging:outofcredit",
    summary: "Set by ims_charging for the out-of-credit warning: the seconds left before the module ends the call.",
  },
  {
    type: "avp",
    name: "ro_direction",
    component: "scscf",
    route: "charging:outofcredit",
    summary: "Set by ims_charging for the out-of-credit warning: whose Ro session ran out.",
    values: {
      orig: "the caller's: the tone goes to the caller",
      fwd: "the forwarding subscriber's: the tone goes to the From side",
      term: "the called subscriber's: the tone goes to the To side",
    },
  },
  {
    type: "var",
    name: "ro_uri",
    component: "scscf",
    summary:
      "The URI of the subscriber who pays, before route RO_IDENTITY turns it into the identity charged: the caller (the asserted identity, else From), the forwarding subscriber, the conference's creator, or for terminating charging the Request-URI. `\"\"` while not chosen yet.",
  },
  {
    type: "var",
    name: "hd_rd",
    component: "scscf",
    route: "HOME_DOMAIN",
    summary:
      "The Request-URI's domain as the request named it, kept while route HOME_DOMAIN tries the other home domains; put back when the callee is registered in none of them.",
  },
  {
    type: "var",
    name: "ro_user",
    component: "scscf",
    route: "RO_IDENTITY",
    summary: "The payer's user part, unescaped, without separators and without a leading `+`: tested as an IMSI (RO_IMSI_RE) and as an MSISDN.",
  },
  {
    type: "var",
    name: "ro_ru",
    component: "scscf",
    route: "RO_ORIG",
    summary:
      "The Request-URI saved while it is set to the called party (`tel:+<digits>`) for ims_charging to read when it builds the CCR; put back right after `Ro_CCR()`.",
  },
  {
    type: "var",
    name: "ro_ok",
    component: "scscf",
    summary: "Set by route RO_ANSWER: whether the call may go on after the charging system's answer.",
    values: {
      "0": "no: a reply has gone out",
      "1": "yes: charged, not credit-controlled (4011), or let through by the failure policy",
    },
  },
  {
    type: "var",
    name: "ro_ret",
    component: "scscf",
    route: "RO_ANSWER",
    summary: "ims_charging's result of the CCR-Initial, `$avp(s:cca_return_code)` as a number.",
    values: {
      "1": "credit granted",
      "-1": "an answer that refuses (Result-Code not 2001, or no time granted); `$var(ro_rc)` says why",
    },
  },
  {
    type: "var",
    name: "ro_rc",
    component: "scscf",
    summary: "The Diameter Result-Code of the charging system's answer, `$avp(s:cca_result_code)` as a number (0 without an answer).",
    values: {
      "2001": "DIAMETER_SUCCESS, but the Multiple-Services-Credit-Control refused or granted no time: out of credit",
      "3000": "the lowest protocol error (3xxx, RFC 6733): the charging system can't be reached properly",
      "4000": "the first code past the protocol errors",
      "4010": "DIAMETER_END_USER_SERVICE_DENIED: the charging system refuses this subscriber the service",
      "4011": "DIAMETER_CREDIT_CONTROL_NOT_APPLICABLE: the call isn't credit-controlled; it goes on uncharged",
      "4012": "DIAMETER_CREDIT_LIMIT_REACHED: out of credit",
      "5030": "DIAMETER_USER_UNKNOWN: the charging system doesn't know the subscriber",
      "5031": "DIAMETER_RATING_FAILED: the charging system can't rate the call",
    },
    ref: "RFC 4006 9.1; RFC 6733 7.1",
  },
  {
    type: "var",
    name: "ro_cap",
    component: "scscf",
    route: "RO_FAILED",
    summary: "RO_CAP_SECS, the uncharged-call cap in seconds, for the warning log line (defines aren't replaced inside the log text).",
  },
  {
    type: "var",
    name: "code",
    component: "scscf",
    route: "RO_REFUSED",
    summary: "The SIP response to a refusal other than out of credit: always `403`.",
  },
  {
    type: "var",
    name: "reason",
    component: "scscf",
    route: "RO_REFUSED",
    summary: "The reason phrase sent with the 403: which refusal it was (service denied, unknown to the charging system, rating failed, or refused).",
  },
  {
    type: "var",
    name: "tag",
    component: "scscf",
    route: "charging:outofcredit",
    summary: "The tag of the side that hears the warning tone: the From tag, or the To tag when the called subscriber pays (`$avp(s:ro_direction)` `term`).",
  },
  {
    type: "avp",
    name: "eims_rb",
    component: "scscf",
    summary: "Set in route[FINAL_ORIG] for an INVITE that goes to a subscriber of ours (not to the PSTN gateway): the only calls the network's ringback may be played on (RINGBACK_NETWORK). Kept in the transaction, so the reply routes see it.",
  },
  {
    type: "avp",
    name: "eims_rb_early",
    component: "scscf",
    route: "RINGBACK_REPLY",
    summary: "Set to 1 when a reply with SDP has come (the called phone's 183): the early media session the ringback is sent into exists.",
  },
  {
    type: "avp",
    name: "eims_rb_on",
    component: "scscf",
    route: "RINGBACK_REPLY",
    summary: "1 while rtpengine plays the ringback to the caller; route[RINGBACK_STOP] runs once and sets it to 0.",
  },
  {
    type: "avp",
    name: "eims_rb_fail",
    component: "scscf",
    route: "RINGBACK_REPLY",
    summary: "Set to 1 when rtpengine refused the ringback (no such call, a codec it cannot encode): not tried again for this call, and the caller's phone keeps its own tone.",
  },
  {
    type: "var",
    name: "f",
    component: "scscf",
    route: "RINGBACK_REPLY",
    summary: "The flags for `play_media()`: `call-id=<Call-ID> from-tag=<caller's tag> file=<RINGBACK_FILE>`.",
  },
  {
    type: "var",
    name: "f",
    component: "scscf",
    route: "RINGBACK_STOP",
    summary: "The flags for `stop_media()`: `call-id=<Call-ID> from-tag=<caller's tag>`.",
  },
  {
    type: "var",
    name: "f",
    component: "scscf",
    route: "charging:outofcredit",
    summary: "The flags for `play_media()`: `call-id=<Call-ID> from-tag=<tag> file=<RO_TONE_FILE>`.",
  },
  {
    type: "stat",
    name: "charging_exempt",
    component: "scscf",
    summary: "Counter of calls to exempt numbers (emergency routing test, short codes, the exempt list): never charged.",
    details: "Incremented in route RO_ORIG. Status tab: \"Exempt calls\"; Prometheus `kamailio_script_charging_exempt`.",
  },
  {
    type: "stat",
    name: "charging_uncharged",
    component: "scscf",
    summary: "Counter of calls let through uncharged by the failure policy continue (each capped at RO_CAP_SECS).",
    details: "Incremented in route RO_FAILED. Status tab: \"Calls let through uncharged\" (a warning when not 0); the Overview's charging card shows it as uncharged.",
  },
  {
    type: "stat",
    name: "charging_unreachable",
    component: "scscf",
    summary: "Counter of call setups when the charging system couldn't be reached: no charging peer connected, no answer in time, or a 3xxx protocol error.",
    details: "Incremented in routes RO_ORIG, RO_TERM and RO_ANSWER; the failure policy then decides. Status tab: \"Charging system unreachable at setup\".",
  },
  {
    type: "stat",
    name: "charging_late_offer",
    component: "scscf",
    summary: "Counter of INVITEs without an SDP offer: ims_charging can't charge them, so the failure policy decides.",
    details: "Incremented in routes RO_ORIG and RO_TERM.",
  },
  {
    type: "stat",
    name: "charging_unattributed",
    component: "scscf",
    summary: "Counter of forwarded legs and conference dial-outs the TAS named nobody to charge for: the failure policy decides.",
    details: "Incremented in route RO_ORIG.",
  },
  {
    type: "stat",
    name: "charging_rejected",
    component: "scscf",
    summary: "Counter of calls refused by the failure policy reject (RO_REJECT_CODE) because the charging system couldn't be reached.",
    details: "Incremented in route RO_FAILED.",
  },
  {
    type: "stat",
    name: "charging_not_applicable",
    component: "scscf",
    summary: "Counter of calls the charging system answered 4011 (credit control not applicable): they go on uncharged, without the cap.",
    details: "Incremented in route RO_ANSWER. Status tab: \"Not credit-controlled (4011): uncharged\".",
    ref: "RFC 4006 9.1",
  },
  {
    type: "stat",
    name: "charging_refused_4012",
    component: "scscf",
    summary: "Counter of calls refused because the subscriber is out of credit (4012, or a 2001 that grants no time).",
    details: "Incremented in route RO_REFUSED.",
  },
  {
    type: "stat",
    name: "charging_refused_4010",
    component: "scscf",
    summary: "Counter of calls refused with 4010 END_USER_SERVICE_DENIED.",
    details: "Incremented in route RO_REFUSED.",
  },
  {
    type: "stat",
    name: "charging_refused_5030",
    component: "scscf",
    summary: "Counter of calls refused with 5030 USER_UNKNOWN: the charging system doesn't know the subscriber (often a missing service keyed by the MSISDN).",
    details: "Incremented in route RO_REFUSED. Status tab: a warning when not 0.",
  },
  {
    type: "stat",
    name: "charging_refused_5031",
    component: "scscf",
    summary: "Counter of calls refused with 5031 RATING_FAILED: the charging system can't rate the call (no tariff for the number or the service).",
    details: "Incremented in route RO_REFUSED. Status tab: a warning when not 0.",
  },
  {
    type: "stat",
    name: "charging_refused_other",
    component: "scscf",
    summary: "Counter of calls refused with any other Result-Code.",
    details: "Incremented in route RO_REFUSED.",
  },
  {
    type: "stat",
    name: "charging_announced",
    component: "scscf",
    summary: "Counter of out-of-credit announcements the PSTN gateway was asked to play.",
    details: "Incremented in route RO_ANNOUNCEMENT.",
  },
  {
    type: "stat",
    name: "charging_warned",
    component: "scscf",
    summary: "Counter of out-of-credit warning tones: calls warned before being ended for lack of credit.",
    details: "Incremented in event_route[charging:outofcredit].",
  },
  {
    type: "header",
    name: "X-EasyIMS-Charge-To",
    component: "scscf",
    summary:
      "EasyIMS's own header from the TAS: who pays for a forwarded leg (`role=fwd`) or a conference dial-out (`role=conf`), as `<URI>;role=…`. The S-CSCF believes it only from the TAS's address (RO_TAS_IP) and removes it from every request, so it never leaves the S-CSCF.",
  },
  {
    type: "header",
    name: "X-EasyIMS-Prompt",
    component: "scscf",
    summary:
      "EasyIMS's own header to the PSTN gateway: the Asterisk sound files of the out-of-credit announcement, joined with `&` (RO_PROMPT_HDR). Any copy the request carried is removed first.",
  },
  {
    type: "regex",
    name: "/^.*;[ ]*role=([a-z]+).*$/\\1/",
    component: "scscf",
    summary: "Keeps only the value of the `role` parameter of X-EasyIMS-Charge-To (`fwd` or `conf`): everything before `;role=` (spaces allowed) and after the lowercase word is dropped.",
  },
  {
    type: "regex",
    name: "/^\\+//",
    component: "scscf",
    summary: "Removes a leading `+` from the payer's number, so it is plain digits for the IMSI and MSISDN tests.",
  },
  {
    type: "regex",
    name: "^[0-9]{3,20}$",
    component: "scscf",
    summary: "3 to 20 digits and nothing else: an MSISDN (or another number), charged as `tel:+<digits>`.",
  },
  {
    type: "regex",
    name: "application/sdp|multipart/",
    component: "scscf",
    summary:
      "A Content-Type that is SDP or a multipart body (which may hold SDP): the INVITE carries an SDP offer, which ims_charging needs to charge the call. Unanchored and case-insensitive (`=~`).",
  },
  {
    type: "regex",
    name: "^[ ]*[*][ ]*$",
    component: "scscf",
    summary:
      "The Contact header is the wildcard `*` alone (spaces allowed): a REGISTER that removes every binding of the identity. RFC 3261 allows it only with `Expires: 0`.",
    ref: "RFC 3261 10.2.2",
  },
  {
    type: "regex",
    name: ">[^,]*;[ ]*expires[ ]*=",
    component: "scscf",
    summary:
      "The first contact (after its closing `>`, before any comma) has its own `expires` parameter, which overrides the Expires header for that contact.",
    ref: "RFC 3261 10.2.1.1",
  },
  {
    type: "regex",
    name: ">[^,]*;[ ]*expires[ ]*=[ ]*0+([^0-9]|$)",
    component: "scscf",
    summary:
      "The first contact's `expires` parameter is 0 (any number of zeros, then the end or a non-digit): this contact is being de-registered.",
    ref: "RFC 3261 10.2.2",
  },
];
