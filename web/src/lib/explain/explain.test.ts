// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { allEntries } from "./kb/index.ts";
import { smsKeys } from "./kb/sms.ts";
import {
  explain,
  explainResult,
  explainStatus,
  lookup,
  render,
} from "./engine.ts";
import {
  maskSecrets,
  parseKamailio,
  splitRecords,
  tokenizeLogs,
  tokenizeSip,
} from "./tokenize.ts";
import { Roles, defaultSite } from "./roles.ts";
import { diagnose, whyTone } from "./diagnose.ts";
import { messageLook } from "./colors.ts";

const ESC = "\x1b";

test("KB entries are well formed", () => {
  const ids = new Set<string>();
  const allowed = new Set(["value", "node", "code", "reason", "name"]);
  for (const e of allEntries) {
    assert.ok(e.id, "entry without id");
    assert.ok(!ids.has(e.id), `duplicate id ${e.id}`);
    ids.add(e.id);
    assert.ok(e.title && e.text && e.source, `${e.id}: title, text, source`);
    const ms = Array.isArray(e.match) ? e.match : [e.match];
    const groups = new Set<string>();
    for (const m of ms) {
      if (m instanceof RegExp) {
        assert.ok(!m.global && !m.sticky, `${e.id}: no g/y flags`);
        for (const g of m.source.matchAll(/\(\?<([A-Za-z_]\w*)>/g))
          groups.add(g[1]);
      }
    }
    const extra =
      e.kind === "log-field"
        ? null // log-field templates take values from the tokenizer
        : groups;
    for (const t of [e.title, e.text, e.action ?? ""]) {
      for (const p of t.matchAll(/\{([A-Za-z_]\w*)(?:\|\w+)?\}/g)) {
        if (!extra) continue;
        assert.ok(
          extra.has(p[1]) || allowed.has(p[1]),
          `${e.id}: placeholder {${p[1]}} is not a named group`,
        );
      }
    }
    for (const k of Object.keys(e.fields ?? {}))
      assert.ok(groups.has(k), `${e.id}: field ${k} is not a named group`);
  }
  assert.ok(allEntries.length > 300, `only ${allEntries.length} entries`);
});

test("engine: exact, regex groups, templates", () => {
  assert.equal(lookup("sip-method", "invite")?.entry.kind, "sip-method");
  assert.equal(
    render(
      "{a} to {b|who}",
      { a: "x", b: "10.62.0.244" },
      {
        who: (s) => `UE1 (${s})`,
      },
    ),
    "x to UE1 (10.62.0.244)",
  );
  assert.equal(render("{missing}.", {}), ".");
});

test("statuses: our reason phrases, codes, class fallback", () => {
  for (const [code, reason] of [
    [401, "Unauthorized - Challenging the UE"],
    [503, "Create ipsec failed"],
    [403, "You must register first"],
    [500, "Server error on LIR select next S-CSCF"],
    [408, "Request Timeout"],
  ] as const) {
    const e = explainStatus(code, reason);
    assert.ok(e.known, `${code} ${reason}`);
  }
  assert.equal(explainStatus(401, "Unauthorized").severity, "warn");
  assert.equal(explainStatus(200, "OK").severity, "ok");
  assert.ok(explainStatus(599, "Something new").known, "class fallback");
});

test("diameter results keep the two tables apart", () => {
  const base = explainResult(2001, false);
  const exp = explainResult(2001, true);
  assert.ok(base.known && exp.known);
  assert.notEqual(base.id, exp.id);
  assert.ok(explain("diameter-command", "UAR").known);
  assert.ok(explain("diameter-command", "LIA").known);
});

test("log records: ANSI, glued records, prefix fields", () => {
  const raw = `${ESC}[0;39;49m${ESC}[0;36;49m 9(53335) INFO: {1 1 REGISTER 1-99c851c0@10.62.0.243 <null>} ims_icscf [cxdx_avp.c:140]: cxdx_get_avp(): cxdx_get_result_code: Failed finding avp`;
  const [rec] = splitRecords(raw);
  const k = parseKamailio(rec);
  assert.ok(k);
  assert.equal(k.idx, "9");
  assert.equal(k.pid, "53335");
  assert.equal(k.level, "INFO");
  assert.equal(k.mt, "1");
  assert.equal(k.cseq, "1");
  assert.equal(k.method, "REGISTER");
  assert.equal(k.callid, "1-99c851c0@10.62.0.243");
  assert.equal(k.route, "<null>");
  assert.equal(k.module, "ims_icscf");
  assert.equal(k.file, "cxdx_avp.c");
  assert.equal(k.fn, "cxdx_get_avp");
  const glued = splitRecords(
    "18(53345) DEBUG: ims_dialog [dlg_hash.c:1]: is_dlg_in_profile(): Getting current dialog 6(53259) DEBUG: {1 2 BYE x@y DEFAULT_ROUTE} ims_dialog [dlg_profile.c:2]: is_dlg_in_profile(): Current dlg found",
  );
  assert.equal(glued.length, 2);
  assert.match(glued[1], /^6\(53259\) DEBUG/);
  const faked = parseKamailio(
    "95(54328) INFO: {1 1 OPTIONS 123 <null>} cdp [authstatemachine.c:291]: auth_client_statefull_sm_process(): after callback of event 7",
  );
  assert.equal(faked?.callid, "123");
  const s = parseKamailio(
    "101(54334) NOTICE: {1 2 REGISTER 1-33a6d5c8@10.62.0.244 REGISTER} <script>: Source IP and Port: (10.62.0.244:34554)",
  );
  assert.equal(s?.module, "<script>");
  assert.equal(s?.fn, undefined);
  assert.equal(s?.msg, "Source IP and Port: (10.62.0.244:34554)");
});

const parts = [
  {
    key: "UE 10.62.0.244",
    label: "UE 10.62.0.244",
    role: "UE",
    addrs: ["10.62.0.244:34554"],
  },
  {
    key: "P-CSCF",
    label: "P-CSCF",
    role: "P-CSCF",
    addrs: ["172.16.0.220:6101", "172.16.0.220:5060"],
  },
  { key: "S-CSCF", label: "S-CSCF", role: "S-CSCF", addrs: ["127.0.1.2:6060"] },
  {
    key: "UE 10.62.0.243",
    label: "UE 10.62.0.243",
    role: "UE",
    addrs: ["10.62.0.243:45389"],
  },
];

test("roles: UE numbering, IPsec ports, site fallback", () => {
  const r = new Roles(parts);
  assert.equal(r.who("10.62.0.244:34554")?.text, "UE1 (10.62.0.244)");
  assert.equal(r.who("10.62.0.243")?.text, "UE2 (10.62.0.243)");
  assert.equal(
    r.who("172.16.0.220:6101")?.text,
    "P-CSCF (IPsec server port 6101)",
  );
  assert.equal(r.who("172.16.0.220:6101")?.protectedPort, "server");
  assert.equal(
    r.who("172.16.0.220:5060")?.text,
    "P-CSCF (unprotected port 5060)",
  );
  assert.equal(r.who("127.0.1.1:4060")?.name, "I-CSCF");
  assert.equal(r.who("192.0.2.1:5060"), undefined);
});

test("roles: the PCF column at the SCP's address reads PCF (via the SCP)", () => {
  const n5parts = [
    ...parts,
    { key: "PCF", label: "PCF", role: "PCF", addrs: ["172.16.0.45:7777"] },
  ];
  const site = {
    ...defaultSite,
    n5: { enabled: true, scp_ip: "172.16.0.45", pcf_ip: "", scp_port: 7777 },
  };
  const r = new Roles(n5parts, site);
  assert.equal(r.columnLabel(4), "PCF");
  assert.equal(r.columnSub(4), "via the SCP");
  assert.equal(r.who("172.16.0.45:7777", "n5")?.text, "PCF (via the SCP)");
  // Another PCF address, or N5 off: plain PCF.
  const off = new Roles(n5parts, { ...site, n5: { ...site.n5, enabled: false } });
  assert.equal(off.columnSub(4), "");
  assert.equal(off.who("172.16.0.45:7777", "n5")?.text, "PCF");
});

test("logs: tokens, continuation inherits the level, who in templates", () => {
  const r = new Roles(parts);
  const lines = tokenizeLogs(
    [
      {
        ts: "2026-12-11T07:56:12.023Z",
        unit: "kamailio-pcscf.service",
        priority: 6,
        match: true,
        message: `${ESC}[0;31;49m92(54325) ERROR: {1 2 REGISTER 1-33a6d5c8@10.62.0.244 REG_AAR_REPLY} <script>: Diameter: AAR failed on subscription to signalling - continuing without it`,
      },
      {
        ts: "2026-12-11T07:56:12.024Z",
        unit: "kamailio-pcscf.service",
        priority: 6,
        match: false,
        message: " Route-URI: <null>",
      },
    ],
    { who: r.describe, callids: ["1-33a6d5c8@10.62.0.244"] },
  );
  assert.equal(lines.length, 2);
  assert.equal(lines[0].level, "error");
  assert.equal(lines[1].level, "error", "continuation inherits");
  assert.ok(lines[0].tokens.some((t) => t.text === "1-33a6d5c8@10.62.0.244"));
  const ex = lines[0].ex!();
  assert.ok(ex.known, "script line is in the KB");
  assert.ok(ex.facts.some((f) => f.label === "While handling"));
});

test("SIP: start line, Security-Client params, feature tags", () => {
  const raw = [
    "REGISTER sip:ims.mnc001.mcc001.3gppnetwork.org SIP/2.0",
    "Via: SIP/2.0/UDP 10.62.0.244:34554;rport;branch=z9hG4bK-1",
    'Contact: <sip:001010000009901@10.62.0.244:34555;transport=UDP>;expires=600000;+g.3gpp.icsi-ref="urn%3Aurn-7%3A3gpp-service.ims.icsi.mmtel"',
    "Security-Client: ipsec-3gpp;alg=hmac-md5-96;ealg=null;spi-c=1;spi-s=2;port-c=34554;port-s=34555;prot=esp;mod=trans",
    "Supported: path,sec-agree",
    "",
  ].join("\r\n");
  const r = new Roles(parts);
  const lines = tokenizeSip(raw, { who: r.describe });
  assert.ok(lines[0].ex!().known, "REGISTER");
  const sec = lines[3].tokens.find((t) => t.text === "spi-c");
  assert.ok(sec?.ex!().known, "spi-c");
  const icsi = lines[2].tokens.find((t) => t.text.startsWith('"urn%3A'));
  assert.ok(icsi?.ex!().known, "ICSI value");
  const tag = lines[4].tokens.find((t) => t.text === "sec-agree");
  assert.ok(tag?.ex!().known, "sec-agree");
  const host = lines[1].tokens.find((t) => t.text === "10.62.0.244:34554");
  assert.match(host!.ex!().title, /UE1/);
});

test("secrets never render", () => {
  assert.equal(
    maskSecrets('ck="00112233445566778899aabbccddeeff"'),
    'ck="«redacted»"',
  );
  assert.equal(maskSecrets("ik=«redacted»"), "ik=«redacted»");
  // ims_auth authorize.c LM_INFO
  const h = "0123456789abcdef0123456789abcdef";
  assert.equal(
    maskSecrets(`UE said: ${h} and we expect ${h} ha1 ${h} (ims)`),
    "UE said: «redacted» and we expect «redacted» ha1 «redacted» (ims)",
  );
});

test("colors: requests by family, responses by outcome", () => {
  const look = (method: string, is_request: boolean, status = 0) =>
    messageLook({ proto: "sip", method, is_request, status });
  assert.equal(look("REGISTER", true).tag, "REG");
  assert.equal(look("OPTIONS", true).severity, "muted");
  assert.equal(look("REGISTER", false, 401).tag, "AUTH");
  assert.equal(look("INVITE", false, 486).severity, "error");
  assert.equal(look("INVITE", false, 180).tag, "1xx");
  assert.equal(
    messageLook({
      proto: "diameter",
      method: "UAA",
      is_request: false,
      status: 5001,
    }).severity,
    "error",
  );
});

test("diagnosis: 500 after a 408 reads as a failed S-CSCF re-selection", () => {
  const d = {
    method: "INVITE",
    kind: "call",
    state: "failed",
    final_status: 500,
    final_reason: "Server error on LIR select next S-CSCF",
    failed: true,
    messages: 20,
  };
  const dg = diagnose(d, {
    verdict: "failed",
    headline: "Call failed",
    details: [],
    path: [
      {
        ts: "t1",
        from: "P-CSCF",
        to: "S-CSCF",
        label: "408 Request Timeout",
        error: true,
        proto: "sip",
        status: 408,
      },
      {
        ts: "t2",
        from: "I-CSCF",
        to: "S-CSCF",
        label: "500 Server error on LIR select next S-CSCF",
        error: true,
        proto: "sip",
        status: 500,
      },
    ],
    logs: [],
  });
  assert.equal(dg.severity, "error");
  assert.match(dg.origin ?? "", /P-CSCF sent 408/);
  assert.ok(dg.causes.some((c) => /another S-CSCF/.test(c)));
  assert.ok(dg.causes.some((c) => /transaction timer/.test(c)));
  assert.equal(whyTone(d), "err");
  assert.equal(
    whyTone({ ...d, failed: false, final_status: 200, state: "answered" }),
    undefined,
  );
  assert.equal(
    whyTone({
      ...d,
      failed: false,
      final_status: 401,
      state: "challenged",
      method: "REGISTER",
    }),
    "warn",
  );
});

test("every SMS element the decoder emits is explained", () => {
  for (const k of smsKeys) assert.ok(lookup("sms", k), `no entry for ${k}`);
  for (const t of [
    "RP-DATA ms-to-network", "RP-DATA network-to-ms", "RP-ACK ms-to-network", "RP-ACK network-to-ms",
    "RP-ERROR ms-to-network", "RP-ERROR network-to-ms", "RP-SMMA ms-to-network",
    "SMS-SUBMIT", "SMS-DELIVER", "SMS-STATUS-REPORT", "SMS-DELIVER-REPORT", "SMS-SUBMIT-REPORT", "SMS-COMMAND",
  ])
    assert.ok(lookup("sms", t), `no entry for ${t}`);
  // TS 24.011 table 8.4: every cause the decoder names has its own entry.
  for (const c of [1, 8, 10, 21, 22, 27, 28, 29, 30, 38, 41, 42, 47, 50, 69, 81, 95, 96, 97, 98, 99, 111, 127]) {
    const m = lookup("sms", `RP-Cause ${c}: x`);
    assert.ok(m, `no entry for cause ${c}`);
    assert.equal(m.groups.code, String(c));
  }
  assert.equal(lookup("sms", "RP-Cause 22: Memory capacity exceeded")?.entry.severity, "warn");
  assert.equal(lookup("sms", "RP-Cause 200: x"), undefined);
  assert.ok(lookup("sip-param", "no-fork", { header: "request-disposition" }));
  assert.ok(lookup("sip-header", "In-Reply-To"));
});
