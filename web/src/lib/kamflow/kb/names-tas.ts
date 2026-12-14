// Named things of the MMTel TAS script (kamailio_tas.cfg, ADR-0029): its
// variables and AVPs, the fields of easyims-mmtel's decision (JSON), the
// headers and regexes it uses.
import type { NameDoc, VarDoc } from "./types.ts";

const T = "tas" as const;
const DECIDE = "easyims-mmtel's decision (GET /v1/decide)";

export const tasNames: NameDoc[] = [
  /* ---------------------------------------------------------------- */
  /* Flags                                                             */
  /* ---------------------------------------------------------------- */
  {
    type: "flag",
    name: "FLT_CAPTURE",
    component: T,
    summary:
      "Message flag 1, siptrace's `trace_flag`: marks the transaction for mirroring to the EasyIMS SIP-trace collector (HEP).",
    phrase: [
      "the transaction is marked for SIP-trace capture",
      "the transaction is not marked for SIP-trace capture",
    ],
    details:
      "Only set inside `#!ifdef CAPTURE_SCRIPT_MODE`, which EasyIMS never defines; siptrace `trace_mode` 1 mirrors every message instead (capture ID 105, the TAS row of the SIP trace).",
  },

  /* ---------------------------------------------------------------- */
  /* $var: the request, as sent to easyims-mmtel                       */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "psu",
    component: T,
    summary:
      "The P-Served-User header as received from the S-CSCF: the served user's URI with `sescase` and `regstate`.",
  },
  {
    type: "var",
    name: "prompt",
    component: T,
    summary:
      "The recordings easyims-mmtel chose for a dialled change code's spoken confirmation (the decision's `prompt`); sent to the conference focus in X-EasyIMS-Prompt.",
  },
  {
    type: "var",
    name: "vmt",
    component: T,
    summary:
      "A voicemail deposit URI (`sip:<mailbox>@vm.<domain>`) from easyims-mmtel's decision: route VOICEMAIL takes the mailbox from its user part.",
  },
  {
    type: "var",
    name: "vmop",
    component: T,
    summary: "What route VOICEMAIL does with the call.",
    values: {
      deposit: "leave a message in the mailbox in `$var(vmt)`",
      access: "a call to the voicemail number: open a mailbox",
    },
  },
  {
    type: "var",
    name: "why",
    component: T,
    summary:
      "Why a call goes to voicemail, for the greeting it hears: `busy` (busy, declined, Do Not Disturb) or `unavail` (no answer, not reachable).",
    values: { busy: "the busy greeting", unavail: "the unavailable greeting" },
  },
  {
    type: "var",
    name: "box",
    component: T,
    summary:
      "A mailbox number (the subscriber's MSISDN digits), sent to voicemail in X-EasyIMS-VM-Box.",
  },
  {
    type: "var",
    name: "mode",
    component: T,
    summary:
      "How a call to the voicemail number opens a mailbox (the decision's `vm_mode`).",
    values: {
      main: "the caller's own mailbox, without a PIN",
      login: "the caller types a mailbox number and PIN",
    },
  },
  {
    type: "var",
    name: "busy",
    component: T,
    summary:
      "`1`: the branch failed as busy (486 or 600, or a declined 603 when the busy target is voicemail) and the busy forward applies.",
    values: { "0": "not busy", "1": "busy" },
  },
  {
    type: "var",
    name: "served",
    component: T,
    summary:
      "The served user's URI, taken from P-Served-User: whose supplementary services apply.",
  },
  {
    type: "var",
    name: "case",
    component: T,
    summary:
      "Which leg the TAS serves: `orig` (the served user is calling) or `term` (the served user is called), from P-Served-User's `sescase`.",
    values: {
      orig: "the caller's services",
      term: "the called party's services",
    },
  },
  {
    type: "var",
    name: "reg",
    component: T,
    summary:
      "Whether the served user is registered: `reg` or `unreg`, from P-Served-User's `regstate`. A called party that is not registered gets forwarding on not registered (CFNL).",
    values: { reg: "registered", unreg: "not registered" },
  },
  {
    type: "var",
    name: "video",
    component: T,
    summary:
      "`1` when the INVITE's SDP offers video, else `0`: forwarding and barring rules may apply to video calls only.",
    values: { "0": "no video", "1": "a video call" },
  },
  {
    type: "var",
    name: "hi",
    component: T,
    summary:
      "History-Info of the call: in route MMTEL every History-Info value of the request (how it was already forwarded); in failure_route MMTEL_FAILURE the complete History-Info for the forwarding, prepared by easyims-mmtel.",
  },
  {
    type: "var",
    name: "pai",
    component: T,
    summary:
      "The request's P-Asserted-Identity values: the caller's network-asserted identity, used for barring and anonymous call rejection.",
  },
  {
    type: "var",
    name: "priv",
    component: T,
    summary:
      "The request's Privacy values (`id`, `none`...): whether the caller asked to hide (or show) the number for this call.",
  },
  {
    type: "var",
    name: "q",
    component: T,
    summary:
      "The path and query of the HTTP request to easyims-mmtel (`/v1/decide?...` or `/v1/register?...`), every value URL-encoded.",
  },
  {
    type: "var",
    name: "rc",
    component: T,
    summary:
      "The result of `http_connect`: the HTTP status from easyims-mmtel (200 on success), or a curl error number below 100 (28 timeout, 7 no connection).",
    values: { "200": "easyims-mmtel answered" },
  },
  {
    type: "var",
    name: "res",
    component: T,
    summary:
      "The body of easyims-mmtel's answer: the decision as JSON, read field by field with `jansson_get`.",
  },
  {
    type: "var",
    name: "exp",
    component: T,
    summary:
      "The third-party REGISTER's Expires value (how long the phone's registration lasts; 0 removes it), passed on to easyims-mmtel.",
  },

  /* ---------------------------------------------------------------- */
  /* $var: the decision                                                */
  /* ---------------------------------------------------------------- */
  {
    type: "var",
    name: "action",
    component: T,
    summary: `What to do with the call, from ${DECIDE}; \`continue\` when the field is missing.`,
    values: {
      continue:
        "let the call go on (with any identity changes and armed forwarding)",
      reject:
        "refuse the call (barring, anonymous call rejection, Do Not Disturb)",
      divert: "forward the call now (unconditional or not registered)",
      conference: "the call is to the conference factory",
      feature:
        "the caller dialled a change code (*72 and a number, *78…): easyims-mmtel has made the change, or refused it, and the call ends with the code and reason it gives",
      voicemail:
        "the caller dialled the voicemail number (or their own number): the call goes to voicemail (route VOICEMAIL)",
    },
  },
  {
    type: "var",
    name: "svc",
    component: T,
    summary:
      "The service behind the decision (OCB, ICB, ACR, DND, CFU, CFNL, CFB, CFNRy, CFNRc, OIR, CONF), for the logs and the Reason header.",
  },
  {
    type: "var",
    name: "nru",
    component: T,
    summary:
      "The Request-URI without a per-call code (*67 or *82 and a number): the number actually called, which the S-CSCF then routes. Empty when the caller dialled no such code.",
  },
  {
    type: "var",
    name: "code",
    component: T,
    summary:
      "The SIP response code of a rejection: 603 by default, 433 for anonymous call rejection, the network's Do Not Disturb response.",
    valuesAs: "code",
  },
  {
    type: "var",
    name: "reason",
    component: T,
    summary:
      "The reason phrase of a rejection, e.g. `Decline`, `Anonymity Disallowed`, `Busy Here`.",
  },
  {
    type: "var",
    name: "privacy",
    component: T,
    summary:
      "The Privacy value to put on the request (`id` when the caller's number is restricted, OIR, or the caller dialled the hide-my-number code; `none` for the show-my-number code); empty: leave Privacy as it is.",
  },
  {
    type: "var",
    name: "anon",
    component: T,
    summary:
      "`1`: replace the caller's From with `Anonymous <sip:anonymous@anonymous.invalid>` (OIR on the caller's leg, or the caller is hidden on the called party's leg).",
    values: { "0": "keep From", "1": "make From anonymous" },
  },
  {
    type: "var",
    name: "hide",
    component: T,
    summary:
      "`1`: the called party does not see callers' numbers (OIP off): P-Asserted-Identity is removed and From made anonymous.",
    values: { "0": "show the caller", "1": "hide the caller" },
  },
  {
    type: "var",
    name: "tir",
    component: T,
    summary:
      "`1`: the called party hides its number when it answers (TIR): the replies lose P-Asserted-Identity.",
    values: { "0": "no", "1": "hide the answering party" },
  },
  {
    type: "var",
    name: "colp",
    component: T,
    summary:
      "`1`: the caller does not see who answered (TIP off): the replies lose P-Asserted-Identity.",
    values: { "0": "no", "1": "hide the answering party" },
  },
  {
    type: "var",
    name: "target",
    component: T,
    summary:
      "Where an immediate forward goes: the new Request-URI (a SIP or tel URI).",
  },
  {
    type: "var",
    name: "newhi",
    component: T,
    summary:
      "The complete History-Info for an immediate forward: the old entries, the forwarding user's entry with a Reason, and the target with its `cause` (RFC 7044, RFC 4458).",
  },
  {
    type: "var",
    name: "div",
    component: T,
    summary:
      "A Diversion header value (RFC 5806) to add, when MMTel → Services → Add a Diversion header is on; empty otherwise.",
  },
  {
    type: "var",
    name: "notify",
    component: T,
    summary:
      "`1`: send `181 Call Is Being Forwarded` to the caller before forwarding.",
    values: { "0": "no 181", "1": "send 181" },
  },
  {
    type: "var",
    name: "t",
    component: T,
    summary:
      "A forwarding target: in route MMTEL the busy, no-answer or not-reachable target being armed; in failure_route MMTEL_FAILURE the one that applies to how the branch failed.",
  },
  {
    type: "var",
    name: "x",
    component: T,
    summary:
      "Scratch value: the Diversion header of an armed forwarding rule, copied into its AVP.",
  },
  {
    type: "var",
    name: "timer",
    component: T,
    summary:
      "The subscriber's no-reply time in seconds (5 to 180, default 20): how long the phone rings before forwarding on no answer.",
  },
  {
    type: "var",
    name: "ms",
    component: T,
    summary: "The no-reply time in milliseconds, for `t_set_fr`.",
  },
  {
    type: "var",
    name: "focus",
    component: T,
    summary:
      "The conference URI easyims-mmtel made for a conference factory call (`sip:conf-<id>@conf.<IMS domain>`).",
  },

  /* ---------------------------------------------------------------- */
  /* AVPs (kept with the transaction for the failure and reply routes) */
  /* ---------------------------------------------------------------- */
  {
    type: "avp",
    name: "served",
    component: T,
    summary:
      "The served user (the URI in P-Served-User), kept for the failure route: a busy, no-answer or not-reachable forward names this subscriber in X-EasyIMS-Charge-To, as the one who pays for the forwarded leg.",
  },
  {
    type: "avp",
    name: "isc_du",
    component: T,
    summary:
      "The S-CSCF's address taken from the ISC Route (`$du` after `loose_route`): forwarded branches go back there, so the S-CSCF routes them.",
  },
  {
    type: "avp",
    name: "cfb",
    component: T,
    summary:
      "The armed busy-forwarding target (CFB); `$null` when there is none.",
  },
  {
    type: "avp",
    name: "cfb_vm",
    component: T,
    summary:
      "`1`: the armed busy target is voicemail, so with WITH_VM_DECLINE_BUSY a declined call (603) goes there too.",
    values: { "0": "the busy target is not voicemail", "1": "the busy target is voicemail" },
  },
  {
    type: "avp",
    name: "cf_notify",
    component: T,
    summary:
      "`1`: the busy, no-answer or not-reachable forward that fires sends `181 Call Is Being Forwarded` to the caller first (the rule's notify-caller, with MMTel → Services → Send 181 on).",
    values: { "0": "no 181", "1": "send 181" },
  },
  {
    type: "avp",
    name: "cfb_hi",
    component: T,
    summary: "History-Info for a busy forward (cause 486).",
  },
  {
    type: "avp",
    name: "cfb_div",
    component: T,
    summary:
      "Diversion header for a busy forward (empty unless the Diversion header is on).",
  },
  {
    type: "avp",
    name: "cfnr",
    component: T,
    summary: "The armed no-answer target (CFNRy); `$null` when there is none.",
  },
  {
    type: "avp",
    name: "cfnr_hi",
    component: T,
    summary: "History-Info for a no-answer forward (cause 408).",
  },
  {
    type: "avp",
    name: "cfnr_div",
    component: T,
    summary: "Diversion header for a no-answer forward.",
  },
  {
    type: "avp",
    name: "cfnrc",
    component: T,
    summary:
      "The armed not-reachable target (CFNRc); `$null` when there is none.",
  },
  {
    type: "avp",
    name: "cfnrc_hi",
    component: T,
    summary: "History-Info for a not-reachable forward (cause 503).",
  },
  {
    type: "avp",
    name: "cfnrc_div",
    component: T,
    summary: "Diversion header for a not-reachable forward.",
  },
  {
    type: "avp",
    name: "hide_answer",
    component: T,
    summary:
      "`1`: onreply_route MMTEL_REPLY removes the answering party's identity from 18x and 2xx replies (TIR, or TIP off).",
    values: { "0": "no", "1": "hide the answering party" },
  },
  {
    type: "avp",
    name: "conf_uri",
    component: T,
    summary:
      "The conference URI, put with `;isfocus` in the Contact of the focus's replies.",
  },

  /* ---------------------------------------------------------------- */
  /* The decision's JSON fields                                        */
  /* ---------------------------------------------------------------- */
  {
    type: "json",
    name: "action",
    component: T,
    summary: `${DECIDE}: continue, reject, divert, conference, feature (a dialled change code) or voicemail (the voicemail number).`,
  },
  {
    type: "json",
    name: "vm_box",
    component: T,
    summary: `${DECIDE}: with action voicemail and vm_mode main, the caller's own mailbox.`,
  },
  {
    type: "json",
    name: "vm_mode",
    component: T,
    summary: `${DECIDE}: with action voicemail, main (the caller's own mailbox, no PIN) or login (mailbox number and PIN).`,
  },
  {
    type: "json",
    name: "prompt",
    component: T,
    summary: `${DECIDE}: with spoken confirmations on, what the conference focus plays to a dialled change code's caller: Asterisk sound names joined with \`&\` (the change, the forwarding number digit by digit, or why it was refused). Empty: the call ends with \`code\` and \`reason\`.`,
  },
  {
    type: "json",
    name: "service",
    component: T,
    summary: `${DECIDE}: the service behind the action (OCB, ICB, ACR, DND, CFU, CFNL, OIR, CDIV...).`,
  },
  {
    type: "json",
    name: "code",
    component: T,
    summary: `${DECIDE}: the response code of a rejection, or the answer that ends a dialled change code's call.`,
  },
  {
    type: "json",
    name: "reason",
    component: T,
    summary: `${DECIDE}: the reason phrase of a rejection, or what a dialled change code did ("Call forwarding on") or why it was refused.`,
  },
  {
    type: "json",
    name: "privacy",
    component: T,
    summary: `${DECIDE}: the Privacy value to add (\`id\` for OIR).`,
  },
  {
    type: "json",
    name: "anon",
    component: T,
    summary: `${DECIDE}: 1 to make From anonymous.`,
  },
  {
    type: "json",
    name: "hide_caller",
    component: T,
    summary: `${DECIDE}: 1 when the called party does not see callers (OIP off).`,
  },
  {
    type: "json",
    name: "tir",
    component: T,
    summary: `${DECIDE}: 1 when the called party hides its number when answering (TIR).`,
  },
  {
    type: "json",
    name: "strip_colp",
    component: T,
    summary: `${DECIDE}: 1 when the caller does not see who answered (TIP off).`,
  },
  {
    type: "json",
    name: "target",
    component: T,
    summary: `${DECIDE}: the target of an immediate forward.`,
  },
  {
    type: "json",
    name: "hi",
    component: T,
    summary: `${DECIDE}: History-Info for an immediate forward.`,
  },
  {
    type: "json",
    name: "div",
    component: T,
    summary: `${DECIDE}: Diversion header for an immediate forward.`,
  },
  {
    type: "json",
    name: "notify",
    component: T,
    summary: `${DECIDE}: 1 to send 181 to the caller.`,
  },
  {
    type: "json",
    name: "ev_notify",
    component: T,
    summary: `${DECIDE}: 1 to send 181 to the caller when an armed forward (busy, no answer, not reachable) fires.`,
  },
  {
    type: "json",
    name: "busy",
    component: T,
    summary: `${DECIDE}: the busy-forwarding target (CFB), if any.`,
  },
  {
    type: "json",
    name: "busy_hi",
    component: T,
    summary: `${DECIDE}: History-Info for a busy forward.`,
  },
  {
    type: "json",
    name: "busy_div",
    component: T,
    summary: `${DECIDE}: Diversion header for a busy forward.`,
  },
  {
    type: "json",
    name: "noans",
    component: T,
    summary: `${DECIDE}: the no-answer target (CFNRy), if any.`,
  },
  {
    type: "json",
    name: "noans_hi",
    component: T,
    summary: `${DECIDE}: History-Info for a no-answer forward.`,
  },
  {
    type: "json",
    name: "noans_div",
    component: T,
    summary: `${DECIDE}: Diversion header for a no-answer forward.`,
  },
  {
    type: "json",
    name: "timer",
    component: T,
    summary: `${DECIDE}: the no-reply time in seconds.`,
  },
  {
    type: "json",
    name: "unreach",
    component: T,
    summary: `${DECIDE}: the not-reachable target (CFNRc), if any.`,
  },
  {
    type: "json",
    name: "unreach_hi",
    component: T,
    summary: `${DECIDE}: History-Info for a not-reachable forward.`,
  },
  {
    type: "json",
    name: "unreach_div",
    component: T,
    summary: `${DECIDE}: Diversion header for a not-reachable forward.`,
  },
  {
    type: "json",
    name: "focus",
    component: T,
    summary: `${DECIDE}: the conference URI for a conference factory call.`,
  },
  {
    type: "json",
    name: "ruri",
    component: T,
    summary: `${DECIDE}: the Request-URI without the per-call code the caller dialled before the number (*67 hide my number, *82 show it).`,
  },

  /* ---------------------------------------------------------------- */
  /* Headers, codes, types and regexes                                 */
  /* ---------------------------------------------------------------- */
  {
    type: "header",
    name: "P-Served-User",
    component: T,
    summary:
      "Added by the S-CSCF on ISC: the user whose services apply, with `sescase` (orig or term) and `regstate` (reg or unreg).",
    ref: "RFC 5502; TS 24.229 5.4.3.2",
  },
  {
    type: "header",
    name: "X-EasyIMS-Prompt",
    component: T,
    summary:
      "EasyIMS's own header to the conference focus: the Asterisk sounds its announce extension plays (`Playback`), joined with `&`. Added by route ANNOUNCE; one that comes with a caller's INVITE is removed first, so only easyims-mmtel chooses what is played.",
  },
  {
    type: "header",
    name: "X-EasyIMS-VM",
    component: T,
    summary:
      "EasyIMS's own headers to the voicemail instance (removed from every incoming INVITE by the `^X-EasyIMS-VM` match, so a caller cannot choose a mailbox): `X-EasyIMS-VM` says deposit, main or login, `X-EasyIMS-VM-Box` the mailbox, `X-EasyIMS-VM-Why` busy or unavail. Added by routes VM_DEPOSIT and VOICEMAIL.",
  },
  {
    type: "header",
    name: "Event",
    component: T,
    summary:
      "The event package of a SUBSCRIBE; `message-summary` (RFC 3842) is the message-waiting indication.",
  },
  {
    type: "header",
    name: "History-Info",
    component: T,
    summary:
      "How the call was retargeted: one entry per Request-URI, a forwarded target with a `cause` URI parameter (302 always, 486 busy, 408 no answer, 503 not reachable, 404 not registered). The TAS replaces it when it forwards.",
    ref: "RFC 7044; RFC 4458; TS 24.604 4.5.2.6.2",
  },
  {
    type: "header",
    name: "Diversion",
    component: T,
    summary:
      "Pre-IMS record of a forward (who forwarded, why, how often), added only when the network setting asks for it.",
    ref: "RFC 5806",
  },
  {
    type: "header",
    name: "Reason",
    component: T,
    summary:
      'Why the call was refused: `SIP;cause=<code>;text="<service>"`, e.g. `text="OCB"`.',
    ref: "RFC 3326",
  },
  {
    type: "header",
    name: "Replaces",
    component: T,
    summary:
      "Names a call (Call-ID, to-tag, from-tag) that this INVITE takes over: a transfer, or the conference focus taking a phone's call with the person it adds. The TAS applies no services to such an INVITE.",
    ref: "RFC 3891; TS 24.605 4.5.2.1.2",
  },
  {
    type: "header",
    name: "X-EasyIMS-Conf",
    component: T,
    summary:
      "`create`: added by route CONF_FACTORY so the conference focus makes a new conference for this INVITE. Removed from anything else on the way to the focus (route CONF_CLEAN): without it, an INVITE to a conference that does not exist is refused.",
  },
  {
    type: "htable",
    name: "conf",
    component: T,
    summary:
      "The calls of the conference focus: Call-ID => conference URI. Lets the TAS put `<conference URI>;isfocus` in the Contact of everything the focus sends in that call.",
    details:
      "Written by routes CONF_FACTORY (a new conference), CONF_OUT_OF_DIALOG (someone joining by dialling the conference URI) and CONF_DIAL_OUT (the focus calling a participant); read by route CONF_WITHINDLG; an entry goes with the call's BYE, or after 4 hours (`autoexpire=14400`). In memory only.",
    setting: "MMTel services → Conferences switch",
  },
  {
    type: "htable",
    name: "confowner",
    component: T,
    summary:
      "Each conference's creator: conference URI => the subscriber who created it. The focus's dial-outs are charged to that subscriber (X-EasyIMS-Charge-To with `role=conf`, online charging).",
    details:
      "Written by route CONF_FACTORY when a subscriber creates a conference; read by route CONF_DIAL_OUT for each participant the focus calls. An entry goes after 24 hours (`autoexpire=86400`). In memory only: after a TAS restart a running conference's dial-outs have no creator, and the S-CSCF applies the charging failure policy to them.",
    setting: "MMTel services → Conferences switch; Charging → What is charged → Conference dial-outs",
  },
  {
    type: "header",
    name: "X-EasyIMS-Charge-To",
    component: T,
    summary:
      "EasyIMS's own header to the S-CSCF: who pays for this leg, as `<URI>;role=fwd` (a forwarded call: the subscriber who forwarded it) or `<URI>;role=conf` (a conference dial-out: the conference's creator). The TAS removes any copy an INVITE arrives with, so only its own reaches the S-CSCF, which believes it only from the TAS's address and never passes it on.",
    setting: "Charging → What is charged → Forwarded legs and Conference dial-outs (the S-CSCF uses it only with online charging on)",
  },
  {
    type: "var",
    name: "conf",
    component: T,
    route: "CONF_DIAL_OUT",
    summary:
      "The conference URI of a call the focus places: `sip:<From user>@conf.<domain>` (the focus puts the conference ID in the From user).",
  },
  {
    type: "var",
    name: "route",
    component: T,
    route: "CONF_DIAL_OUT",
    summary:
      "The Route header line `Route: <SCSCF_ORIG>` put first in the focus's call (built in a variable because defines are not expanded inside quoted strings).",
  },
  {
    type: "header",
    name: "Refer-Sub",
    component: T,
    summary:
      "Whether a REFER creates a subscription; removed on the way to the conference focus, which mishandles `Refer-Sub: false`.",
    ref: "RFC 4488",
  },
  {
    type: "code",
    name: "300",
    component: T,
    phrase: "Multiple Choices",
    summary:
      "Here only the bound of `$rs < 300`: provisional (1xx) and success (2xx) replies, not final failures.",
    ref: "RFC 3261 21.3.1",
  },
  {
    type: "mime",
    name: "message/sip",
    component: T,
    summary:
      "A whole SIP message as a body: in a third-party REGISTER, the phone's own REGISTER (iFC `IncludeRegisterRequest`).",
    ref: "RFC 3261 27.5; TS 29.228 B.2.2",
  },
  {
    type: "iterator",
    name: "vidit",
    component: T,
    summary: "Walks the lines of the SDP in route VIDEO_POLICY; `$sdpitval(vidit)` is the current line. A video m-line is replaced by the same line with port 0.",
  },
  {
    type: "var",
    name: "vline",
    component: T,
    summary: "A video m-line of the SDP with its port set to 0, without the line ending: the line that replaces the original.",
  },
  {
    type: "regex",
    name: "^m=video [1-9]",
    component: T,
    summary: "Matches an SDP video m-line whose port is not 0, that is, a video stream that is offered or accepted.",
  },
  {
    type: "regex",
    name: "/^m=video [0-9]+ /m=video 0 /",
    component: T,
    summary: "Substitution: replaces the port of a `m=video <port> ` line with 0.",
  },
  {
    type: "regex",
    name: ";[ ]*sescase=orig",
    component: T,
    summary:
      "P-Served-User says the originating case: the served user is the caller.",
  },
  {
    type: "regex",
    name: "^[ ]*message-summary",
    component: T,
    summary:
      "The Event header names the message-summary package: a phone's message-waiting subscription.",
  },
  {
    type: "regex",
    name: "^X-EasyIMS-VM",
    component: T,
    summary:
      "Every header whose name starts with X-EasyIMS-VM (remove_hf_re): the voicemail instructions only this TAS may add.",
  },
  {
    type: "regex",
    name: ";[ ]*regstate=unreg",
    component: T,
    summary: "P-Served-User says the served user is not registered.",
  },
  {
    type: "regex",
    name: "(^|[ ;,])id([ ;,]|$)",
    component: T,
    summary:
      "The Privacy header asks for `id`: hide the caller's network-asserted identity.",
  },
  {
    type: "regex",
    name: "none",
    component: T,
    summary:
      "The Privacy header has `none`: the caller asked to show the number for this call (overrides OIR).",
  },
  {
    type: "regex",
    name: "anonymous@anonymous.invalid",
    component: T,
    summary:
      "From is already the anonymous URI (RFC 3323), so it is not replaced again.",
  },
  {
    type: "regex",
    name: "100rel",
    component: T,
    summary:
      "Require lists `100rel` (reliable provisional replies): the only extension kept on the way to the conference focus.",
  },
];

export const tasVars: VarDoc[] = [
  {
    name: "$T_reply_code",
    summary:
      "In a failure route: the code of the reply that ended the branch (408 when it timed out).",
    details:
      "tmx module. The TAS logs it with the forwarding it applies (CFB after 486, CFNRy or CFNRc after 408).",
  },
  {
    name: "{s.urlencode.param}",
    summary:
      "`{s.urlencode.param}`: URL-encodes a value for use as a query parameter (`:`, `;`, `@`, `<`... become `%xx`).",
    details:
      "The TAS encodes every value it puts in the query of its HTTP requests to easyims-mmtel (URIs, History-Info, Call-ID).",
  },
];
