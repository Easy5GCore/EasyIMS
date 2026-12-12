// Routing-flow explanations: the shared knowledge-base format.
// The UI owns this file and index.ts; every other file in kb/ is content
// (plain data typed with these interfaces).

export type Component = "pcscf" | "icscf" | "scscf" | "tas";

/** One module function or core keyword the scripts call. */
export interface FnDoc {
  /** The script name, e.g. "t_relay", "ipsec_forward", "save". */
  name: string;
  /** The Kamailio module (e.g. "tm", "ims_ipsec_pcscf"), or "core". */
  module: string;
  /** One plain sentence: what it does here. */
  summary: string;
  /** Markdown, 1–3 short paragraphs: behaviour, side effects, return code meaning. */
  details?: string;
  /** One entry per argument position; the last may set `rest` to cover any further arguments. */
  params?: ParamDoc[];
  /** Return-code semantics, e.g. "1 found, -1 not found; false stops the if". */
  returns?: string;
  /** The IMS / 3GPP meaning, when relevant. */
  ims?: string;
  /** Common mistakes or gotchas. */
  pitfalls?: string;
  /** The upstream module doc anchor. Shown as a link only; never fetched. */
  docUrl?: string;
  /** A per-component meaning when the same name means different things. */
  overloads?: Record<string, string>; // keyed by "pcscf" | "icscf" | "scscf" | "tas"
  /**
   * Clauses for plain-English readings of a condition that calls it:
   * [true, false], with {0}, {1}... standing for the arguments in words.
   */
  reads?: [string, string];
}

/** How the value given for an argument is read, so each value is explained on its own. */
export type ArgAs =
  /** A plain value: the parameter's doc explains it (variables inside are explained too). */
  | "text"
  | "route"
  | "flag"
  /** A method or a "|"-separated list of methods. */
  | "methods"
  | "header"
  /** A whole header line, "Name: value\r\n". */
  | "hfline"
  /** A SIP status code. */
  | "code"
  /** A regular expression of SIP status codes (t_check_status). */
  | "codes"
  | "httpcode"
  /** A reason phrase (explained from the code next to it). */
  | "reason"
  | "profile"
  | "htable"
  /** "table=>key" (sht_lock...). */
  | "htkey"
  | "regex"
  /** A substitution, "/regex/replacement/flags". */
  | "subst"
  /** A string naming a variable to read or write, e.g. "$var(x)". */
  | "pvname"
  /** Text with variables (log lines, bodies). */
  | "format"
  | "level"
  | "mime"
  /** A usrloc/registrar domain (table) name, e.g. "location". */
  | "usrloc"
  | "iterator"
  | "sqlcon"
  | "sqlres"
  | "sql"
  | "json"
  /** An SDP line or line prefix ("m=", "a=inactive"). */
  | "sdp"
  | "stat"
  /** A number of milliseconds / seconds. */
  | "ms"
  | "s";

export interface ParamDoc {
  name: string;
  /** What the argument at this position means for this function. */
  doc: string;
  /** How the value is read (default "text"). */
  as?: ArgAs;
  /** This entry also covers every later argument (variadic functions). */
  rest?: boolean;
  /** Meanings of specific values, e.g. { orig: "the UE is the caller" }; a value not listed is reported as unexplained. */
  values?: Record<string, string>;
}

/** The kinds of named things explained one by one (see NameDoc). */
export type NameKind =
  /** Message flags (FLT_*) and branch flags (FLB_*), by define name or number. */
  | "flag"
  /** Script variables by name: $var(x), $avp(x), $xavp(x), $dlg_var(x), $shv(x). */
  | "var"
  | "avp"
  | "xavp"
  | "dlgvar"
  | "shv"
  /** Fixed-key pseudo-variables, written as the class and key: "uac_req(ouri)", "expires(min)". */
  | "pvkey"
  | "htable"
  | "profile"
  | "header"
  | "httpheader"
  | "method"
  /** SIP status codes. */
  | "code"
  /** HTTP status codes (N5, xhttp, nghttp2). */
  | "httpcode"
  /** Regular expressions and substitutions, by their exact text (or a pattern, see `pattern`). */
  | "regex"
  /** Other literals with a fixed meaning, e.g. values that come from settings. */
  | "literal"
  /** Core identifiers: uri, myself, src_ip, proto... */
  | "core"
  | "keyword"
  | "op"
  /** Log levels: L_INFO... */
  | "level"
  | "mime"
  | "usrloc"
  | "iterator"
  | "sqlcon"
  | "sqlres"
  | "sql"
  | "json"
  | "sdp"
  | "stat";

/** One named thing, explained in the context of the EasyIMS scripts. */
export interface NameDoc {
  type: NameKind;
  /** The name as written (headers and methods match case-insensitively). */
  name: string;
  /** Only in these CSCFs (default: all three). */
  component?: Component | Component[];
  /** Only inside this route block (name as written; "" for request_route). */
  route?: string;
  /** `name` is a JavaScript regular expression matched against the whole value (literals rendered from settings). */
  pattern?: boolean;
  /** Plain language: what it is and what it holds or does here. */
  summary: string;
  /** Markdown with more detail: who sets it, who reads it, edge cases. */
  details?: string;
  /** Clause(s) for plain-English readings of conditions: "the request came from the UE", or [true, false]. */
  phrase?: string | [string, string];
  /** Meanings of the values it holds or is compared with, e.g. { "1": "success", "-1": "failure" }. */
  values?: Record<string, string>;
  /** The values it holds are of this kind: literals compared with it are explained as such (e.g. "code"). */
  valuesAs?: NameKind;
  /** The EasyIMS GUI setting that sets or controls it. */
  setting?: string;
  /** A short spec reference, e.g. "TS 24.229 5.2.6.3.2" or "RFC 3261 20.30". */
  ref?: string;
}

export type RouteKind =
  | "request_route"
  | "route"
  | "failure_route"
  | "onreply_route"
  | "branch_route"
  | "event_route"
  | "reply_route";

/** One named route block in one component. */
export interface RouteDoc {
  component: Component;
  kind: RouteKind;
  /** The block name as written ("" for request_route), e.g. "MO", "tm:local-request". */
  name: string;
  /** A human title, e.g. "Calls from the phone (originating)". */
  title: string;
  /** Markdown: what this block is for, when it runs, what comes in and goes out. */
  purpose: string;
  /** Markdown: the walk-through of its main decisions in order. */
  steps?: string;
  /** The 3GPP context (procedure, spec and section, sparingly). */
  ims?: string;
  /** Other route names it hands off to or is triggered from. */
  related?: string[];
}

/** Pseudo-variables and transformations used in conditions. */
export interface VarDoc {
  /** E.g. "$rm", "$ru", "$avp(...)", "$sht(...)", "{s.select,...}". */
  name: string;
  summary: string;
  details?: string;
}

/** Preprocessor defines. */
export interface DefineDoc {
  /** E.g. "WITH_N5", "WITH_IPSEC", "WITH_RX". */
  name: string;
  /** What enabling it does. */
  summary: string;
  /** The EasyIMS site setting that turns it on, if any. */
  setting?: string;
}
