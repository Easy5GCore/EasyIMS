// Tokenizer for the Kamailio cfg language. Pseudo-variables with
// transformations ($(ru{re.subst,/a/b/g})) are single tokens, so braces and
// slashes inside them never confuse the parser. Never throws.

export type TokType = "id" | "num" | "str" | "pv" | "op" | "eof";

export interface Comment {
  text: string;
  line: number;
  endLine: number;
  block: boolean;
}

export interface Token {
  type: TokType;
  /** For strings: the unquoted value; otherwise the source text. */
  v: string;
  /** Source offsets [s, e). */
  s: number;
  e: number;
  line: number;
  endLine: number;
  /** Comments between the previous token and this one. */
  cmt?: Comment[];
}

const OPS = [
  "==", "!=", "=~", "!~", "<=", ">=", "&&", "||", "+=", ":=", "++", "--",
  "=", "<", ">", "!", "(", ")", "{", "}", "[", "]", ";", ",", "+", "-", "*", "/", "%", "|", "&", "^", "~", ":", ".", "@", "?",
];

const isIdStart = (c: string) => /[A-Za-z_]/.test(c);
const isId = (c: string) => /[A-Za-z0-9_]/.test(c);

export function tokenize(src: string): Token[] {
  const toks: Token[] = [];
  let i = 0;
  let line = 1;
  const n = src.length;
  let pending: Comment[] = [];

  const push = (type: TokType, v: string, s: number, e: number, startLine: number) => {
    toks.push({ type, v, s, e, line: startLine, endLine: line, cmt: pending.length ? pending : undefined });
    pending = [];
  };
  // Skip a balanced (...) or [...] group starting at j (src[j] is the opener); returns the index after the closer.
  const balanced = (j: number, open: string, close: string) => {
    let depth = 0;
    let quote = "";
    for (; j < n; j++) {
      const c = src[j];
      if (c === "\n") line++;
      if (quote) {
        if (c === "\\") j++;
        else if (c === quote) quote = "";
        continue;
      }
      if (c === "\\") {
        j++;
        continue;
      }
      if (c === '"') quote = c;
      else if (c === open) depth++;
      else if (c === close) {
        depth--;
        if (depth === 0) return j + 1;
      }
    }
    return n;
  };

  while (i < n) {
    const c = src[i];
    if (c === "\n") {
      line++;
      i++;
      continue;
    }
    if (c === " " || c === "\t" || c === "\r" || c === "\f" || c === "\v") {
      i++;
      continue;
    }
    // Line comments: # and //
    if (c === "#" || (c === "/" && src[i + 1] === "/")) {
      let j = src.indexOf("\n", i);
      if (j < 0) j = n;
      pending.push({ text: src.slice(i, j), line, endLine: line, block: false });
      i = j;
      continue;
    }
    if (c === "/" && src[i + 1] === "*") {
      const start = line;
      let j = src.indexOf("*/", i + 2);
      j = j < 0 ? n : j + 2;
      const text = src.slice(i, j);
      for (const ch of text) if (ch === "\n") line++;
      pending.push({ text, line: start, endLine: line, block: true });
      i = j;
      continue;
    }
    const startLine = line;
    if (c === '"' || c === "'") {
      let j = i + 1;
      let v = "";
      while (j < n && src[j] !== c) {
        if (src[j] === "\\" && j + 1 < n) {
          v += src[j] + src[j + 1];
          if (src[j + 1] === "\n") line++;
          j += 2;
          continue;
        }
        if (src[j] === "\n") line++;
        v += src[j];
        j++;
      }
      j = Math.min(n, j + 1);
      push("str", v, i, j, startLine);
      i = j;
      continue;
    }
    if (c === "$") {
      let j = i + 1;
      if (src[j] === "(") {
        j = balanced(j, "(", ")");
      } else if (j < n && isIdStart(src[j])) {
        while (j < n && isId(src[j])) j++;
        if (src[j] === "(") j = balanced(j, "(", ")");
        if (src[j] === "[") j = balanced(j, "[", "]");
      } else if (src[j] === "?" || src[j] === "$") {
        j++;
      } else {
        push("op", "$", i, i + 1, startLine);
        i++;
        continue;
      }
      push("pv", src.slice(i, j), i, j, startLine);
      i = j;
      continue;
    }
    if (/[0-9]/.test(c)) {
      let j = i + 1;
      while (j < n && /[0-9A-Za-z_.]/.test(src[j])) j++;
      push("num", src.slice(i, j), i, j, startLine);
      i = j;
      continue;
    }
    if (isIdStart(c)) {
      let j = i + 1;
      while (j < n && isId(src[j])) j++;
      push("id", src.slice(i, j), i, j, startLine);
      i = j;
      continue;
    }
    const op = OPS.find((o) => src.startsWith(o, i)) ?? c;
    push("op", op, i, i + op.length, startLine);
    i += op.length;
  }
  toks.push({ type: "eof", v: "", s: n, e: n, line, endLine: line, cmt: pending.length ? pending : undefined });
  return toks;
}

/** cleanComment strips comment markers and banner decoration; drops commented-out code. */
export function cleanComment(cs: Comment[]): string | undefined {
  const out: string[] = [];
  for (const c of cs) {
    const lines = c.text.split("\n");
    for (let l of lines) {
      l = l.trim();
      if (c.block) l = l.replace(/^\/\*+/, "").replace(/\*+\/$/, "").replace(/^\*+\s?/, "");
      else l = l.replace(/^(#+|\/\/+)\s?/, "");
      l = l.trim();
      if (!l) continue;
      if (/^[#=*\-_~+ ]+$/.test(l)) continue; // banner rules
      if (l.startsWith("!")) continue; // ##!define / ##!ifdef: commented directives
      if (/^(\$[\w(). :=>-]+\s*=|[a-z_]\w*\(.*\)\s*;?\s*\{?$|[}{]\s*$|.*;\s*$)/.test(l) && !/[.!?:]$/.test(l.replace(/;$/, ""))) continue; // code
      out.push(l.replace(/\s*#+$/, ""));
    }
  }
  const s = out.join("\n").trim();
  return s || undefined;
}
