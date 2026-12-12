// A tolerant parser for Kamailio routing scripts. It reads route blocks and
// their statements (if/else, switch, while, calls, assignments, jumps) and
// never throws: anything it can't read becomes an "unparsed" statement.

import type { Expr, ModParam, RouteBlock, RouteKind, Stmt, SwitchCase } from "./ast.ts";
import { routeId } from "./ast.ts";
import { cleanComment, tokenize, type Comment, type Token } from "./lexer.ts";

const ROUTE_KW: Record<string, RouteKind> = {
  route: "route",
  request_route: "request_route",
  failure_route: "failure_route",
  onreply_route: "onreply_route",
  reply_route: "reply_route",
  branch_route: "branch_route",
  event_route: "event_route",
  onsend_route: "route",
  branch_failure_route: "failure_route",
};

const BIN_PREC: Record<string, number> = {
  "||": 1,
  "&&": 2,
  "==": 3,
  "!=": 3,
  "=~": 3,
  "!~": 3,
  "<": 3,
  ">": 3,
  "<=": 3,
  ">=": 3,
  "|": 4,
  "&": 4,
  "^": 4,
  "+": 5,
  "-": 5,
  "*": 6,
  "/": 6,
  "%": 6,
};

const JUMPS = new Set(["exit", "drop", "break", "return"]);

export interface ParseOptions {
  file: string;
  /** Shared counter so statement ids are unique across files. */
  ids: { next: number };
  /** Per-line #!ifdef guards (1-based index - 1). */
  guards?: (string[] | undefined)[];
  inactive?: boolean;
}

export interface ParsedFile {
  routes: RouteBlock[];
  modparams: ModParam[];
  /** Statements at the top level of the text (used for inactive regions inside routes). */
  stmts: Stmt[];
  /** The token stream didn't close cleanly (unbalanced braces). */
  partial: boolean;
}

export class Parser {
  private toks: Token[];
  private p = 0;
  private text: string;
  private o: ParseOptions;
  partial = false;

  constructor(text: string, o: ParseOptions) {
    this.text = text;
    this.toks = tokenize(text);
    this.o = o;
  }

  private peek(k = 0): Token {
    return this.toks[Math.min(this.p + k, this.toks.length - 1)];
  }
  private next(): Token {
    const t = this.peek();
    if (this.p < this.toks.length - 1) this.p++;
    return t;
  }
  private at(v: string, k = 0) {
    const t = this.peek(k);
    return t.type !== "str" && t.type !== "eof" && t.v === v;
  }
  private accept(v: string) {
    if (this.at(v)) {
      this.next();
      return true;
    }
    return false;
  }
  private eof() {
    return this.peek().type === "eof";
  }
  private prev(): Token {
    return this.toks[Math.max(0, this.p - 1)];
  }
  private slice(a: Token, b: Token) {
    return this.text.slice(a.s, Math.max(a.s, b.e));
  }

  private commentAbove(t: Token): string | undefined {
    if (!t.cmt?.length) return undefined;
    const prevLine = this.p > 0 ? this.toks[this.p - 1].endLine : 0;
    const group: Comment[] = [];
    let expect = t.line;
    for (let i = t.cmt.length - 1; i >= 0; i--) {
      const c = t.cmt[i];
      if (c.line === prevLine && this.p > 0) break; // trailing comment of the previous statement
      if (c.endLine < expect - 2) break;
      group.unshift(c);
      expect = c.line;
    }
    return cleanComment(group);
  }
  private noteAfter(endTok: Token): string | undefined {
    const nt = this.peek();
    const same = nt.cmt?.filter((c) => c.line === endTok.endLine && !c.block);
    return same?.length ? cleanComment(same) : undefined;
  }

  private base(start: Token, end: Token, comment?: string) {
    const g = this.o.guards?.[start.line - 1];
    return {
      id: this.o.ids.next++,
      file: this.o.file,
      line: start.line,
      endLine: end.endLine,
      src: this.slice(start, end),
      comment,
      guards: g?.length ? g : undefined,
      inactive: this.o.inactive || undefined,
    };
  }

  /** parseFile reads the top level: route blocks and modparam() calls. */
  parseFile(): ParsedFile {
    const routes: RouteBlock[] = [];
    const modparams: ModParam[] = [];
    while (!this.eof()) {
      const t = this.peek();
      if (t.type === "id" && ROUTE_KW[t.v] && (this.at("[", 1) || this.at("{", 1))) {
        const r = this.parseRoute();
        if (r) routes.push(r);
        continue;
      }
      if (t.type === "id" && t.v === "modparam" && this.at("(", 1)) {
        this.next();
        const args = this.parseArgs();
        const vals = args.exprs.map((e) => (e.t === "str" || e.t === "num" || e.t === "id" ? e.v : ""));
        if (vals.length >= 3) modparams.push({ file: this.o.file, line: t.line, module: vals[0], param: vals[1], value: vals[2], inactive: this.o.inactive || undefined });
        continue;
      }
      this.next();
    }
    return { routes, modparams, stmts: [], partial: this.partial };
  }

  /** parseStatements reads a free-standing statement list (an inactive #!ifdef branch). */
  parseStatements(): ParsedFile {
    const stmts: Stmt[] = [];
    while (!this.eof()) {
      const before = this.p;
      if (this.at("}")) {
        this.partial = true;
        this.next();
        continue;
      }
      if (this.at("case") || this.at("default")) {
        this.partial = true;
        this.next();
        this.accept(":");
        continue;
      }
      const t = this.peek();
      if (t.type === "id" && ROUTE_KW[t.v] && (this.at("[", 1) || this.at("{", 1))) {
        // Whole route blocks inside a statement region: treat as top level.
        this.p = before;
        const r = this.parseFile();
        return { ...r, stmts, partial: this.partial || r.partial };
      }
      const s = this.parseStmt();
      if (s) stmts.push(s);
      if (this.p === before) this.next();
    }
    return { routes: [], modparams: [], stmts, partial: this.partial };
  }

  private parseRoute(): RouteBlock | undefined {
    const start = this.peek();
    const comment = this.commentAbove(start);
    const kw = this.next().v;
    let kind = ROUTE_KW[kw];
    let name = "";
    if (this.accept("[")) {
      const a = this.peek();
      let depth = 0;
      while (!this.eof() && !(this.at("]") && depth === 0)) {
        if (this.at("[")) depth++;
        if (this.at("]")) depth--;
        this.next();
      }
      const b = this.peek();
      name = this.text.slice(a.s, b.s).trim().replace(/^["']|["']$/g, "");
      this.accept("]");
    }
    if (kw === "route" && !name) kind = "request_route";
    if (kw === "onsend_route") name = name || "onsend";
    const header = this.slice(start, this.prev());
    if (!this.accept("{")) {
      return undefined;
    }
    const body = this.parseList();
    const end = this.peek();
    if (!this.accept("}")) this.partial = true;
    const g = this.o.guards?.[start.line - 1];
    return {
      id: routeId(kind, name),
      kind,
      name,
      file: this.o.file,
      line: start.line,
      endLine: end.endLine,
      header,
      comment,
      body,
      inactive: this.o.inactive || undefined,
      guards: g?.length ? g : undefined,
    };
  }

  private parseList(): Stmt[] {
    const out: Stmt[] = [];
    while (!this.eof() && !this.at("}") && !this.at("case") && !this.at("default")) {
      const before = this.p;
      const s = this.parseStmt();
      if (s) out.push(s);
      if (this.p === before) this.next();
    }
    return out;
  }

  private parseBody(): { body: Stmt[]; end: Token } {
    if (this.at("{")) {
      this.next();
      const body = this.parseList();
      const end = this.peek();
      if (!this.accept("}")) this.partial = true;
      return { body, end };
    }
    const s = this.parseStmt();
    return { body: s ? [s] : [], end: this.prev() };
  }

  private parseStmt(): Stmt | undefined {
    const start = this.peek();
    const comment = this.commentAbove(start);
    if (this.accept(";")) return undefined;
    if (start.type === "op" && start.v === "{") {
      this.next();
      const body = this.parseList();
      const end = this.peek();
      if (!this.accept("}")) this.partial = true;
      return { ...this.base(start, end, comment), k: "block", body };
    }
    if (start.type === "id") {
      const v = start.v;
      if (v === "if") {
        this.next();
        const c = this.parseParen();
        const hdrEnd = this.prev();
        const then = this.parseBody();
        let els: Stmt[] | undefined;
        let elseLine: number | undefined;
        let end = then.end;
        if (this.at("else")) {
          elseLine = this.peek().line;
          this.next();
          if (this.at("if")) {
            const s = this.parseStmt();
            els = s ? [s] : [];
            end = this.prev();
          } else {
            const e = this.parseBody();
            els = e.body;
            end = e.end;
          }
        }
        const b = this.base(start, end, comment);
        return { ...b, src: this.slice(start, hdrEnd), note: this.noteAfterLine(hdrEnd), k: "if", cond: c.expr, condSrc: c.src, then: then.body, else: els, elseLine };
      }
      if (v === "while") {
        this.next();
        const c = this.parseParen();
        const hdrEnd = this.prev();
        const b = this.parseBody();
        return { ...this.base(start, b.end, comment), src: this.slice(start, hdrEnd), k: "while", cond: c.expr, condSrc: c.src, body: b.body };
      }
      if (v === "switch") {
        this.next();
        const c = this.parseParen();
        const hdrEnd = this.prev();
        const cases: SwitchCase[] = [];
        if (this.accept("{")) {
          while (!this.eof() && !this.at("}")) {
            const ct = this.peek();
            if (this.accept("case")) {
              const a = this.peek();
              while (!this.eof() && !this.at(":") && !this.at(";") && !this.at("}")) this.next();
              const value = this.text.slice(a.s, this.peek().s).trim();
              this.accept(":");
              cases.push({ value: value.replace(/^"(.*)"$/, "$1"), line: ct.line, body: this.parseList() });
            } else if (this.accept("default")) {
              this.accept(":");
              cases.push({ isDefault: true, line: ct.line, body: this.parseList() });
            } else {
              const before = this.p;
              const s = this.parseStmt();
              if (s) {
                if (!cases.length) cases.push({ line: ct.line, body: [] });
                cases[cases.length - 1].body.push(s);
              }
              if (this.p === before) this.next();
            }
          }
        }
        const end = this.peek();
        if (!this.accept("}")) this.partial = true;
        return { ...this.base(start, end, comment), src: this.slice(start, hdrEnd), k: "switch", expr: c.expr, exprSrc: c.src, cases };
      }
      if (JUMPS.has(v)) {
        this.next();
        let value: Expr | undefined;
        if (this.at("(")) value = this.parseParen().expr;
        else if (!this.at(";") && !this.at("}") && v === "return") value = this.parseExpr();
        const end = this.at(";") ? this.next() : this.prev();
        return { ...this.base(start, end, comment), note: this.noteAfter(end), k: v as "exit" | "drop" | "break" | "return", value };
      }
      if (v === "route" && this.at("(", 1)) {
        this.next();
        const a = this.parseArgs();
        const end = this.at(";") ? this.next() : this.prev();
        const e = a.exprs[0];
        const target = e && (e.t === "id" || e.t === "str") ? e.v : a.raw[0] ?? "";
        return { ...this.base(start, end, comment), note: this.noteAfter(end), k: "route", target, dynamic: !e || (e.t !== "id" && e.t !== "str") || undefined };
      }
      if (this.at("(", 1)) {
        this.next();
        const a = this.parseArgs();
        if (this.at(";") || this.at("}") || this.peek().line > this.prev().line || this.eof()) {
          const end = this.at(";") ? this.next() : this.prev();
          return { ...this.base(start, end, comment), note: this.noteAfter(end), k: "call", name: v, args: a.exprs, argsRaw: a.raw };
        }
      } else if (this.at(";", 1)) {
        this.next();
        const end = this.next();
        return { ...this.base(start, end, comment), note: this.noteAfter(end), k: "call", name: v, args: [], argsRaw: [] };
      }
    }
    if (start.type === "pv") {
      const op = this.peek(1);
      if (op.type === "op" && ["=", ":=", "+=", "++", "--"].includes(op.v)) {
        this.next();
        this.next();
        const a = this.peek();
        const rhs: Expr = op.v === "++" || op.v === "--" ? { t: "num", v: "1" } : this.parseExpr();
        const rhsSrc = op.v === "++" || op.v === "--" ? "" : this.slice(a, this.prev());
        const end = this.at(";") ? this.next() : this.prev();
        return { ...this.base(start, end, comment), note: this.noteAfter(end), k: "assign", lhs: start.v, op: op.v, rhs, rhsSrc };
      }
    }
    return this.recover(start, comment);
  }

  private noteAfterLine(t: Token): string | undefined {
    const nt = this.peek();
    const same = nt.cmt?.filter((c) => c.line === t.endLine && !c.block);
    return same?.length ? cleanComment(same) : undefined;
  }

  /** recover skips to the end of the statement and returns it as unparsed. */
  private recover(start: Token, comment?: string): Stmt {
    this.p = this.toks.indexOf(start);
    let depth = 0;
    let end = start;
    while (!this.eof()) {
      const t = this.peek();
      if (t.type === "op") {
        if (t.v === "(" || t.v === "[" || t.v === "{") depth++;
        if (t.v === ")" || t.v === "]") depth = Math.max(0, depth - 1);
        if (t.v === "}") {
          if (depth === 0) break;
          depth--;
          end = this.next();
          if (depth === 0) break;
          continue;
        }
        if (t.v === ";" && depth === 0) {
          end = this.next();
          break;
        }
      }
      end = this.next();
    }
    return { ...this.base(start, end, comment), k: "unparsed" };
  }

  private parseParen(): { expr: Expr; src: string } {
    if (!this.accept("(")) {
      const e = this.parseExpr();
      return { expr: e, src: "" };
    }
    const a = this.peek();
    const expr = this.parseExpr();
    if (!this.at(")")) {
      // Skip to the matching parenthesis.
      let depth = 0;
      while (!this.eof()) {
        if (this.at("(")) depth++;
        if (this.at(")")) {
          if (depth === 0) break;
          depth--;
        }
        this.next();
      }
    }
    const src = this.text.slice(a.s, this.peek().s).trim();
    this.accept(")");
    return { expr: this.p > 0 && src && expr.t === "raw" ? { t: "raw", v: src } : expr, src };
  }

  private parseArgs(): { exprs: Expr[]; raw: string[] } {
    const exprs: Expr[] = [];
    const raw: string[] = [];
    if (!this.accept("(")) return { exprs, raw };
    while (!this.eof() && !this.at(")")) {
      const a = this.peek();
      const e = this.parseExpr();
      exprs.push(e);
      raw.push(this.text.slice(a.s, this.prev().e).trim());
      if (this.accept(",")) continue;
      if (!this.at(")")) {
        // Unexpected token inside the argument list: skip to the closer.
        let depth = 0;
        while (!this.eof()) {
          if (this.at("(")) depth++;
          if (this.at(")")) {
            if (depth === 0) break;
            depth--;
          }
          if (this.at(";") || this.at("{") || this.at("}")) break;
          this.next();
        }
        break;
      }
    }
    this.accept(")");
    return { exprs, raw };
  }

  parseExpr(min = 1): Expr {
    let left = this.parseUnary();
    for (;;) {
      const t = this.peek();
      if (t.type !== "op" && !(t.type === "id" && (t.v === "eq" || t.v === "ne"))) break;
      const prec = BIN_PREC[t.v] ?? (t.v === "eq" || t.v === "ne" ? 3 : undefined);
      if (prec === undefined || prec < min) break;
      this.next();
      const right = this.parseExpr(prec + 1);
      left = { t: "bin", op: t.v === "eq" ? "==" : t.v === "ne" ? "!=" : t.v, l: left, r: right };
    }
    return left;
  }

  private parseUnary(): Expr {
    const t = this.peek();
    if (t.type === "op" && (t.v === "!" || t.v === "-" || t.v === "~")) {
      this.next();
      return { t: "un", op: t.v, e: this.parseUnary() };
    }
    if (t.type === "id" && t.v === "defined" && this.peek(1).type !== "op") {
      this.next();
      return { t: "un", op: "defined", e: this.parseUnary() };
    }
    return this.parsePrimary();
  }

  private parsePrimary(): Expr {
    const t = this.peek();
    if (t.type === "op" && t.v === "(") {
      this.next();
      const e = this.parseExpr();
      this.accept(")");
      return { t: "paren", e };
    }
    if (t.type === "num" || t.type === "str" || t.type === "pv") {
      this.next();
      return { t: t.type, v: t.v };
    }
    if (t.type === "id") {
      this.next();
      if (this.at("(")) {
        const a = this.parseArgs();
        return { t: "call", name: t.v, args: a.exprs };
      }
      return { t: "id", v: t.v };
    }
    if (t.type === "eof" || (t.type === "op" && [")", ";", "{", "}", ","].includes(t.v))) return { t: "raw", v: "" };
    this.next();
    return { t: "raw", v: t.v };
  }
}

/** exprText renders an expression back to compact source form. */
export function exprText(e: Expr): string {
  switch (e.t) {
    case "num":
    case "pv":
    case "id":
    case "raw":
      return e.v;
    case "str":
      return JSON.stringify(e.v).replace(/\\\\/g, "\\");
    case "call":
      return `${e.name}(${e.args.map(exprText).join(", ")})`;
    case "un":
      return e.op === "defined" ? `defined ${exprText(e.e)}` : `${e.op}${exprText(e.e)}`;
    case "bin":
      return `${exprText(e.l)} ${e.op} ${exprText(e.r)}`;
    case "paren":
      return `(${exprText(e.e)})`;
  }
}
