// Run: npm --prefix web test   (node --test; Node strips the TS types)
// Focused fixtures for the Kamailio routing-script parser and graphs.
import { test } from "node:test";
import assert from "node:assert/strict";
import { Parser, exprText } from "./parser.ts";
import { preprocess } from "./preproc.ts";
import { analyze, walk } from "./model.ts";
import { routeGraph } from "./cfg.ts";
import { overviewGraph } from "./overview.ts";
import { humanCond } from "./humanize.ts";
import { follow, SCENARIOS } from "./follow.ts";
import { tokenize } from "./lexer.ts";
import type { IfStmt, Stmt, SwitchStmt } from "./ast.ts";

const parse = (text: string) => new Parser(text, { file: "t.cfg", ids: { next: 1 } }).parseFile();
const one = (body: string) => parse(`route[T] {\n${body}\n}`).routes[0];
const cond = (c: string) => (one(`if (${c}) { exit; }`).body[0] as IfStmt).cond;

test("lexer keeps PV transformations whole (braces, slashes, //)", () => {
  const t = tokenize(`$ru = $(ru{re.subst,/;transport=[A-Za-z]*//g}); $x = "a//b#c";`);
  assert.deepEqual(
    t.filter((x) => x.type !== "eof").map((x) => x.type + ":" + x.v),
    ["pv:$ru", "op:=", "pv:$(ru{re.subst,/;transport=[A-Za-z]*//g})", "op:;", "pv:$x", "op:=", "str:a//b#c", "op:;"],
  );
  const pv = tokenize(`$sht(a=>$ci::start) $avp(s:x) $hdr(P-Route) $(hdr(Via)[0])`).filter((x) => x.type === "pv");
  assert.equal(pv.length, 4);
});

test("parser: if / else if / else, line numbers, comments", () => {
  const r = one(`\t# check the method\n\tif (is_method("INVITE")) {\n\t\tt_relay();\n\t} else if ($rm == "BYE") {\n\t\tdrop;\n\t} else {\n\t\tsl_send_reply("403", "No"); # refuse\n\t}`);
  assert.equal(r.kind, "route");
  assert.equal(r.name, "T");
  const s = r.body[0] as IfStmt;
  assert.equal(s.k, "if");
  assert.equal(s.line, 3);
  assert.equal(s.comment, "check the method");
  assert.equal(s.then[0].k, "call");
  assert.equal(s.then[0].line, 4);
  const elif = s.else![0] as IfStmt;
  assert.equal(elif.k, "if");
  assert.equal(elif.else![0].k, "call");
  assert.equal(elif.else![0].note, "refuse");
  assert.equal(exprText(elif.cond), '$rm == "BYE"');
});

test("parser: braceless if, switch with fallthrough and default, while, return(expr)", () => {
  const r = one(`if (!is_method("REGISTER|SUBSCRIBE"))\n\tsetflag(FLT_DIALOG);\nswitch ($retcode) {\n case -2:\n case -1:\n  route(A);\n  break;\n case 0:\n  exit;\n default:\n  xlog("x");\n}\nwhile ($var(i) < 3) { $var(i) = $var(i) + 1; }\nreturn(-1);`);
  const [a, b, c, d] = r.body;
  assert.equal(a.k, "if");
  assert.equal((a as IfStmt).then[0].k, "call");
  const sw = b as SwitchStmt;
  assert.equal(sw.k, "switch");
  assert.deepEqual(
    sw.cases.map((x) => (x.isDefault ? "default" : x.value)),
    ["-2", "-1", "0", "default"],
  );
  assert.equal(sw.cases[0].body.length, 0);
  assert.equal(sw.cases[1].body[0].k, "route");
  assert.equal(c.k, "while");
  assert.equal(d.k, "return");
});

test("parser: all route kinds, event route names with colons, modparams", () => {
  const p = parse(`modparam("rtimer", "exec", "timer=T;route=PING")\nrequest_route { route(PING); }\nroute { exit; }\nfailure_route[F] { }\nonreply_route { }\nonreply_route[R] { }\nbranch_route[B] { }\nevent_route[htable:expired:natping] { }\nroute["Q"] { }`);
  assert.deepEqual(
    p.routes.map((r) => r.id),
    ["request_route:", "request_route:", "failure_route:F", "onreply_route:", "onreply_route:R", "branch_route:B", "event_route:htable:expired:natping", "route:Q"],
  );
  assert.equal(p.modparams[0].value, "timer=T;route=PING");
});

test("parser never throws: junk becomes unparsed and parsing continues", () => {
  const r = one(`@@@ weird ;\nfoo bar baz;\nt_relay();\n}}} extra`);
  const kinds = r.body.map((s) => s.k);
  assert.ok(kinds.includes("unparsed"));
  assert.ok(kinds.includes("call"));
  assert.doesNotThrow(() => parse("route[X] { if ( { ; } } } ((( "));
  assert.doesNotThrow(() => parse(""));
});

test("preprocessor: ifdef/ifndef/else/nesting, includes, commented defines", () => {
  const files = {
    "main.cfg": `import_file "site.cfg"\n#!ifdef WITH_A\n#!define A_ON 1\n#!else\n#!define A_OFF 1\n#!endif\n#!ifndef WITH_B\n#!ifdef WITH_A\n#!define NESTED 1\n#!endif\n#!endif\ninclude_file "route/r.cfg"`,
    "site.cfg": `#!define WITH_A\n##!define WITH_B\n#!substdef "/MYPORT/5060/g"`,
    "route/r.cfg": `route[R] {\n#!ifdef WITH_B\n\tx();\n#!endif\n\ty();\n}`,
  };
  const pre = preprocess(files, "main.cfg");
  assert.deepEqual(pre.order, ["main.cfg", "site.cfg", "route/r.cfg"]);
  const d = (n: string) => pre.defines.get(n);
  assert.equal(d("WITH_A")?.active, true);
  assert.equal(d("A_ON")?.active, true);
  assert.equal(d("A_OFF")?.active, false);
  assert.equal(d("NESTED")?.active, true);
  assert.equal(d("WITH_B")?.active, false);
  assert.deepEqual(d("WITH_B")?.commentedAt, { file: "site.cfg", line: 2 });
  assert.equal(d("MYPORT")?.value, "5060");
  const r = pre.files.get("route/r.cfg")!;
  assert.equal(r.lines[2].active, false);
  assert.equal(r.lines[4].active, true);
  assert.deepEqual(
    r.regions.map((x) => [x.line, x.endLine, x.guard]),
    [[3, 3, "WITH_B"]],
  );
  const m = pre.files.get("main.cfg")!;
  assert.deepEqual(
    m.regions.map((x) => x.guard),
    ["not WITH_A"],
  );
});

test("model: inactive branches are kept, greyed, at their place", () => {
  const m = analyze({
    component: "pcscf",
    entry: "k.cfg",
    files: { "k.cfg": `#!define WITH_X\nrequest_route {\n\ta();\n#!ifdef WITH_Y\n\tb();\n\tc();\n#!else\n\td();\n#!endif\n#!ifdef WITH_X\n\te();\n#!endif\n}` },
  });
  const r = m.byId.get("request_route:")!;
  assert.deepEqual(
    r.body.map((s) => (s.k === "inactive" ? `inactive(${s.guard}:${s.body.length})` : s.k === "call" ? s.name : s.k)),
    ["a", "inactive(WITH_Y:2)", "d", "e"],
  );
  const e = r.body[3];
  assert.deepEqual(e.guards, ["WITH_X"]);
  const d = r.body[2];
  assert.deepEqual(d.guards, ["not WITH_Y"]);
});

test("cfg: decisions get yes/no edges, terminals stop the flow, steps are grouped", () => {
  const m = analyze({ component: "pcscf", entry: "k.cfg", files: { "k.cfg": `request_route {\n\ta();\n\t$var(x) = 1;\n\tif (is_method("INVITE")) {\n\t\tsl_send_reply("403", "No");\n\t\texit;\n\t}\n\troute(R);\n\tt_relay();\n}\nroute[R] { return; }` } });
  const g = routeGraph(m, m.byId.get("request_route:")!);
  const kinds = g.nodes.map((n) => n.kind);
  assert.deepEqual(kinds, ["start", "action", "decision", "reply", "exit", "call", "relay", "end"]);
  const action = g.nodes[1];
  assert.equal(action.items.length, 2);
  const dec = g.nodes[2];
  const out = g.edges.filter((e) => e.source === dec.id).map((e) => e.label);
  assert.deepEqual(out.sort(), ["no", "yes"]);
  const exit = g.nodes[4];
  assert.equal(g.edges.filter((e) => e.source === exit.id).length, 0);
  assert.equal(g.nodes[3].tone, "err");
  assert.equal(g.nodes[5].target, "route:R");
});

test("cfg: switch fallthrough labels and while loops", () => {
  const m = analyze({ component: "pcscf", entry: "k.cfg", files: { "k.cfg": `route[S] {\n\tswitch ($retcode) {\n\t\tcase -2:\n\t\tcase -1:\n\t\t\ta();\n\t\t\tbreak;\n\t\tcase 1:\n\t\t\tb();\n\t}\n\twhile ($var(i) < 2) { $var(i) = $var(i) + 1; }\n}` } });
  const g = routeGraph(m, m.byId.get("route:S")!);
  const sw = g.nodes.find((n) => n.kind === "switch")!;
  const labels = g.edges.filter((e) => e.source === sw.id).map((e) => e.label);
  assert.deepEqual(labels, ["-2, -1", "1", "no match"]);
  const loop = g.nodes.find((n) => n.kind === "loop")!;
  assert.ok(g.edges.some((e) => e.target === loop.id && e.kind === "loop"));
  assert.ok(g.edges.some((e) => e.source === loop.id && e.label === "done"));
});

test("overview: calls, handler registrations, async resumes and entry points", () => {
  const m = analyze({
    component: "icscf",
    entry: "k.cfg",
    files: {
      "k.cfg": `modparam("rtimer", "timer", "name=T;interval=30;mode=1;")\nmodparam("rtimer", "exec", "timer=T;route=PING")\nrequest_route {\n\troute(A);\n\tt_on_reply("A_reply");\n\tt_on_failure("A_fail");\n\tif (!I_perform_location_information_request("LIR", "0")) { exit; }\n}\nroute[A] { }\nroute[LIR] { }\nroute[PING] { }\nonreply_route[A_reply] { }\nfailure_route[A_fail] { }\nevent_route[xhttp:request] { }`,
    },
  });
  const g = overviewGraph(m);
  const edge = (s: string, t: string) => g.edges.find((e) => e.source === s && e.target === t)?.kind;
  assert.equal(edge("request_route:", "route:A"), "call");
  assert.equal(edge("request_route:", "onreply_route:A_reply"), "reply");
  assert.equal(edge("request_route:", "failure_route:A_fail"), "failure");
  assert.equal(edge("request_route:", "route:LIR"), "async");
  assert.equal(edge("entry:sip", "request_route:"), "entry");
  assert.equal(edge("entry:event_route:xhttp:request", "event_route:xhttp:request"), "entry");
  const timer = g.nodes.find((n) => n.id === "entry:mp:rtimer:PING");
  assert.equal(timer?.title, "Timer: every 30 s");
});

test("humanize: common idioms read as words", () => {
  assert.equal(humanCond(cond(`is_method("INVITE") && !has_totag()`)), "method is INVITE and no To-tag (initial request)");
  assert.equal(humanCond(cond(`!is_method("REGISTER|SUBSCRIBE")`)), "method is not REGISTER or SUBSCRIBE");
  assert.equal(humanCond(cond(`$rm == "BYE"`)), "method is BYE");
  assert.equal(humanCond(cond(`is_present_hf("Security-Client")`)), "has a Security-Client header");
  assert.equal(humanCond(cond(`isflagset(FLT_MOBILE_ORIG)`)), "flag FLT_MOBILE_ORIG is set");
  assert.equal(humanCond(cond(`$si == "10.0.0.1"`)), 'source IP is "10.0.0.1"');
  assert.equal(humanCond(cond(`$Rp == 5060`)), "local port it arrived on is 5060");
  assert.equal(humanCond(cond(`uri == myself`)), "Request-URI is this server");
  assert.equal(humanCond(cond(`loose_route()`)), "Route header pointed here (loose_route)");
  assert.equal(humanCond(cond(`t_check_trans()`)), "matches an existing transaction");
  assert.equal(humanCond(cond(`!(a() && b())`)), "a() fails or b() fails");
  assert.equal(humanCond(cond(`$var(x) == $null`)), "var x is empty");
});

test("follow: decides method and dialog checks, keeps the rest neutral", () => {
  const m = analyze({
    component: "pcscf",
    entry: "k.cfg",
    files: {
      "k.cfg": `request_route {\n\tif (is_method("CANCEL")) { t_relay(); exit; }\n\tif (has_totag()) { route(INDLG); exit; }\n\tif (lookup_something()) { xlog("x"); }\n\tif (is_method("REGISTER")) { route(REG); exit; }\n\tsetflag(FLT_MO);\n\tif (isflagset(FLT_MO)) { route(MO); }\n\tt_relay();\n}\nroute[INDLG] { }\nroute[REG] { }\nroute[MO] { if (!pcscf_is_registered("x")) { sl_send_reply("403", "No"); exit; } }`,
    },
  });
  const sc = SCENARIOS.find((s) => s.id === "invite-mo")!;
  const f = follow(m, sc);
  const ifs: IfStmt[] = [];
  walk(m.byId.get("request_route:")!.body, (s: Stmt) => s.k === "if" && ifs.push(s));
  assert.deepEqual(
    ifs.map((s) => f.decided.get(s.id)),
    ["no", "no", null, "no", "yes"],
  );
  assert.equal(f.routes.get("route:MO"), "path");
  assert.equal(f.routes.has("route:REG"), false);
  assert.match(f.outcome, /relayed/);
  const bye = follow(m, SCENARIOS.find((s) => s.id === "bye-mo")!);
  assert.equal(bye.routes.get("route:INDLG"), "path");
});
