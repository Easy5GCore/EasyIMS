// Kamailio routing-script AST (the subset EasyIMS's CSCF scripts use).
// Every node carries its file and 1-based line numbers. The parser never
// throws: anything it can't read becomes an "unparsed" node with its raw text.

import type { RouteKind } from "./kb/types.ts";

export type { RouteKind };

export type Expr =
  | { t: "num"; v: string }
  | { t: "str"; v: string }
  | { t: "pv"; v: string }
  | { t: "id"; v: string }
  | { t: "call"; name: string; args: Expr[] }
  | { t: "un"; op: string; e: Expr }
  | { t: "bin"; op: string; l: Expr; r: Expr }
  | { t: "paren"; e: Expr }
  | { t: "raw"; v: string };

export interface StmtBase {
  /** Unique within one analysis; used to map statements to graph nodes. */
  id: number;
  file: string;
  line: number;
  endLine: number;
  /** The exact source text of the statement (for if/switch/while: the header only). */
  src: string;
  /** The comment directly above the statement, decoration stripped. */
  comment?: string;
  /** A comment on the same line, after the statement. */
  note?: string;
  /** The #!ifdef conditions this statement sits inside (active ones), e.g. ["WITH_IPSEC"]. */
  guards?: string[];
  /** Set on statements inside an inactive #!ifdef branch. */
  inactive?: boolean;
}

export interface CallStmt extends StmtBase {
  k: "call";
  name: string;
  args: Expr[];
  argsRaw: string[];
}
export interface RouteCallStmt extends StmtBase {
  k: "route";
  target: string;
  /** route($var(x)): the target is computed at run time. */
  dynamic?: boolean;
}
export interface AssignStmt extends StmtBase {
  k: "assign";
  lhs: string;
  op: string;
  rhs: Expr;
  rhsSrc: string;
}
export interface IfStmt extends StmtBase {
  k: "if";
  cond: Expr;
  condSrc: string;
  then: Stmt[];
  else?: Stmt[];
  elseLine?: number;
}
export interface SwitchCase {
  /** Empty for "default". Consecutive empty cases are kept separate here. */
  value?: string;
  isDefault?: boolean;
  line: number;
  body: Stmt[];
}
export interface SwitchStmt extends StmtBase {
  k: "switch";
  expr: Expr;
  exprSrc: string;
  cases: SwitchCase[];
}
export interface WhileStmt extends StmtBase {
  k: "while";
  cond: Expr;
  condSrc: string;
  body: Stmt[];
}
export interface JumpStmt extends StmtBase {
  k: "exit" | "drop" | "break" | "return";
  value?: Expr;
}
export interface BlockStmt extends StmtBase {
  k: "block";
  body: Stmt[];
}
/** An inactive #!ifdef/#!ifndef/#!else branch, kept for display. */
export interface InactiveStmt extends StmtBase {
  k: "inactive";
  /** Human label of the condition, e.g. "WITH_N5" or "not WITH_RX". */
  guard: string;
  /** The directive line that opened the branch. */
  directive: string;
  body: Stmt[];
  /** True when the branch text isn't a whole set of statements on its own. */
  partial?: boolean;
}
export interface UnparsedStmt extends StmtBase {
  k: "unparsed";
}

export type Stmt =
  | CallStmt
  | RouteCallStmt
  | AssignStmt
  | IfStmt
  | SwitchStmt
  | WhileStmt
  | JumpStmt
  | BlockStmt
  | InactiveStmt
  | UnparsedStmt;

export interface RouteBlock {
  /** `${kind}:${name}`, e.g. "route:MO", "request_route:". */
  id: string;
  kind: RouteKind;
  name: string;
  file: string;
  line: number;
  endLine: number;
  header: string;
  comment?: string;
  body: Stmt[];
  inactive?: boolean;
  guard?: string;
  guards?: string[];
}

/** A top-level modparam(...) call (used to find routes run by modules). */
export interface ModParam {
  file: string;
  line: number;
  module: string;
  param: string;
  value: string;
  inactive?: boolean;
}

export interface Span {
  file: string;
  line: number;
  endLine: number;
  text: string;
}

export function routeId(kind: RouteKind, name: string) {
  return `${kind}:${name}`;
}
