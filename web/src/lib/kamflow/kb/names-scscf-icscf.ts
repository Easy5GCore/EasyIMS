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
      "The result of `Ro_CCR()`, the Ro credit request for a new call (route orig, and route term with WITH_RO_TERM). Only with WITH_RO, which EasyIMS never defines: inactive.",
    phrase: "the result of sending the Ro CCR",
    details:
      "Copied from `$rc` right after `Ro_CCR()`, so a failure (for example, no dialog) is negative and the script answers 402. When the CCR goes out, `Ro_CCR()` returns 0, which ends the script at the call; processing resumes in the CHARGING_CCR_*_REPLY route when the CCA arrives. (Assigned directly from the call, as it was, it would be only 1 or 0 under Kamailio's default `return_mode`, so `< 0` never matched.)",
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
      "The result of the Ro credit request (CCR-Initial to the OCS) sent by `Ro_CCR()`. It is read in routes CHARGING_CCR_ORIG_REPLY and CHARGING_CCR_TERM_REPLY. Only with WITH_RO, which EasyIMS never defines: inactive.",
    phrase: "the result of the Ro credit request",
    values: {
      "1": "the OCS granted credit (Result-Code 2001): the call continues",
      "-1": "the OCS refused (Result-Code or the MSCC result not 2001, or no time granted); `$avp(cca_result_code)` says why",
      "-2": "error: no usable CCA (timeout, or the answer could not be parsed)",
    },
    details:
      "ims_charging stores it as text (\"1\", \"-1\", \"-2\"). In both reply routes, the `case -1` block has no `break` after its inner switch, so execution falls into `case -2` as well and also tries `send_reply(\"500\", \"Charging Error\")` after the first reply.",
  },
  {
    type: "avp",
    name: "cca_result_code",
    component: "scscf",
    summary:
      "The Diameter Result-Code of the OCS's credit-control answer (0 if it could not be parsed). The CCR reply routes map it to a SIP reply when the credit request failed. Only with WITH_RO: inactive.",
    phrase: "the OCS's Result-Code",
    values: {
      "5030": "DIAMETER_USER_UNKNOWN: the OCS does not know the subscriber; 403 \"Charging User not found\"",
      "5031": "DIAMETER_RATING_FAILED: the OCS cannot rate the service; 403 \"Rating failed\"",
      "4010": "DIAMETER_END_USER_SERVICE_DENIED; answered 402 \"Payment required - Unsufficient funds\" (credit limit reached is 4012, which goes to the default 402)",
      "5006": "DIAMETER_RESOURCES_EXCEEDED (RFC 6733); 486 \"Line limit exceeded\"",
    },
    ref: "RFC 4006 9",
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
];
