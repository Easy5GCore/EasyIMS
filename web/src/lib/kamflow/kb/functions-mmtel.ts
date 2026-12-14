// Functions and defines of the MMTel TAS script
// (internal/ims/templates/kamailio_tas/kamailio_tas.cfg, ADR-0029) that the
// CSCF scripts do not use, plus the TAS's meaning of shared ones.
import type { DefineDoc, FnDoc } from "./types.ts";

const DOC = "https://www.kamailio.org/docs/modules/6.0.x/modules/";

export const mmtelFunctions: FnDoc[] = [
  {
    name: "http_connect",
    module: "http_client",
    summary:
      "TAS: asks easyims-mmtel over its loopback HTTP API, through the connection named `mmtel` (MMTEL_URL), and stores the response body.",
    details:
      "With three parameters it is a GET: route[MMTEL] calls `/v1/decide?case=…&served=…&ruri=…` for every initial INVITE the iFCs send and gets a JSON decision (continue, reject, divert, conference, plus the forwarding targets armed for busy, no reply and not reachable). With five it is a POST: route[THIRD_PARTY_REGISTER] sends the phone's REGISTER (the `message/sip` body of the third-party REGISTER) to `/v1/register` so Ut knows the address the phone registered from.\n\n" +
      "The connection's timeout is DECISION_TIMEOUT_MS milliseconds (`timeout_mode` 2). The function blocks the worker while it waits, which is why the TAS has its own workers and the timeout is short.",
    params: [
      {
        name: "connection",
        doc: '`mmtel`, defined by `modparam("http_client", "httpcon", MMTEL_URL)`.',
      },
      {
        name: "url",
        doc: "The path and query appended to the connection's base URL.",
      },
      { name: "content_type", doc: "(POST form) `message/sip`." },
      { name: "data", doc: "(POST form) `$rb`, the embedded REGISTER." },
      { name: "result", doc: "`$var(res)`: the response body." },
    ],
    returns:
      "The HTTP status (200 on success); below 100 a curl error (for example 28 for a timeout). The script treats anything but 200 as no decision and lets the call continue untouched.",
    ims: "The TAS is a proxy-mode AS on ISC (TS 24.229 §5.7.4); the service logic (TS 24.604, 24.607, 24.608, 24.611) is in easyims-mmtel.",
    pitfalls:
      "A slow decision delays call setup by up to DECISION_TIMEOUT_MS. If easyims-mmtel is down every call goes through without services: check its unit when forwarding stops working.",
    docUrl: DOC + "http_client.html#http_client.f.http_connect",
  },
  {
    name: "jansson_get",
    module: "jansson",
    // Same summary as functions-ims.ts (a later file only adds the overload).
    summary: "P-CSCF: reads one field from a PCF notification's JSON body.",
    overloads: {
      tas: "TAS: reads one field of easyims-mmtel's decision (`action`, `code`, `target`, `hi`, `busy`, `noans`, `timer`…). Missing fields leave the variable unchanged, so the script sets defaults first.",
    },
    docUrl: DOC + "jansson.html#jansson.f.jansson_get",
  },
  {
    name: "sdp_with_media",
    module: "sdpops",
    summary: "True when the SDP body offers a media stream of the given type.",
    details:
      "The TAS checks `video` so easyims-mmtel can apply media conditions of forwarding and barring rules (a rule may apply to video calls only).",
    params: [{ name: "type", doc: "The media type, e.g. `video` or `audio`." }],
    returns: "1 the SDP has that media line; -1 otherwise or no SDP.",
    docUrl: DOC + "sdpops.html#sdpops.f.sdp_with_media",
  },
  {
    name: "t_reset_fr",
    module: "tm",
    summary:
      "Puts the transaction's final-response timers back to the module defaults.",
    details:
      "The TAS shortens `fr_inv_timer` to the subscriber's no-reply time when call forwarding on no reply is armed (`t_set_fr`). When the call is then forwarded, the new branch must ring for the normal time again, so failure_route[MMTEL_FAILURE] resets the timers before relaying.",
    returns: "1 always.",
    docUrl: DOC + "tm.html#tm.f.t_reset_fr",
  },
  {
    name: "uac_replace_from",
    module: "uac",
    summary:
      "Replaces the From header's display name and URI; the original comes back in every later message of the dialog in the other direction.",
    details:
      "The TAS makes a caller anonymous (`\"Anonymous\" <sip:anonymous@anonymous.invalid>`, RFC 3323) when caller ID restriction applies, on the caller's leg (OIR, privacy) or the called party's (no OIP, or the caller asked for privacy). With `restore_mode` auto the original is stored in a Record-Route parameter (`vsf`) and restored in replies and in requests from the called party, so the dialog still matches on the caller's side.",
    params: [
      { name: "display", doc: "The new display name, `Anonymous`." },
      { name: "uri", doc: "The new URI, `sip:anonymous@anonymous.invalid`." },
    ],
    returns: "1 replaced; -1 error.",
    ims: "Originating identity restriction, TS 24.607 §4.5.2.",
    pitfalls:
      "Needs `record_route()` in the same request: without the Record-Route parameter the From cannot be restored.",
    docUrl: DOC + "uac.html#uac.f.uac_replace_from",
  },
];

const MMTEL = "MMTel services";

export const mmtelDefines: DefineDoc[] = [
  {
    name: "WITH_CONFERENCE",
    summary:
      "TAS: conference calls (TS 24.147). An INVITE to a conference factory URI goes to the conference focus with a fresh conference URI (route CONF_FACTORY), the replies carry `Contact: <conference URI>;isfocus` (onreply_route CONF_REPLY), and IMS headers the focus would refuse are removed (route CONF_CLEAN). Requests to a conference URI go to the focus or to easyims-mmtel's conference listener (routes CONF_OUT_OF_DIALOG, CONF_WITHINDLG), and the focus's calls to participants go out through the S-CSCF (route CONF_DIAL_OUT). Without it a factory INVITE gets 403.",
    setting:
      MMTEL + " → Conferences switch (site `mmtel.conference.enabled`, off)",
  },
  {
    name: "WITH_ANNOUNCE",
    summary:
      "TAS: spoken confirmations of dialled feature codes. When easyims-mmtel's decision for a change code carries `prompt`, the call goes to the conference focus's announce extension (route ANNOUNCE), which answers, plays those recordings and hangs up, instead of ending with the decision's response code.",
    setting:
      MMTEL + " → Feature codes → Spoken confirmation (site `mmtel.feature_codes.announce`, on for new sites)",
  },
  {
    name: "WITH_LOCAL_UA",
    summary:
      "TAS: one of its Asterisk user agents runs (the conference focus, for conferences or spoken confirmations, or voicemail), so route CONF_CLEAN, which strips the IMS headers they would refuse, is compiled in.",
    setting:
      MMTEL + " → Conferences, Feature codes → Spoken confirmation, or Voicemail",
  },
  {
    name: "WITH_VOICEMAIL",
    summary:
      "TAS: built-in voicemail (ADR-0033). A forwarding target on the voicemail domain goes straight to the voicemail instance (route VM_DEPOSIT) instead of back to the S-CSCF, a call to the voicemail number goes there too (route VOICEMAIL), and any request sent to the voicemail domain from outside gets 404.",
    setting: MMTEL + " → Voicemail switch (site `mmtel.voicemail.enabled`, off)",
  },
  {
    name: "VM_DOMAIN",
    summary:
      "TAS: the voicemail domain (`vm.<domain>`), the host of the deposit URIs easyims-mmtel puts in its decisions (`sip:<mailbox>@vm.<domain>`). It is not in DNS: only this TAS's own decisions reach voicemail.",
  },
  {
    name: "VM_URI",
    summary:
      "TAS: the voicemail instance's entry point (`sip:vm@<voicemail address>:<port>`), the Request-URI and next hop of every call to voicemail; X-EasyIMS-VM says what to do.",
    setting: MMTEL + " → Voicemail → Addresses",
  },
  {
    name: "WITH_VM_DECLINE_BUSY",
    summary:
      "TAS: a call the subscriber declines (603) counts as busy when the busy target is voicemail, so the caller can leave a message (failure_route MMTEL_FAILURE).",
    setting: MMTEL + " → Voicemail → Declined calls go to voicemail (on)",
  },
  {
    name: "WITH_MWI",
    summary:
      "TAS: message waiting by SIP. A phone's originating SUBSCRIBE with `Event: message-summary` (iFC priority 47) goes to easyims-mmtel (route MWI), which NOTIFYs the mailbox's counts.",
    setting: MMTEL + " → Voicemail → Message waiting by SIP (on)",
  },
  {
    name: "MWI_EVENTS",
    summary:
      "TAS: easyims-mmtel's message-waiting listener (voicemail address, MWI port), the next hop (`$du`) of message-summary subscriptions.",
    setting: MMTEL + " → Voicemail → MWI port",
  },
  {
    name: "ANN_URI",
    summary:
      "TAS: the conference focus's announce extension (`sip:announce@<focus address>:<port>`), the Request-URI and next hop of a feature code's call with a spoken confirmation (route ANNOUNCE).",
    setting: MMTEL + " → Conferences → Focus addresses",
  },
  {
    name: "MMTEL_URL",
    summary:
      "TAS: the http_client connection `mmtel`, easyims-mmtel's loopback control API that makes the per-call decisions.",
    setting: MMTEL + " → Advanced → easyims-mmtel control port",
  },
  {
    name: "DECISION_TIMEOUT_MS",
    summary:
      "TAS: how long, in milliseconds, it waits for easyims-mmtel's decision before letting the call continue without services.",
    setting: MMTEL + " → Advanced → Decision timeout",
  },
  {
    name: "CONF_DOMAIN",
    summary:
      "TAS: the host of conference URIs (`conf.<domain>`); requests to it go to the conference focus.",
  },
  {
    name: "CONF_FOCUS",
    summary:
      "TAS: the conference focus's SIP address, used as the next hop (`$du`) for conference requests.",
    setting: MMTEL + " → Conferences → Focus addresses",
  },
  {
    name: "CONF_IP",
    summary:
      "TAS: the conference focus's address. An INVITE from it is the focus calling a participant (route CONF_DIAL_OUT); its in-dialog requests get the conference URI as Contact.",
    setting: MMTEL + " → Conferences → Focus SIP address",
  },
  {
    name: "CONF_EVENTS",
    summary:
      "TAS: easyims-mmtel's conference listener (focus address, events port): the conference event package's SUBSCRIBEs and REFERs sent to a conference URI outside the call go here.",
    setting: MMTEL + " → Conferences → Events port",
  },
  {
    name: "SCSCF_URI",
    summary:
      "TAS: the S-CSCF's SIP address, the next hop (`$du`) of the focus's calls to participants.",
  },
  {
    name: "SCSCF_ORIG",
    summary:
      "TAS: the Route put on the focus's calls to participants, `sip:orig@<S-CSCF>;lr`. The `orig` user makes the S-CSCF treat them as originating requests from an application server (TS 24.229 §5.7.3): on-net, or to the PSTN gateway, like any call.",
  },
];
