// Types for the trace knowledge base: typed entries that explain SIP, SDP,
// Diameter, N5 and log lines, and the explanations the engine builds from
// them. The data lives in ./kb/*.ts; the matching engine in ./engine.ts.

/**
 * How an item reads operationally; drives color and icon.
 * ok: success. info: normal step. muted: routine noise (keepalives, debug
 * chatter). warn: expected but notable, or degraded. error: a failure.
 */
export type Severity = "ok" | "info" | "muted" | "warn" | "error";

/** Each kind has its own lookup table. */
export type Kind =
  /** SIP method name: "INVITE". */
  | "sip-method"
  /** SIP status: matched against "<code> <reason>" first, then "<code>", then "4xx". */
  | "sip-status"
  /** SIP header name, any case; compact forms ("v", "i") as aliases. */
  | "sip-header"
  /** Header parameter name ("branch", "spi-c"); scope.header narrows it. */
  | "sip-param"
  /** SIP/SIPS/tel URI parameter ("lr", "transport", "alias"). */
  | "uri-param"
  /** Require/Supported/Proxy-Require/Unsupported value ("100rel", "sec-agree"). */
  | "option-tag"
  /** Media feature tag or ICSI/IARI value seen in Contact, Accept-Contact,
   * Feature-Caps, P-Preferred-Service ("+g.3gpp.icsi-ref", "audio",
   * "urn:urn-7:3gpp-service.ims.icsi.mmtel"). */
  | "feature-tag"
  /** A whole SDP line ("m=audio 21736 RTP/AVP 8 101"); usually a regex. */
  | "sdp-line"
  /** Diameter command short name ("UAR", "UAA"); scope.app narrows it. */
  | "diameter-command"
  /** Diameter AVP name ("Public-Identity"). */
  | "diameter-avp"
  /** Diameter Result-Code or Experimental-Result-Code, as a string ("2001");
   * scope.experimental tells the two tables apart. */
  | "diameter-result"
  /** N5 / Npcf_PolicyAuthorization HTTP: "POST /npcf-policyauthorization/v1/app-sessions",
   * "201", "403", JSON keys ("ascReqData", "medComponents"). */
  | "n5"
  /** A log message, matched against the text after "function(): " (or the
   * whole line when there is no Kamailio prefix). Use scope to narrow. */
  | "log"
  /** Anatomy of a log line: level names, prefix fields, columns. */
  | "log-field"
  /** SMS over IMS body (RP and TP layers): a decoder key ("RP-MR",
   * "TP-DCS"), a message type ("RP-DATA ms-to-network", "SMS-SUBMIT") or
   * a cause ("RP-Cause 22: Memory capacity exceeded"). */
  | "sms"
  /** The SIP trace's access words: a code or service ("nr", "VoNR"), a
   * dialog's summary ("VoWiFi → VoNR"), where a UE's access comes from
   * ("dialog", "earlier") and the filter's label ("Access"). */
  | "access";

/** Kamailio instances of the IMS, by systemd unit. */
export type Node = "pcscf" | "icscf" | "scscf";

/** Where an entry applies. Every field that is set must match. */
export interface Scope {
  /** sip-param: the header (lower case, long form) the parameter belongs to. */
  header?: string;
  /** log: the Kamailio module as printed ("ims_ipsec_pcscf", "tm", "<script>",
   * "<core>"), or "rtpengine", "pyhss", "systemd" for those units. */
  module?: string;
  /** log: the C function printed before "()" ("delete_unused_sa"). */
  fn?: string;
  /** log: which Kamailio instance logged it. Unset = any. */
  node?: Node | Node[];
  /** log: only for lines without a Kamailio prefix: the continuation lines
   * of a multi-line xlog, SIP/SDP dumps, rtpengine and systemd lines. */
  continuation?: boolean;
  /** diameter-command / diameter-avp: the application. */
  app?: "cx" | "rx" | "sh" | "gx" | "ro" | "s6a" | "base";
  /** diameter-result: true for Experimental-Result-Code (3GPP vendor codes). */
  experimental?: boolean;
}

/**
 * One knowledge-base entry.
 *
 * Templates ({@link Entry.title}, {@link Entry.text}, {@link Entry.action})
 * may reference named regex captures as `{name}`, and map an address to its
 * role in this trace with `{name|who}` ("10.62.0.244:34554" becomes
 * "UE1 (10.62.0.244)"). `{node}` is the reporting Kamailio instance
 * ("P-CSCF"), `{value}` the matched text.
 */
export interface Entry {
  /** Unique and stable, dotted: "sip.status.401", "log.pcscf.reg.source-ip". */
  id: string;
  kind: Kind;
  /** Exact value (case-insensitive), or a regex (named groups feed the
   * templates). An array lists aliases; the first that matches wins. */
  match: string | RegExp | (string | RegExp)[];
  scope?: Scope;
  /** Short heading, plain words. */
  title: string;
  /** What it is and what is happening, in plain language, 1 to 4 sentences. */
  text: string;
  /** Default "info". */
  severity?: Severity;
  /** What the operator should check or do; only when it is worth acting on. */
  action?: string;
  /** Where the explanation comes from: "RFC 3261 §20.42", "TS 24.229 §5.2.2",
   * "kamailio 6.0.5 ims_icscf/scscf_list.c", "EasyIMS kamailio_pcscf/route/register.cfg". */
  source: string;
  /** Script log lines: where they are logged, e.g. "P-CSCF route[REGISTER]". */
  where?: string;
  /** Named captures to show as a small table: capture name → label. */
  fields?: Record<string, string>;
}

/** Context the engine uses to fill templates and describe hops. */
export interface ExplainContext {
  /** Describes an address ("ip" or "ip:port") by its role in this trace. */
  who?: (addr: string) => string | undefined;
  /** Reporting node label for log lines ("P-CSCF"). */
  node?: string;
}

/** A built explanation, ready to render. */
export interface Explanation {
  /** False when nothing in the knowledge base matched. */
  known: boolean;
  id?: string;
  kind: Kind;
  title: string;
  text: string;
  severity: Severity;
  action?: string;
  source?: string;
  where?: string;
  /** Extra rows to show: labelled captures, decoded parts, hop. */
  facts: { label: string; value: string }[];
  /** The raw value that was explained. */
  raw: string;
}
