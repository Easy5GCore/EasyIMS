// Turns raw SIP text, SDP, and journald log lines into colored tokens.
// Every clickable token carries a thunk that builds its explanation from
// the knowledge base on demand, so tokenizing a thousand log lines stays
// cheap and only the clicked token is looked up.
import type { Explanation, ExplainContext, Kind, Node } from "./types.ts";
import {
  explain,
  explainParam,
  explainStatus,
  explainResult,
  lookup,
  lookupFirst,
  toExplanation,
} from "./engine.ts";
import {
  families,
  levelOf,
  levels,
  methodFamily,
  statusClass,
  statusClasses,
  tokenClass as tc,
  type Level,
} from "./colors.ts";

export interface Token {
  text: string;
  cls?: string;
  /** Builds the explanation on demand; the token is clickable when set. */
  ex?: () => Explanation;
}

export interface TLine {
  tokens: Token[];
  /** Whole-line explanation: clicking the line's free text, or Enter on it. */
  ex?: () => Explanation;
  cls?: string;
}

const tok = (text: string, cls?: string, ex?: () => Explanation): Token => ({
  text,
  cls,
  ex,
});

/** An explanation built from what the trace knows rather than the KB. */
export function adhoc(
  kind: Kind,
  title: string,
  text: string,
  raw: string,
  facts: Explanation["facts"] = [],
  extra: Partial<Explanation> = {},
): Explanation {
  return {
    known: true,
    kind,
    title,
    text,
    severity: "info",
    facts,
    raw,
    ...extra,
  };
}

/** A log-field entry by id ("level:ERROR"), with template values. */
export function field(
  id: string,
  raw: string,
  ctx: ExplainContext,
  extra: Record<string, string> = {},
  fallback?: string,
): Explanation {
  const m =
    lookup("log-field", id) ??
    (fallback ? lookup("log-field", fallback) : undefined);
  return toExplanation("log-field", raw, m, ctx, extra);
}

/* ------------------------------------------------------------------ */
/* Addresses and URIs                                                  */
/* ------------------------------------------------------------------ */

const homeDomain = /^ims\.mnc(\d{3})\.mcc(\d{3})\.3gppnetwork\.org$/i;
const fqdnRole: Record<string, string> = {
  pcscf: "the P-CSCF",
  icscf: "the I-CSCF",
  scscf: "the S-CSCF",
  hss: "the HSS",
  pcrf: "the PCRF",
  smsc: "the SMSC",
  "ims-agw": "the media gateway (rtpengine)",
};

export function explainAddr(addr: string, ctx: ExplainContext): Explanation {
  const who = ctx.who?.(addr);
  if (!who)
    return {
      known: false,
      kind: "log-field",
      title: addr,
      text: "This address is not one of the participants of this trace, and it does not match the IMS functions in the site settings.",
      severity: "muted",
      facts: [],
      raw: addr,
    };
  return adhoc("log-field", who, `${addr} is ${who} in this trace.`, addr);
}

function describeHost(
  host: string,
  port: string | undefined,
  ctx: ExplainContext,
) {
  const h = homeDomain.exec(host);
  if (h)
    return `the home network domain (MCC ${h[2]}, MNC ${h[1]}; TS 23.003 §13.2)`;
  const sub =
    /^([a-z-]+)\.(ims|epc)\.mnc\d{3}\.mcc\d{3}\.3gppnetwork\.org$/i.exec(host);
  if (sub && fqdnRole[sub[1].toLowerCase()])
    return `${fqdnRole[sub[1].toLowerCase()]} by its FQDN ${host}`;
  if (/^\d+\.\d+\.\d+\.\d+$|^\[/.test(host)) {
    const who = ctx.who?.(port ? `${host}:${port}` : host);
    return who ?? host;
  }
  return host;
}

export function explainUri(uri: string, ctx: ExplainContext): Explanation {
  const m = /^(?<scheme>sips?|tel|urn):(?<rest>.*)$/i.exec(uri.trim());
  if (!m?.groups) return explain("sip-header", uri, ctx);
  const scheme = m.groups.scheme.toLowerCase();
  const rest = m.groups.rest;
  if (scheme === "urn")
    return toExplanation(
      "feature-tag",
      uri,
      lookup("feature-tag", safeDecode(uri)),
      ctx,
    );
  const facts: Explanation["facts"] = [];
  const parts: string[] = [];
  if (scheme === "tel") {
    const num = rest.split(";")[0];
    parts.push(
      `A tel URI (RFC 3966): the telephone number ${num}${num.startsWith("+") ? " in global E.164 form" : ", a local number that needs a phone-context"}.`,
    );
    facts.push({ label: "Number", value: num });
  } else {
    const at =
      /^(?:(?<user>[^@;?]*)@)?(?<host>\[[^\]]+\]|[^:;?]+)(?::(?<port>\d+))?/.exec(
        rest,
      );
    const user = at?.groups?.user;
    const host = at?.groups?.host ?? "";
    const port = at?.groups?.port;
    const where = describeHost(host, port, ctx);
    if (user) {
      facts.push({ label: "User", value: user });
      if (/^\d{15}$/.test(user) && homeDomain.test(host))
        parts.push(
          `A ${scheme.toUpperCase()} URI for an IMSI-derived identity: user ${user} is the IMSI, as a UE without an ISIM builds its private and temporary public identity (TS 23.003 §13.3, §13.4B).`,
        );
      else if (/^\+?\d{6,15}$/.test(user))
        parts.push(
          `A ${scheme.toUpperCase()} URI for the telephone number ${user} at ${where}.`,
        );
      else {
        const u = lookupFirst("uri-param", [`user=${user}`, `${user}@`]);
        parts.push(
          u
            ? u.entry.text
            : `A ${scheme.toUpperCase()} URI for user "${user}" at ${where}.`,
        );
      }
    } else
      parts.push(
        `A ${scheme.toUpperCase()} URI that names ${where} itself, with no user part.`,
      );
    facts.push({ label: "Host", value: port ? `${host}:${port}` : host });
    if (where !== host) facts.push({ label: "Is", value: where });
  }
  return adhoc(
    "sip-header",
    `${scheme.toUpperCase()} URI`,
    parts.join(" "),
    uri,
    facts,
  );
}

/** Tokens for a URI: user part, host (who), and ;params. */
export function uriTokens(uri: string, ctx: ExplainContext): Token[] {
  const out: Token[] = [];
  const ex = () => explainUri(uri, ctx);
  const m = /^(?<scheme>sips?:|tel:|urn:)(?<rest>.*)$/i.exec(uri);
  if (!m?.groups) return [tok(uri, tc.uri, ex)];
  const scheme = m.groups.scheme;
  let rest = m.groups.rest;
  if (/^urn:/i.test(scheme)) return [tok(uri, tc.uri, ex)];
  let hdrs = "";
  const q = rest.indexOf("?");
  if (q >= 0) {
    hdrs = rest.slice(q);
    rest = rest.slice(0, q);
  }
  const [base, ...params] = rest.split(";");
  if (/^sips?:$/i.test(scheme)) {
    const at = base.lastIndexOf("@");
    const user = at >= 0 ? base.slice(0, at + 1) : "";
    const host = at >= 0 ? base.slice(at + 1) : base;
    out.push(tok(scheme + user, tc.uri, ex));
    out.push(tok(host, tc.addr, () => hostEx(host, ctx, ex)));
  } else out.push(tok(scheme + base, tc.uri, ex));
  for (const p of params) {
    const eq = p.indexOf("=");
    const name = eq >= 0 ? p.slice(0, eq) : p;
    const value = eq >= 0 ? p.slice(eq + 1) : undefined;
    out.push(tok(";", tc.punct));
    out.push(
      tok(p, tc.param, () =>
        explainParam("uri-param", name, value, undefined, ctx),
      ),
    );
  }
  if (hdrs) out.push(tok(hdrs, tc.param));
  return out;
}

function hostEx(
  host: string,
  ctx: ExplainContext,
  fallback: () => Explanation,
) {
  const ip = /^(\d+\.\d+\.\d+\.\d+|\[[^\]]+\])(?::\d+)?$/.test(host);
  if (ip) return explainAddr(host, ctx);
  return fallback();
}

/* ------------------------------------------------------------------ */
/* SIP headers                                                         */
/* ------------------------------------------------------------------ */

const compact: Record<string, string> = {
  v: "via",
  f: "from",
  t: "to",
  i: "call-id",
  m: "contact",
  l: "content-length",
  c: "content-type",
  k: "supported",
  s: "subject",
  e: "content-encoding",
  o: "event",
  r: "refer-to",
  b: "referred-by",
  x: "session-expires",
  u: "allow-events",
  a: "accept-contact",
  j: "reject-contact",
  d: "request-disposition",
};

export function canonicalHeader(name: string) {
  const n = name.trim().toLowerCase();
  return compact[n] ?? n;
}

/** Splits on sep outside quotes and angle brackets. */
function splitTop(s: string, sep: string): string[] {
  const out: string[] = [];
  let cur = "";
  let q = false;
  let a = 0;
  for (const ch of s) {
    if (ch === '"') q = !q;
    else if (!q && ch === "<") a++;
    else if (!q && ch === ">") a = Math.max(0, a - 1);
    if (ch === sep && !q && a === 0) {
      out.push(cur);
      cur = "";
    } else cur += ch;
  }
  out.push(cur);
  return out;
}

const featureNames = new Set([
  "audio",
  "video",
  "text",
  "application",
  "data",
  "control",
  "automata",
  "class",
  "duplex",
  "mobility",
  "description",
  "events",
  "priority",
  "methods",
  "extensions",
  "schemes",
  "actor",
  "isfocus",
]);

/** ;params after a header value or a name-addr. */
function paramTokens(
  params: string[],
  header: string,
  ctx: ExplainContext,
  sep = ";",
): Token[] {
  const out: Token[] = [];
  for (const raw of params) {
    const lead = raw.match(/^\s*/)?.[0] ?? "";
    const p = raw.slice(lead.length);
    if (!p) {
      out.push(tok(sep + lead, tc.punct));
      continue;
    }
    const eq = p.indexOf("=");
    const name = (eq >= 0 ? p.slice(0, eq) : p).trim();
    const value = eq >= 0 ? p.slice(eq + 1).trim() : undefined;
    const unq = value?.replace(/^"(.*)"$/, "$1");
    out.push(tok(sep + lead, tc.punct));
    const feature =
      name.startsWith("+") || featureNames.has(name.toLowerCase());
    const ex = () =>
      feature
        ? pick(
            explainParam("feature-tag", name, unq, header, ctx),
            explainParam("sip-param", name, unq, header, ctx),
          )
        : explainParam("sip-param", name, unq, header, ctx);
    if (value === undefined) {
      out.push(tok(name, tc.param, ex));
      continue;
    }
    out.push(tok(name, tc.param, ex));
    out.push(tok("=", tc.punct));
    const masked = /^"?\*{3,}/.test(value);
    const decoded = unq && /%3A/i.test(unq) ? safeDecode(unq) : unq;
    const vex =
      feature && decoded && /^(urn:|<?urn)/i.test(decoded.replace(/^<|>$/g, ""))
        ? () =>
            pick(
              toExplanation(
                "feature-tag",
                decoded,
                lookup("feature-tag", decoded.replace(/^<|>$/g, "")),
                ctx,
              ),
              ex(),
            )
        : ex;
    out.push(
      tok(
        value,
        masked ? tc.masked : value.startsWith('"') ? tc.quoted : tc.value,
        vex,
      ),
    );
  }
  return out;
}

function safeDecode(s: string) {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}

/** The first known explanation of several. */
function pick(...xs: Explanation[]): Explanation {
  return xs.find((x) => x.known) ?? xs[xs.length - 1];
}

/** name-addr / addr-spec lists: From, To, Contact, Route, Path, P-Asserted-Identity… */
function nameAddrTokens(
  value: string,
  header: string,
  ctx: ExplainContext,
): Token[] {
  const out: Token[] = [];
  splitTop(value, ",").forEach((el, i) => {
    if (i > 0) out.push(tok(",", tc.punct));
    const lt = el.indexOf("<");
    const gt = el.indexOf(">", lt);
    let params: string[];
    if (lt >= 0 && gt > lt) {
      const display = el.slice(0, lt);
      if (display)
        out.push(tok(display, display.trim() ? tc.quoted : undefined));
      out.push(tok("<", tc.punct));
      out.push(...uriTokens(el.slice(lt + 1, gt), ctx));
      out.push(tok(">", tc.punct));
      params = splitTop(el.slice(gt + 1), ";").slice(1);
    } else {
      const parts = splitTop(el, ";");
      const lead = parts[0].match(/^\s*/)?.[0] ?? "";
      if (lead) out.push(tok(lead));
      const main = parts[0].trim();
      if (main === "*") out.push(tok("*", tc.punct));
      else if (/^(sips?|tel|urn):/i.test(main))
        out.push(...uriTokens(main, ctx));
      else
        out.push(tok(main, tc.value, () => explain("sip-header", header, ctx)));
      params = parts.slice(1);
    }
    out.push(...paramTokens(params, header, ctx));
  });
  return out;
}

/** Comma lists of keywords (option tags, methods, feature URNs). */
function listTokens(
  value: string,
  kind: Kind,
  cls: (v: string) => string,
  ctx: ExplainContext,
): Token[] {
  const out: Token[] = [];
  value.split(",").forEach((raw, i) => {
    if (i > 0) out.push(tok(",", tc.punct));
    const lead = raw.match(/^\s*/)?.[0] ?? "";
    const v = raw.trim();
    if (lead) out.push(tok(lead));
    if (v) out.push(tok(v, cls(v), () => explain(kind, v, ctx)));
  });
  return out;
}

export function methodCls(method: string) {
  const f = families[methodFamily(method)];
  return `${f.text} ${f.weight}`;
}

export function statusCls(code: number) {
  return `${statusClasses[statusClass(code)].text} font-semibold`;
}

/** Tokens for one header's value. */
export function headerValueTokens(
  name: string,
  value: string,
  ctx: ExplainContext,
): Token[] {
  const h = canonicalHeader(name);
  const hex = () => explain("sip-header", name, ctx);
  switch (h) {
    case "call-id":
    case "in-reply-to":
      return [tok(value, tc.callid, hex)];
    case "cseq": {
      const m = /^(\s*\d+)(\s+)(\S+)(.*)$/.exec(value);
      if (!m) break;
      return [
        tok(m[1], tc.number, hex),
        tok(m[2]),
        tok(m[3], methodCls(m[3]), () => explain("sip-method", m[3], ctx)),
        tok(m[4]),
      ];
    }
    case "rack": {
      const m = /^(\s*\d+\s+\d+\s+)(\S+)(.*)$/.exec(value);
      if (!m) break;
      return [
        tok(m[1], tc.number, hex),
        tok(m[2], methodCls(m[2]), () => explain("sip-method", m[2], ctx)),
        tok(m[3]),
      ];
    }
    case "allow":
      return listTokens(value, "sip-method", methodCls, ctx);
    case "require":
    case "supported":
    case "proxy-require":
    case "unsupported":
      return listTokens(value, "option-tag", () => tc.value, ctx);
    case "p-preferred-service":
    case "p-asserted-service":
      return listTokens(value, "feature-tag", () => tc.uri, ctx);
    case "content-length":
    case "max-forwards":
    case "expires":
    case "min-expires":
    case "rseq":
    case "user-agent":
    case "server":
    case "date":
    case "subject":
    case "warning":
    case "content-type":
    case "p-visited-network-id":
    case "allow-events":
    case "accept":
      return [tok(value, tc.value, hex)];
    case "via":
      return splitTop(value, ",").flatMap((el, i) => {
        const out: Token[] = i > 0 ? [tok(",", tc.punct)] : [];
        const parts = splitTop(el, ";");
        const m = /^(\s*)(SIP\/2\.0\/\S+)(\s+)(\S+)(\s*)$/i.exec(parts[0]);
        if (m) {
          const sentBy = m[4];
          out.push(tok(m[1]), tok(m[2], tc.value, hex), tok(m[3]));
          out.push(
            tok(sentBy, tc.addr, () =>
              /^\d|\[/.test(sentBy)
                ? explainAddr(sentBy, ctx)
                : explainUri(`sip:${sentBy}`, ctx),
            ),
            tok(m[5]),
          );
        } else out.push(tok(parts[0], tc.value, hex));
        out.push(...paramTokens(parts.slice(1), h, ctx));
        return out;
      });
    case "www-authenticate":
    case "authorization":
    case "proxy-authenticate":
    case "proxy-authorization":
    case "authentication-info": {
      const m = /^(\s*)(Digest|Basic|Bearer)(\s+)/i.exec(value);
      const out: Token[] = [];
      let rest = value;
      if (m) {
        out.push(tok(m[1]), tok(m[2], tc.value, hex), tok(m[3]));
        rest = value.slice(m[0].length);
      }
      const ps = splitTop(rest, ",");
      out.push(...paramTokens(ps, h, ctx, ",").slice(1));
      return out;
    }
    case "security-client":
    case "security-server":
    case "security-verify":
      return splitTop(value, ",").flatMap((el, i) => {
        const out: Token[] = i > 0 ? [tok(",", tc.punct)] : [];
        const parts = el.split(";");
        const mech = parts[0].trim();
        const lead = parts[0].match(/^\s*/)?.[0] ?? "";
        if (lead) out.push(tok(lead));
        out.push(
          tok(mech, tc.value, () =>
            pick(explainParam("sip-param", mech, undefined, h, ctx), hex()),
          ),
        );
        out.push(...paramTokens(parts.slice(1), h, ctx));
        return out;
      });
    case "p-charging-vector":
    case "p-charging-function-addresses": {
      const ps = splitTop(value, ";");
      return paramTokens(ps, h, ctx).slice(1);
    }
    case "p-access-network-info": {
      const parts = splitTop(value, ";");
      const at = parts[0].trim();
      return [
        tok(at, tc.value, () =>
          pick(explainParam("sip-param", at, undefined, h, ctx), hex()),
        ),
        ...paramTokens(parts.slice(1), h, ctx),
      ];
    }
    case "event":
    case "subscription-state":
    case "session-expires":
    case "min-se":
    case "content-disposition":
    case "reason":
    case "privacy":
    case "p-early-media":
    case "retry-after":
    case "request-disposition": {
      // The first token (event package, protocol, privacy value) has its
      // own entry scoped to the header; otherwise explain the header.
      const parts = splitTop(value, ";");
      const first = parts[0].trim();
      return [
        tok(parts[0], tc.value, () =>
          pick(explainParam("sip-param", first, undefined, h, ctx), hex()),
        ),
        ...paramTokens(parts.slice(1), h, ctx),
      ];
    }
  }
  return nameAddrTokens(value, h, ctx);
}

/** One "Name: value" header line. */
export function headerLine(
  name: string,
  sep: string,
  value: string,
  ctx: ExplainContext,
): TLine {
  const ex = () => explain("sip-header", name, ctx);
  return {
    tokens: [
      tok(name, tc.header, ex),
      tok(sep, tc.punct),
      ...headerValueTokens(name, value, ctx),
    ],
    ex,
  };
}

/* ------------------------------------------------------------------ */
/* SDP                                                                 */
/* ------------------------------------------------------------------ */

export function sdpLine(line: string, ctx: ExplainContext): TLine {
  const ex = () => explain("sdp-line", line, ctx);
  const m = /^([a-z])=(.*)$/.exec(line);
  if (!m) return { tokens: [tok(line, undefined, ex)], ex };
  const t = m[1];
  const rest = m[2];
  const toks: Token[] = [tok(`${t}=`, tc.sdp, ex)];
  // Addresses in c= and o= lines get their own who-token.
  const addr = /^(.*\bIN IP[46] )(\S+)(.*)$/.exec(rest);
  if ((t === "c" || t === "o") && addr) {
    toks.push(
      tok(addr[1], tc.value, ex),
      tok(addr[2], tc.addr, () => explainAddr(addr[2], ctx)),
      tok(addr[3], tc.value, ex),
    );
  } else toks.push(tok(rest, t === "a" ? tc.value : tc.value, ex));
  return { tokens: toks, ex };
}

/* ------------------------------------------------------------------ */
/* Whole SIP message                                                   */
/* ------------------------------------------------------------------ */

const headerRe = /^([A-Za-z0-9!%*_.+`'~-]+)(\s*:\s?)(.*)$/;

export function tokenizeSip(raw: string, ctx: ExplainContext): TLine[] {
  const lines = maskSecrets(raw).replace(/\r/g, "").split("\n");
  const out: TLine[] = [];
  let body = false;
  let last = "";
  lines.forEach((line, i) => {
    if (i === 0) {
      out.push(startLine(line, ctx));
      return;
    }
    if (!body) {
      if (line === "") {
        body = true;
        out.push({ tokens: [] });
        return;
      }
      if (/^[ \t]/.test(line) && last) {
        out.push({ tokens: headerValueTokens(last, line, ctx) });
        return;
      }
      const h = headerRe.exec(line);
      if (h) {
        last = h[1];
        out.push(headerLine(h[1], h[2], h[3], ctx));
        return;
      }
      out.push({ tokens: [tok(line)] });
      return;
    }
    if (/^[a-z]=/.test(line)) out.push(sdpLine(line, ctx));
    else out.push({ tokens: [tok(line)] });
  });
  return out;
}

/**
 * An N5 record as the P-CSCF reported it: "POST <url> HTTP/2" or
 * "HTTP/2 <status>", headers, then the JSON body. The request line,
 * status, headers and JSON keys explain themselves from the N5 KB.
 */
export function tokenizeN5(raw: string, ctx: ExplainContext): TLine[] {
  const lines = maskSecrets(raw).replace(/\r/g, "").split("\n");
  let body = false;
  return lines.map((line, i): TLine => {
    if (i === 0) {
      const ans = /^(HTTP\/2)(\s+)(\d+)$/.exec(line);
      if (ans) {
        const ex = () => explain("n5", `status ${ans[3]}`, ctx);
        const cls = statusCls(Number(ans[3]));
        return {
          tokens: [tok(ans[1], tc.punct), tok(ans[2]), tok(ans[3], cls, ex)],
          ex,
        };
      }
      const req = /^([A-Z]+)(\s+)(\S+)(\s+)(HTTP\/2)$/.exec(line);
      if (req) {
        const ex = () => explain("n5", `${req[1]} ${req[3]}`, ctx);
        return {
          tokens: [
            tok(req[1], "text-info font-semibold", ex),
            tok(req[2]),
            tok(req[3], tc.uri, ex),
            tok(req[4]),
            tok(req[5], tc.punct),
          ],
          ex,
        };
      }
      return { tokens: [tok(line)] };
    }
    if (!body) {
      if (line === "") {
        body = true;
        return { tokens: [] };
      }
      const h = headerRe.exec(line);
      if (!h) return { tokens: [tok(line)] };
      const ex = () => explain("n5", `header ${h[1].toLowerCase()}`, ctx);
      return {
        tokens: [
          tok(h[1], tc.header, ex),
          tok(h[2], tc.punct),
          tok(h[3], tc.value),
        ],
        ex,
      };
    }
    const k = /^(\s*)"([^"]+)"(\s*:\s*)(.*)$/.exec(line);
    if (!k) return { tokens: [tok(line, tc.value)] };
    const ex = () => explain("n5", `key ${k[2]}`, ctx);
    return {
      tokens: [
        tok(k[1]),
        tok(`"${k[2]}"`, tc.header, ex),
        tok(k[3], tc.punct),
        tok(k[4], /^"/.test(k[4]) ? tc.quoted : tc.value),
      ],
      ex,
    };
  });
}

export function startLine(line: string, ctx: ExplainContext): TLine {
  const res = /^(SIP\/2\.0)(\s+)(\d{3})(\s*)(.*)$/.exec(line);
  if (res) {
    const code = Number(res[3]);
    const ex = () => explainStatus(code, res[5], ctx);
    return {
      tokens: [
        tok(res[1], tc.punct),
        tok(res[2]),
        tok(res[3], statusCls(code), ex),
        tok(res[4]),
        tok(res[5], statusCls(code), ex),
      ],
      ex,
    };
  }
  const req = /^([A-Z]+)(\s+)(\S+)(\s+)(SIP\/2\.0)$/.exec(line);
  if (req) {
    const ex = () => explain("sip-method", req[1], ctx);
    return {
      tokens: [
        tok(req[1], methodCls(req[1]), ex),
        tok(req[2]),
        ...uriTokens(req[3], ctx),
        tok(req[4]),
        tok(req[5], tc.punct),
      ],
      ex,
    };
  }
  return { tokens: [tok(line)] };
}

/* ------------------------------------------------------------------ */
/* Logs                                                                */
/* ------------------------------------------------------------------ */

export interface LogInput {
  ts: string;
  unit: string;
  message: string;
  priority: number;
  match?: boolean;
}

export function nodeOfUnit(unit: string): Node | undefined {
  const m = /kamailio-(pcscf|icscf|scscf)/.exec(unit);
  return m ? (m[1] as Node) : undefined;
}

export function unitLabel(unit: string) {
  const n = nodeOfUnit(unit);
  if (n) return { pcscf: "P-CSCF", icscf: "I-CSCF", scscf: "S-CSCF" }[n];
  if (unit.startsWith("rtpengine")) return "rtpengine";
  if (unit.startsWith("pyhss")) return "HSS";
  return unit.replace(/\.service$/, "");
}

const ansi = /\x1b\[[0-9;]*m/g;

// The server already redacts AKA material in logs; this is a second guard
// so a key that slipped through (ck/ik in a WWW-Authenticate dump, OPc, K)
// is never drawn. Matches hex or base64 values of 16+ characters.
const secretRe =
  /\b(ck|ik|opc|op|ki|k|xres|autn|rand)(\s*[=:]\s*"?)([0-9A-Fa-f]{16,}|[A-Za-z0-9+/]{20,}={0,2})/gi;

// ims_auth prints the expected digest response and HA1 in prose.
const digestRe =
  /\b(UE said: |we expect |ha1 |H\(A1\) = |rspauth = )(?!«)([0-9A-Fa-f]{16,})/g;

export function maskSecrets(s: string) {
  return s
    .replace(secretRe, "$1$2«redacted»")
    .replace(digestRe, "$1«redacted»");
}
// A record starts with "idx(pid) LEVEL: ". A log call without a trailing
// newline glues the next record onto the same journald line.
const recordStart =
  /(?<=\D)\d{1,4}\(\d+\) (?:ALERT|BUG|CRITICAL|ERROR|WARNING|NOTICE|INFO|DEBUG): /g;

/** Strips ANSI colors and splits records journald glued onto one line. */
export function splitRecords(message: string): string[] {
  const s = maskSecrets(message.replace(ansi, "").replace(/\s+$/, ""));
  if (!s.trim()) return [];
  const cuts: number[] = [];
  recordStart.lastIndex = 0;
  for (let m = recordStart.exec(s); m; m = recordStart.exec(s)) {
    if (s.slice(0, m.index).trim()) cuts.push(m.index);
  }
  const out: string[] = [];
  let at = 0;
  for (const c of cuts) {
    out.push(s.slice(at, c).replace(/\s+$/, ""));
    at = c;
  }
  out.push(s.slice(at));
  return out.filter((x) => x.trim());
}

export interface KamRecord {
  idx: string;
  pid: string;
  level: string;
  prefix?: string;
  mt?: string;
  cseq?: string;
  method?: string;
  callid?: string;
  route?: string;
  module: string;
  file?: string;
  line?: string;
  fn?: string;
  msg: string;
}

const kamRe =
  /^(?<lead>\s*)(?<idx>\d+)\((?<pid>\d+)\) (?<level>[A-Z]+): (?:\{(?<prefix>[^}]*)\} )?(?<module><[a-z]+>|[A-Za-z_][\w]*)(?: \[(?<file>[^\]]*?):(?<line>\d+)\])?: (?:(?<fn>[A-Za-z_]\w*)\(\): )?(?<msg>[\s\S]*)$/;

export function parseKamailio(s: string): KamRecord | undefined {
  const m = kamRe.exec(s);
  if (!m?.groups) return undefined;
  const g = m.groups;
  const r: KamRecord = {
    idx: g.idx,
    pid: g.pid,
    level: g.level,
    prefix: g.prefix,
    module: g.module,
    file: g.file,
    line: g.line,
    fn: g.fn,
    msg: g.msg,
  };
  if (g.prefix !== undefined) {
    const p = g.prefix.split(" ");
    if (p.length >= 5) {
      r.mt = p[0];
      r.cseq = p[1];
      r.method = p[2];
      r.callid = p.slice(3, -1).join(" ");
      r.route = p[p.length - 1];
    }
  }
  return r;
}

/** ip:port, ip, and sip:/tel: URIs inside free text. */
const inlineRe =
  /(?<uri>\b(?:sips?|tel):[^\s<>,()\]"']+)|(?<addr>\b\d{1,3}(?:\.\d{1,3}){3}(?::\d{1,5})?\b)/g;

function messageTokens(
  msg: string,
  cls: string,
  ex: () => Explanation,
  ctx: ExplainContext,
  callids: string[],
): Token[] {
  const out: Token[] = [];
  let at = 0;
  inlineRe.lastIndex = 0;
  for (let m = inlineRe.exec(msg); m; m = inlineRe.exec(msg)) {
    if (m.index > at)
      out.push(...callidSplit(msg.slice(at, m.index), cls, ex, callids, ctx));
    const v = m[0].replace(/[.;:]+$/, "");
    if (m.groups?.uri)
      out.push(...uriTokens(v, ctx).map((t) => ({ ...t, cls: t.cls ?? cls })));
    else out.push(tok(v, tc.addr, () => explainAddr(v, ctx)));
    at = m.index + v.length;
    inlineRe.lastIndex = at;
  }
  if (at < msg.length)
    out.push(...callidSplit(msg.slice(at), cls, ex, callids, ctx));
  return out;
}

function callidSplit(
  s: string,
  cls: string,
  ex: () => Explanation,
  callids: string[],
  ctx: ExplainContext,
): Token[] {
  for (const c of callids) {
    if (!c) continue;
    const i = s.indexOf(c);
    if (i >= 0)
      return [
        ...(i > 0 ? [tok(s.slice(0, i), cls, ex)] : []),
        tok(c, tc.callid, () => field("prefix:callid", c, ctx, { callid: c })),
        ...callidSplit(s.slice(i + c.length), cls, ex, callids, ctx),
      ];
  }
  return n5Split(s, cls, ex, ctx);
}

// N5 (Npcf_PolicyAuthorization) JSON keys, problem causes and HTTP statuses
// inside the P-CSCF's http_client log lines. Only known ones become tokens.
const n5Re =
  /"(?<key>[A-Za-z]\w*)"(?=\s*:)|(?<=\bcause"\s*:\s*")(?<cause>[A-Z][A-Z0-9_]+)(?=")|\bHTTP (?<status>[1-5]\d\d)\b/g;

function n5Split(
  s: string,
  cls: string,
  ex: () => Explanation,
  ctx: ExplainContext,
): Token[] {
  if (!s) return [];
  if (!/"|HTTP /.test(s)) return [tok(s, cls, ex)];
  const out: Token[] = [];
  let at = 0;
  n5Re.lastIndex = 0;
  for (let m = n5Re.exec(s); m; m = n5Re.exec(s)) {
    const g = m.groups ?? {};
    const value = g.key
      ? `key ${g.key}`
      : g.cause
        ? `cause ${g.cause}`
        : `status ${g.status}`;
    const hit = lookup("n5", value);
    if (!hit) continue;
    // Keys keep their quotes outside the token; HTTP keeps its prefix.
    const text = g.key ?? g.cause ?? g.status!;
    const start = m.index + (g.key ? 1 : g.status ? 5 : 0);
    if (start > at) out.push(tok(s.slice(at, start), cls, ex));
    out.push(
      tok(text, g.key ? tc.param : tc.value, () =>
        toExplanation("n5", text, hit, ctx),
      ),
    );
    at = start + text.length;
  }
  if (at < s.length) out.push(tok(s.slice(at), cls, ex));
  return out;
}

export interface LogCtx extends ExplainContext {
  /** Call-IDs of the dialog, to highlight in the text. */
  callids?: string[];
  fmtTime?: (ts: string) => string;
}

export interface LogLine extends TLine {
  level: Level;
  /** About this dialog (Call-ID, Session-Id or user mentioned). */
  match: boolean;
  unit: string;
  ts: string;
}

const levelNames =
  /^(ALERT|BUG|CRITICAL|ERROR|ERR|WARNING|WARN|NOTICE|INFO|DEBUG|DBG)$/;

/** Tokenizes one journald entry into one or more log lines. */
export function tokenizeLog(l: LogInput, ctx: LogCtx, prev?: Level): LogLine[] {
  const node = nodeOfUnit(l.unit);
  const nodeLabel = unitLabel(l.unit);
  const lctx: ExplainContext = { ...ctx, node: nodeLabel };
  const callids = ctx.callids ?? [];
  // The level is printed in the record itself; a continuation line gets an
  // arrow so it reads as part of the record above.
  const head = (_level: Level, cont = false): Token[] => [
    tok(ctx.fmtTime ? ctx.fmtTime(l.ts) : l.ts, tc.ts, () =>
      field("field:ts", l.ts, lctx, { ts: l.ts }),
    ),
    tok(" "),
    tok(
      nodeLabel,
      `${tc.node} inline-block w-[10ch] indent-0 font-medium`,
      () => field(`unit:${l.unit}`, l.unit, lctx, { unit: l.unit }, "unit:*"),
    ),
    ...(cont ? [{ text: "↳ ", cls: "text-fg-subtle" }] : []),
  ];
  return splitRecords(l.message).map((rec) => {
    const k = parseKamailio(rec);
    if (k) return kamLine(l, k, rec, node, lctx, callids, head);
    return otherLine(l, rec, node, lctx, callids, head, prev);
  });
}

/** Tokenizes journald entries; continuation lines inherit the level of
 * the record they continue (same unit). */
export function tokenizeLogs(entries: LogInput[], ctx: LogCtx): LogLine[] {
  const last = new Map<string, Level>();
  const out: LogLine[] = [];
  for (const l of entries) {
    for (const x of tokenizeLog(l, ctx, last.get(l.unit))) {
      out.push(x);
      last.set(l.unit, x.level);
    }
  }
  return out;
}

function kamLine(
  l: LogInput,
  k: KamRecord,
  rec: string,
  node: Node | undefined,
  ctx: ExplainContext,
  callids: string[],
  head: (level: Level, cont?: boolean) => Token[],
): LogLine {
  const level = levelOf(k.level) ?? "info";
  const lineEx = () => explainKamLine(k, rec, node, ctx, callids);
  const toks: Token[] = head(level);
  toks.push(
    tok(`${k.idx}(${k.pid})`, tc.pid, () =>
      field("field:pid", `${k.idx}(${k.pid})`, ctx, { idx: k.idx, pid: k.pid }),
    ),
    tok(" "),
    tok(k.level, `${levels[level].text} font-semibold`, () =>
      field(`level:${k.level}`, k.level, ctx, { level: k.level }),
    ),
    tok(": ", tc.punct),
  );
  if (k.prefix !== undefined) {
    toks.push(tok("{", tc.punct, () => prefixEx(k, ctx, callids)));
    if (k.mt && k.method) {
      const faked =
        k.callid === "123" && k.method === "OPTIONS" && k.cseq === "1";
      toks.push(
        tok(k.mt, tc.number, () =>
          field(`prefix:mt=${k.mt}`, k.mt!, ctx, { mt: k.mt! }, "prefix:mt"),
        ),
        tok(" "),
        tok(k.cseq!, tc.number, () =>
          field("prefix:cseq", `${k.cseq} ${k.method}`, ctx, {
            cseq: k.cseq!,
            method: k.method!,
          }),
        ),
        tok(" "),
        tok(k.method, faked ? tc.punct : methodCls(k.method), () =>
          faked
            ? field("prefix:faked", rec, ctx)
            : explain("sip-method", k.method!, ctx),
        ),
        tok(" "),
        tok(k.callid!, faked ? tc.punct : tc.callid, () =>
          faked
            ? field("prefix:faked", rec, ctx)
            : field("prefix:callid", k.callid!, ctx, {
                callid: k.callid!,
                ours: callids.includes(k.callid!) ? "yes" : "",
              }),
        ),
        tok(" "),
        tok(k.route!, tc.route, () =>
          field(
            k.route === "<null>" ? "prefix:route-null" : "prefix:route",
            k.route!,
            ctx,
            { route: k.route! },
          ),
        ),
      );
    } else toks.push(tok(k.prefix, tc.punct));
    toks.push(tok("} ", tc.punct, () => prefixEx(k, ctx, callids)));
  }
  toks.push(
    tok(k.module, tc.module, () =>
      field(
        `module:${k.module}`,
        k.module,
        ctx,
        { module: k.module },
        "module:*",
      ),
    ),
  );
  if (k.file)
    toks.push(
      tok(" ["),
      tok(`${k.file}:${k.line}`, tc.file, () =>
        field("field:file", `${k.file}:${k.line}`, ctx, {
          file: k.file!,
          line: k.line!,
          module: k.module,
        }),
      ),
      tok("]"),
    );
  toks.push(tok(": ", tc.punct));
  if (k.fn)
    toks.push(
      tok(`${k.fn}()`, tc.fn, () =>
        field("field:fn", k.fn!, ctx, { fn: k.fn!, module: k.module }),
      ),
      tok(": ", tc.punct),
    );
  toks.push(...messageTokens(k.msg, levels[level].line, lineEx, ctx, callids));
  return {
    tokens: toks,
    ex: lineEx,
    level,
    match: !!l.match,
    unit: l.unit,
    ts: l.ts,
  };
}

function prefixEx(k: KamRecord, ctx: ExplainContext, callids: string[]) {
  return field("prefix:*", `{${k.prefix}}`, ctx, {
    mt: k.mt ?? "",
    cseq: k.cseq ?? "",
    method: k.method ?? "",
    callid: k.callid ?? "",
    route: k.route ?? "",
    ours: k.callid && callids.includes(k.callid) ? "yes" : "",
  });
}

/** The explanation of a whole Kamailio log record. */
export function explainKamLine(
  k: KamRecord,
  rec: string,
  node: Node | undefined,
  ctx: ExplainContext,
  callids: string[] = [],
): Explanation {
  const m = lookup("log", k.msg, { module: k.module, fn: k.fn, node });
  const e = toExplanation("log", k.msg, m, ctx);
  const facts: Explanation["facts"] = [...e.facts];
  facts.push({
    label: "Logged by",
    value: `${ctx.node ?? "?"}, process ${k.idx} (PID ${k.pid})`,
  });
  const lv = levelOf(k.level);
  facts.push({
    label: "Level",
    value: `${k.level}${lv === "error" && e.known && (e.severity === "muted" || e.severity === "info" || e.severity === "ok") ? " (higher than the event deserves)" : ""}`,
  });
  if (k.method) {
    const faked = k.callid === "123" && k.method === "OPTIONS";
    facts.push({
      label: "While handling",
      value: faked
        ? "Kamailio's internal placeholder request (timer or async callback), not real traffic"
        : `${k.mt === "2" ? "a reply to" : "a request,"} CSeq ${k.cseq} ${k.method}${k.route && k.route !== "<null>" ? `, in route ${k.route}` : ""}`,
    });
    if (!faked && k.callid)
      facts.push({
        label: "Call-ID",
        value: k.callid + (callids.includes(k.callid) ? " (this dialog)" : ""),
      });
  }
  facts.push({
    label: "Code",
    value: `${k.module}${k.file ? ` ${k.file}:${k.line}` : ""}${k.fn ? ` ${k.fn}()` : ""}`,
  });
  addAddrFacts(k.msg, ctx, facts);
  if (!e.known) {
    const mod = lookup("log-field", `module:${k.module}`);
    return {
      ...e,
      title:
        k.module === "<script>"
          ? "Routing script line"
          : `${k.module} log line`,
      text:
        (mod ? `${toExplanation("log-field", k.module, mod, ctx).text} ` : "") +
        "This exact message is not in the knowledge base yet; the parts of the line are explained below and each one is clickable.",
      facts,
      raw: rec,
    };
  }
  return { ...e, facts, raw: rec };
}

function addAddrFacts(
  msg: string,
  ctx: ExplainContext,
  facts: Explanation["facts"],
) {
  const seen = new Set<string>();
  inlineRe.lastIndex = 0;
  for (let m = inlineRe.exec(msg); m; m = inlineRe.exec(msg)) {
    if (!m.groups?.addr) continue;
    const a = m[0];
    if (seen.has(a)) continue;
    seen.add(a);
    const w = ctx.who?.(a);
    if (w) facts.push({ label: a, value: w });
  }
}

function otherLine(
  l: LogInput,
  rec: string,
  node: Node | undefined,
  ctx: ExplainContext,
  callids: string[],
  head: (level: Level, cont?: boolean) => Token[],
  prev?: Level,
): LogLine {
  const base = { match: !!l.match, unit: l.unit, ts: l.ts };
  const text = rec.replace(/^\s+/, "");
  const lead = rec.slice(0, rec.length - text.length);
  // rtpengine: "NOTICE: [call-id]: [core] Creating new call"
  const rtp =
    /^(?<level>[A-Z]+): (?:\[(?<cid>[^\]]+)\]: )?\[(?<sub>[\w-]+)\] (?<msg>.*)$/.exec(
      text,
    );
  if (rtp?.groups && levelNames.test(rtp.groups.level)) {
    const g = rtp.groups;
    const level = levelOf(g.level) ?? "info";
    const ex = () =>
      withFacts(
        toExplanation(
          "log",
          text,
          lookupFirst("log", [text, g.msg], {
            module: "rtpengine",
            continuation: true,
          }),
          ctx,
        ),
        [
          { label: "Logged by", value: "rtpengine (media relay)" },
          ...(g.cid ? [{ label: "Call-ID", value: g.cid }] : []),
          { label: "Subsystem", value: g.sub },
        ],
        rec,
      );
    return {
      ...base,
      level,
      ex,
      tokens: [
        ...head(level),
        tok(g.level, `${levels[level].text} font-semibold`, () =>
          field(`level:${g.level}`, g.level, ctx, { level: g.level }),
        ),
        tok(": ", tc.punct),
        ...(g.cid
          ? [
              tok("[", tc.punct),
              tok(g.cid, tc.callid, () =>
                field("prefix:callid", g.cid, ctx, {
                  callid: g.cid,
                  ours: callids.includes(g.cid) ? "yes" : "",
                }),
              ),
              tok("]: ", tc.punct),
            ]
          : []),
        tok(`[${g.sub}] `, tc.module, ex),
        ...messageTokens(g.msg, levels[level].line, ex, ctx, callids),
      ],
    };
  }
  // systemd about the unit itself
  const sysd =
    /^(Starting|Started|Stopping|Stopped|Reloading|Reloaded|Failed to start) |^[\w@.-]+\.service: /.test(
      text,
    );
  if (sysd) {
    const level: Level = /Failed|failed|status=[1-9]|code=(killed|dumped)/.test(
      text,
    )
      ? "error"
      : "info";
    const ex = () =>
      withFacts(
        toExplanation(
          "log",
          text,
          lookup("log", text, { module: "systemd", continuation: true }),
          ctx,
        ),
        [{ label: "Logged by", value: "systemd, about the service unit" }],
        rec,
      );
    return {
      ...base,
      level,
      ex,
      tokens: [...head(level), tok(text, levels[level].line, ex)],
    };
  }
  // pyHSS
  if (l.unit.startsWith("pyhss")) {
    const lvm = /\b(DEBUG|INFO|WARNING|ERROR|CRITICAL)\b/.exec(text);
    const level = lvm ? (levelOf(lvm[1]) ?? "info") : "info";
    const ex = () =>
      withFacts(
        toExplanation(
          "log",
          text,
          lookup("log", text, { module: "pyhss", continuation: true }),
          ctx,
        ),
        [{ label: "Logged by", value: "pyHSS (the HSS)" }],
        rec,
      );
    return {
      ...base,
      level,
      ex,
      tokens: [
        ...head(level),
        ...messageTokens(text, levels[level].line, ex, ctx, callids),
      ],
    };
  }
  // A continuation of a multi-line Kamailio record: SIP header, SDP, or xlog text.
  // Inherits the level of the record it continues.
  const level: Level = prev ?? "info";
  const sdp = /^[a-z]=\S/.test(text);
  if (sdp) {
    const s = sdpLine(text, ctx);
    return {
      ...base,
      level,
      ex: s.ex,
      tokens: [...head(level, true), tok(lead), ...s.tokens],
    };
  }
  const h = headerRe.exec(text);
  if (
    h &&
    lookup("sip-header", h[1]) &&
    !lookup("log", text, { node, continuation: true })
  ) {
    const hl = headerLine(h[1], h[2], h[3], ctx);
    return {
      ...base,
      level,
      ex: hl.ex,
      tokens: [...head(level, true), tok(lead), ...hl.tokens],
    };
  }
  const start = startLine(text, ctx);
  if (start.ex)
    return {
      ...base,
      level,
      ex: start.ex,
      tokens: [...head(level, true), tok(lead), ...start.tokens],
    };
  const ex = () => {
    const m = lookupFirst("log", [text, rec], { node, continuation: true });
    const e = toExplanation("log", text, m, ctx);
    const facts = [{ label: "Logged by", value: ctx.node ?? l.unit }];
    if (!m)
      return {
        ...e,
        title: "Continuation line",
        text: "A line without a Kamailio prefix: usually the next line of a multi-line log message from the routing script (or a SIP/SDP dump). This text is not in the knowledge base yet.",
        facts,
        raw: rec,
      };
    return withFacts(e, facts, rec);
  };
  return {
    ...base,
    level,
    ex,
    tokens: [
      ...head(level, true),
      tok(lead),
      ...messageTokens(text, levels[level].line, ex, ctx, callids),
    ],
  };
}

function withFacts(
  e: Explanation,
  facts: Explanation["facts"],
  raw: string,
): Explanation {
  return { ...e, facts: [...e.facts, ...facts], raw };
}

/* ------------------------------------------------------------------ */
/* Diameter                                                            */
/* ------------------------------------------------------------------ */

/** An AVP row: tries "Name=value", then "Name"; result codes by table. */
export function explainAvp(
  name: string,
  value: string,
  ctx: ExplainContext,
): Explanation {
  if (/^(Result-Code|Experimental-Result-Code)$/i.test(name)) {
    const code = Number(/\d+/.exec(value)?.[0] ?? 0);
    if (code) {
      const r = explainResult(code, /^Experimental/i.test(name), ctx);
      if (r.known) return r;
    }
  }
  const m = lookupFirst("diameter-avp", [`${name}=${value}`, name]);
  return toExplanation("diameter-avp", `${name} ${value}`.trim(), m, ctx, {
    name,
    value,
  });
}

/** A field of the decoded Diameter header table. */
export function explainDiameterField(
  name: string,
  value: string,
  method: string,
  ctx: ExplainContext,
): Explanation {
  if (name === "Command") return explain("diameter-command", method, ctx);
  if (name === "Application")
    return explain("diameter-avp", "Auth-Application-Id", ctx);
  if (name === "Result-Code" || name === "Experimental-Result") {
    const code = Number(/^\d+/.exec(value)?.[0] ?? 0);
    return explainResult(code, name === "Experimental-Result", ctx);
  }
  return explainAvp(name, value, ctx);
}
