// Routing-flow explanations: the shared knowledge-base format.
// The UI owns this file and index.ts; every other file in kb/ is content
// (plain data typed with these interfaces).

export type Component = "pcscf" | "icscf" | "scscf";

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
  params?: { name: string; doc: string }[];
  /** Return-code semantics, e.g. "1 found, -1 not found; false stops the if". */
  returns?: string;
  /** The IMS / 3GPP meaning, when relevant. */
  ims?: string;
  /** Common mistakes or gotchas. */
  pitfalls?: string;
  /** The upstream module doc anchor. Shown as a link only; never fetched. */
  docUrl?: string;
  /** A per-component meaning when the same name means different things. */
  overloads?: Record<string, string>; // keyed by "pcscf" | "icscf" | "scscf"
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
