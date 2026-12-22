// Run: npm --prefix web test. The High availability page's logic: tabs, the
// takeover answer, the picture, the pairing wizards' checks, confirmations,
// history filters and the coverage of the field explanations.
import { test } from "node:test";
import assert from "node:assert/strict";
import type { HAStatusLike } from "./ha.ts";
import {
  ALERT_HELP,
  coreModel,
  coreWire,
  durationText,
  fileSyncView,
  nodeRoles,
  LEAVE_PHRASE,
  leaveOutcome,
  unfinishedTakeOut,
  liveJoin,
  HA_FIELD_HELP,
  blockingCheck,
  countdown,
  eventTone,
  filterEvents,
  fieldHelp,
  fingerprintsMatch,
  settingsReview,
  forceReleasePhrase,
  formatCode,
  haTabs,
  holderTone,
  maintenanceReason,
  normCode,
  normFingerprint,
  offerStateText,
  pairFormErrors,
  peerAddressError,
  pairPicture,
  pairDiagramModel,
  pairNotices,
  replicationView,
  peerSilentNow,
  progressView,
  settingsFieldKeys,
  takeoverView,
  typedOK,
  validateHASearch,
  DISSOLVE_PHRASE,
  type PairForm,
} from "./hapage.ts";

const now = Date.parse("2026-01-02T03:04:05Z");
const ago = (s: number) => new Date(now - s * 1000).toISOString();

function status(over: Partial<HAStatusLike> = {}, peer: Partial<HAStatusLike["peer"]> = {}): HAStatusLike {
  return {
    node: "a",
    role: "active",
    term: 3,
    cost: 59997,
    data_term: 3,
    served_term: 3,
    maintenance: false,
    isolated: false,
    updated: ago(1),
    routing: {
      known: true,
      attached: true,
      upstream: "198.51.100.1",
      exclusive: true,
      peer_routed: true,
      peer_holds: false,
      own_cost: 59997,
      floating: ["203.0.113.10", "203.0.113.11"],
    },
    health: { ok: true },
    position: { mariadb: "bin.000003:120", mongo: ago(1) },
    eligible: false,
    watchdog: { feeding: true, softdog: "armed" },
    peer: {
      node: "b",
      role: "standby",
      term: 3,
      data_term: 3,
      management: "198.51.100.11",
      seen_link: ago(1),
      seen_mgmt: ago(1),
      bad_mac: false,
      lost: false,
      attached: true,
      eligible: true,
      caught_up: true,
      identity_ok: true,
      position: { mariadb: "bin.000003:120", mongo: ago(1) },
      health: { ok: true },
      ...peer,
    },
    last_transition: { from: "promoting", to: "active", at: ago(600), reason: "promoted" },
    ...over,
  };
}

test("a single node shows Overview, Pairing and History; a pair all five tabs", () => {
  assert.deepEqual(haTabs(false), ["overview", "pairing", "history"]);
  assert.deepEqual(haTabs(true), ["overview", "actions", "pairing", "settings", "history"]);
  assert.deepEqual(validateHASearch({ tab: "pairing" }), { tab: "pairing" });
  assert.deepEqual(validateHASearch({ tab: "nope" }), {});
});

test("takeover: a healthy pair can, and every reason it cannot is listed", () => {
  assert.equal(takeoverView(status(), now).ok, true);
  const t = takeoverView(status({}, { caught_up: false, attached: false }), now);
  assert.equal(t.ok, false);
  assert.ok(t.reasons.some((r) => r.includes("behind")));
  assert.ok(t.reasons.some((r) => r.includes("not attached")));
  const silent = takeoverView(status({}, { seen_link: ago(30), seen_mgmt: ago(40) }), now);
  assert.deepEqual(silent.reasons, ["the standby is not heard on either heartbeat path"]);
  const maint = takeoverView(status({ maintenance: true }), now);
  assert.ok(maint.reasons[0].startsWith("maintenance mode is on"));
  const standby = takeoverView(status({ role: "standby", eligible: false, not_eligible: "data term behind" }), now);
  assert.deepEqual(standby.reasons, ["data term behind"]);
  const fault = takeoverView(status({ role: "fault", eligible: false }), now);
  assert.ok(fault.reasons.includes("this node is in FAULT"));
  // Said once, when the eligibility already names the fault.
  const fault2 = takeoverView(status({ role: "fault", eligible: false, not_eligible: "the node is in FAULT" }), now);
  assert.deepEqual(fault2.reasons, ["the node is in FAULT"]);
});

test("the peer is silent when neither path was heard within 10 s", () => {
  assert.equal(peerSilentNow(status(), now), false);
  assert.equal(peerSilentNow(status({}, { seen_link: ago(95), seen_mgmt: ago(95) }), now), true);
  assert.equal(peerSilentNow(status({}, { seen_link: "0001-01-01T00:00:00Z", seen_mgmt: "0001-01-01T00:00:00Z" }), now), true);
  assert.equal(peerSilentNow(status({}, { seen_link: ago(95), seen_mgmt: ago(3) }), now), false);
});

test("the picture shows who announces the service addresses", () => {
  const p = pairPicture(status());
  assert.equal(p.holder, "self");
  assert.deepEqual(p.addresses, ["203.0.113.10", "203.0.113.11"]);
  assert.equal(p.peer.id, "b");
  const both = pairPicture(status({ routing: { ...status().routing, peer_holds: true, peer_cost: 59998 } }));
  assert.equal(both.holder, "both");
  assert.equal(holderTone(both.holder, false), "err");
  const none = pairPicture(status({ routing: { ...status().routing, own_cost: 0 } }));
  assert.equal(none.holder, "none");
  assert.equal(holderTone("none", true), "warn");
  const foreign = pairPicture(status({ routing: { ...status().routing, foreign: ["198.51.100.99"] } }));
  assert.equal(foreign.holder, "foreign");
  // A standby that reads no floating set falls back to its local addresses.
  const local = pairPicture(status({ routing: { ...status().routing, floating: undefined, local: ["203.0.113.10"] } }));
  assert.deepEqual(local.addresses, ["203.0.113.10"]);
});

test("join codes and fingerprints read as typed", () => {
  assert.equal(formatCode("ABCDEFGH12345678JKMN"), "ABCD-EFGH-1234-5678-JKMN");
  assert.equal(normCode("abcd-efgh-1234-5678-jkmn"), "ABCDEFGH12345678JKMN");
  assert.equal(normCode("ABCD EFGH IL0O 5678 JKMN"), "ABCDEFGH11005678JKMN");
  assert.equal(normCode("short"), "");
  assert.equal(normCode("ABCDEFGH12345678JKMU"), ""); // U is not Crockford
  const fp = "ab".repeat(32);
  assert.equal(normFingerprint(fp), Array(32).fill("AB").join(":"));
  assert.ok(fingerprintsMatch(fp, Array(32).fill("ab").join(":")));
  assert.ok(!fingerprintsMatch(fp, "cd".repeat(32)));
  assert.ok(!fingerprintsMatch("", ""));
  assert.equal(countdown(new Date(now + 65_000).toISOString(), now), "1:05");
  assert.equal(countdown(new Date(now - 1000).toISOString(), now), "expired");
});

const goodForm = (): PairForm => ({
  peer_address: "198.51.100.11",
  fingerprint: "AB".repeat(32),
  code: "ABCD-EFGH-1234-5678-JKMN",
  upstream_rid: "198.51.100.1",
  own: { management: "198.51.100.10", transit: "203.0.113.2", loopback: "203.0.113.30", link: "203.0.113.40" },
  peer: { management: "198.51.100.11", transit: "203.0.113.3", loopback: "203.0.113.31", link: "203.0.113.41" },
});

test("the joining node's address is an IPv4 address the node will probe", () => {
  assert.equal(peerAddressError(" 198.51.100.11 "), undefined);
  for (const [v, want] of [
    ["", /required/],
    ["198.51.100.11:8443", /port/],
    ["node-b.example.net", /IPv4/],
    ["https://198.51.100.11/", /IPv4/],
    ["0.0.0.0", /unspecified/],
    ["127.0.0.1", /loopback/],
    ["169.254.1.1", /link-local/],
    ["224.0.0.5", /multicast/],
    ["239.255.255.250", /multicast/],
    ["255.255.255.255", /broadcast/],
  ] as const) {
    assert.match(peerAddressError(v) ?? "", want, v);
  }
});

test("the Make a pair form checks every field before sending", () => {
  assert.deepEqual(pairFormErrors(goodForm(), "pair"), {});
  const f = goodForm();
  f.peer.link = f.own.link;
  f.own.transit = "not-an-ip";
  f.fingerprint = "AB:CD";
  f.code = "x";
  f.peer_address = "https://198.51.100.11/";
  const e = pairFormErrors(f, "pair");
  assert.match(e["peer.link"], /Also used for own.link/);
  assert.equal(e["own.transit"], "An IPv4 address.");
  assert.ok(e.fingerprint && e.code && e.peer_address);
  const g = goodForm();
  g.upstream_rid = g.own.loopback;
  assert.ok(pairFormErrors(g, "pair").upstream_rid);
  // Replace asks no addresses: the pair keeps its own.
  const r = goodForm();
  r.own.link = "";
  r.upstream_rid = "";
  assert.deepEqual(pairFormErrors(r, "replace"), {});
});

test("a failed check blocks the pairing, a warning does not", () => {
  assert.equal(blockingCheck([{ name: "a", ok: true }, { name: "b", ok: false, warning: true }]), null);
  assert.equal(blockingCheck([{ name: "a", ok: false }])?.name, "a");
  assert.equal(blockingCheck(undefined), null);
});

test("progress sums the steps up", () => {
  const v = progressView({
    kind: "join",
    state: "running",
    steps: [
      { name: "one", state: "done" },
      { name: "two", state: "running" },
      { name: "three", state: "pending" },
    ],
  });
  assert.equal(v.done, 1);
  assert.equal(v.total, 3);
  assert.equal(v.pct, 33);
  assert.equal(v.current?.name, "two");
  assert.equal(progressView(null).total, 0);
  assert.equal(offerStateText("burnt").tone, "err");
});

test("typed confirmations", () => {
  assert.equal(forceReleasePhrase("a"), "release node a");
  assert.ok(typedOK("  Release Node A ", forceReleasePhrase("a")));
  assert.ok(!typedOK("release node b", forceReleasePhrase("a")));
  assert.ok(typedOK("dissolve the pair", DISSOLVE_PHRASE));
});

test("history filters by kind and text", () => {
  const ev = [
    { at: ago(1), kind: "role", level: "warning", title: "standby → promoting", detail: "peer lost" },
    { at: ago(2), kind: "alert", level: "critical", title: "no standby", key: "pair-degraded" },
    { at: ago(3), kind: "alert_cleared", level: "info", title: "cleared: pair-degraded", key: "pair-degraded" },
    { at: ago(4), kind: "action", level: "info", title: "ha.maintenance", actor: "pat", data: { on: true, reason: "upgrade" } },
  ];
  assert.equal(filterEvents(ev, "all", "").length, 4);
  assert.equal(filterEvents(ev, "alert", "").length, 2);
  assert.equal(filterEvents(ev, "role", "").length, 1);
  assert.equal(filterEvents(ev, "all", "PAT").length, 1);
  assert.equal(filterEvents(ev, "all", "degraded").length, 2);
  assert.equal(eventTone(ev[1]), "err");
  assert.equal(eventTone(ev[2]), "ok");
  assert.equal(maintenanceReason(ev), "upgrade");
  assert.equal(maintenanceReason([{ ...ev[3], data: { on: false, reason: "done" } }]), "");
});

test("every field the page shows is explained", () => {
  // A settings body as GET /ha/settings returns it.
  const body = {
    paired: true,
    node: {
      hostname: "core-a",
      paired: true,
      interfaces: [],
      self: { id: "a", hostname: "core-a", management: "", transit: "", loopback: "", link: "", wireguard_public_key: "" },
      peer: { id: "b", hostname: "core-b", management: "", transit: "", loopback: "", link: "", wireguard_public_key: "" },
      upstream_rid: "198.51.100.1",
      transit_bfd: false,
    },
    peer_reported: { known: true, upstream_rid: "198.51.100.1", transit_bfd: false },
    routing_bfd: { interface: "eth1", ospf: true, enabled: true, rx_ms: 300, tx_ms: 300, multiplier: 3, effective: false },
    heartbeat_paths: [{ id: "link" }, { id: "management" }],
    pair_link: { interface: "ha0", port: 51844, local: "", peer: "", carries: "" },
    timers: [],
    files: [],
    alert_delivery: { channels: [], where: [] },
  };
  const missing = settingsFieldKeys(body).filter((k) => !fieldHelp(k));
  assert.deepEqual(missing, []);
  // The pairing form.
  const form = goodForm();
  const formKeys = ["peer_address", "fingerprint", "code", "upstream_rid", ...["own", "peer"].flatMap((s) => Object.keys(form.own).map((k) => `${s}.${k}`))];
  assert.deepEqual(
    formKeys.filter((k) => !fieldHelp(k)),
    [],
  );
  // No explanation is a stub.
  for (const [k, v] of Object.entries(HA_FIELD_HELP)) assert.ok(v.length >= 20, `${k} is not explained`);
  // Every controller alert key has its explanation.
  for (const k of [
    "archive-failed", "data-behind", "floating-outside-active", "implausible-cost", "override-routing", "peer-cost", "reseed-archived", "sysrq",
    "bad-peer", "clock", "dr-not-upstream", "foreign-holder", "identity", "isolated", "maintenance-long", "own-cost", "pair-degraded",
    "peer-silent-routed", "reboot-loop", "term-high", "waiting-routers", "watchdog", "heartbeat-path", "replication",
  ])
    assert.ok(ALERT_HELP[k], `alert ${k} is not explained`);
});

test("settingsReview works from the reviewed snapshot: applied stays applied after the settings refresh", () => {
  const step = { name: "Set transit_bfd", state: "done" };
  const done = { kind: "transit-bfd", state: "done", steps: [step] };
  const dry = { kind: "transit-bfd", state: "done", dry_run: true, steps: [step] };
  const reviewed = [{ key: "transit_bfd" }];
  // Opened: the dry run is still running.
  assert.deepEqual(settingsReview(reviewed, {}, {}, true), { planFailed: false, applied: false, canApply: false });
  // Planned: Apply is offered.
  assert.deepEqual(settingsReview(reviewed, { transit_bfd: dry }, {}, false), { planFailed: false, applied: false, canApply: true });
  // Applied: the refreshed settings have no change left, but the snapshot still says applied, and Apply is gone.
  assert.deepEqual(settingsReview(reviewed, { transit_bfd: dry }, { transit_bfd: done }, false), { planFailed: false, applied: true, canApply: false });
  // A refused dry run blocks Apply.
  const refused = { kind: "upstream", state: "failed", steps: [{ name: "Check the router", state: "failed" }] };
  assert.deepEqual(settingsReview([{ key: "upstream" }], { upstream: refused }, {}, false), { planFailed: true, applied: false, canApply: false });
  assert.equal(settingsReview([{ key: "upstream" }], { upstream: new Error("503") }, {}, false).canApply, false);
  // A failed apply is not applied.
  assert.equal(settingsReview(reviewed, { transit_bfd: dry }, { transit_bfd: { ...done, state: "failed" } }, false).applied, false);
  // Nothing reviewed: nothing to apply.
  assert.deepEqual(settingsReview([], {}, {}, false), { planFailed: false, applied: false, canApply: false });
});

test("leaveOutcome: checked, left, needs force, refused", () => {
  const steps = [{ name: "Check this node and the peer", state: "done", notes: [] }];
  assert.equal(leaveOutcome({ progress: { kind: "leave", state: "done", dry_run: true, steps }, needs_force: false }).kind, "ready");
  assert.equal(leaveOutcome({ progress: { kind: "leave", state: "done", steps }, needs_force: false }).kind, "done");
  const f = leaveOutcome({
    progress: { kind: "leave", state: "failed", steps, error: "step 1 (Check this node and the peer): leaving needs --force: node a answers on neither path" },
    needs_force: true,
  });
  assert.deepEqual(f, { kind: "force", text: "node a answers on neither path" });
  const r = leaveOutcome({ progress: { kind: "leave", state: "failed", steps, error: "step 1 (Check this node and the peer): this node is active" }, needs_force: false });
  assert.deepEqual(r, { kind: "refused", text: "this node is active" });
  assert.equal(typedOK(" Leave the Pair ", LEAVE_PHRASE), true);
});

test("unfinishedTakeOut: the newest dissolve or leave whose marker stayed", () => {
  assert.equal(unfinishedTakeOut([{ kind: "leave", unfinished: true }, { kind: "dissolve" }]), "leave");
  assert.equal(unfinishedTakeOut([{ kind: "data" }, { kind: "dissolve", unfinished: true }]), "dissolve");
  assert.equal(unfinishedTakeOut([{ kind: "data", unfinished: true }, { kind: "leave" }]), "");
  assert.equal(unfinishedTakeOut([]), "");
  assert.equal(unfinishedTakeOut(null), "");
});

test("liveJoin: a finished join (the node left since) does not block a new code", () => {
  assert.equal(liveJoin({ state: "done" }), "");
  assert.equal(liveJoin({ state: "idle" }), "");
  assert.equal(liveJoin(null), "");
  assert.equal(liveJoin({ state: "running" }), "running");
  assert.equal(liveJoin({ state: "failed" }), "failed");
});

test("pairDiagramModel puts node a left and the addresses on the announcing node", () => {
  const m = pairDiagramModel(status());
  assert.equal(m.nodes[0].id, "a");
  assert.equal(m.nodes[0].self, true);
  assert.equal(m.nodes[0].holds, true);
  assert.equal(m.nodes[1].holds, false);
  assert.deepEqual(m.nodes[1].addresses, []);
  assert.equal(m.holderTone, "ok");
  assert.match(m.holderWords, /node a/);
  // node b's own view: itself on the right
  const b = pairDiagramModel(status({ node: "b", role: "standby", routing: { ...status().routing, own_cost: 0, peer_holds: true, peer_cost: 59997 } }, { node: "a" }));
  assert.equal(b.nodes[0].id, "a");
  assert.equal(b.nodes[0].self, false);
  assert.equal(b.nodes[0].holds, true);
  assert.equal(b.nodes[1].self, true);
});

test("pairDiagramModel flags a double or missing announcement", () => {
  const both = pairDiagramModel(status({ routing: { ...status().routing, peer_holds: true, peer_cost: 59998 } }));
  assert.equal(both.holderTone, "err");
  assert.equal(both.nodes[0].holdsOk, false);
  const none = pairDiagramModel(status({ maintenance: true, routing: { ...status().routing, own_cost: 0, peer_holds: false } }));
  assert.equal(none.holderTone, "warn");
  assert.match(none.holderWords, /no node/);
  const foreign = pairDiagramModel(status({ routing: { ...status().routing, foreign: ["203.0.113.9"] } }));
  assert.match(foreign.holderWords, /203\.0\.113\.9/);
});

test("pairDiagramModel carries each node's /32, ha0 and management addresses by node id", () => {
  const ids = [
    { id: "a", loopback: "192.0.2.10", link: "10.99.0.1", management: "198.51.100.1" },
    { id: "b", loopback: "192.0.2.11", link: "10.99.0.2", management: "198.51.100.2" },
  ];
  const m = pairDiagramModel(status(), ids);
  assert.equal(m.nodes[0].loopback, "192.0.2.10");
  assert.equal(m.nodes[0].link, "10.99.0.1");
  assert.equal(m.nodes[0].management, "198.51.100.1");
  assert.equal(m.nodes[1].link, "10.99.0.2");
  // without identities the addresses are empty, never invented
  assert.equal(pairDiagramModel(status()).nodes[0].loopback, "");
});

test("pairNotices calls out failover, a lost peer, maintenance, ineligibility and isolation", () => {
  assert.deepEqual(pairNotices(status()), []);
  const f = pairNotices(status({ action: { kind: "promote", started: "", deadline: "", reason: "peer silent" } }));
  assert.equal(f[0].tone, "warn");
  assert.match(f[0].text, /Failover in progress: promote \(peer silent\)/);
  const lost = pairNotices(status({}, { lost: true }));
  assert.equal(lost[0].tone, "err");
  assert.match(lost[0].text, /Peer lost/);
  assert.match(pairNotices(status({ maintenance: true }))[0].text, /Maintenance/);
  const inel = pairNotices(status({ role: "standby", eligible: false, not_eligible: "mongo behind" }));
  assert.match(inel[0].text, /cannot take over: mongo behind/);
  assert.match(pairNotices(status({ isolated: true }))[0].text, /Isolated/);
  assert.equal(pairDiagramModel(status({ maintenance: true })).notices.length, 1);
});

test("replicationView is live while a heartbeat is fresh and unknown once the peer is silent", () => {
  const now = Date.parse("2026-01-01T00:10:00Z");
  const ago = (n: number) => new Date(now - n * 1000).toISOString();
  const live = replicationView(status({}, { seen_link: ago(1), seen_mgmt: ago(2), lost: false }), now);
  assert.equal(live.stale, false);
  assert.match(live.lines.join(" "), /in step|differ|no position/);
  // one path still heard: still live
  assert.equal(replicationView(status({}, { seen_link: ago(40), seen_mgmt: ago(2) }), now).stale, false);
  // both silent: unknown, with the last known state and its age
  const silent = replicationView(status({}, { seen_link: ago(40), seen_mgmt: ago(45) }), now);
  assert.equal(silent.stale, true);
  assert.match(silent.lines[1], /^last known: /);
  assert.match(silent.lines[silent.lines.length - 1], /heard 40 s ago/);
  // lost flag alone
  assert.equal(replicationView(status({}, { lost: true, seen_link: ago(1), seen_mgmt: ago(1) }), now).stale, true);
  assert.match(replicationView(status({}, { lost: true, seen_link: "", seen_mgmt: "" }), now).lines.at(-1) ?? "", /never heard/);
});

/* ------------------------------------------------------------ linked packet core */

const NOW = Date.parse("2026-12-21T12:00:00Z");
const iso = (secAgo: number) => new Date(NOW - secAgo * 1000).toISOString();
const nb = (address: string, over = {}) => ({ address, remote_as: 65010, state: "Established", up_seconds: 7440, sent: 3, received: 1, ...over });
const down = { state: "Active", up_seconds: 0, sent: 0, received: 0, reset_cause: "Hold timer expired" };
const coreNodes = [
  { node: "a", hostname: "core-a", base_url: "https://192.0.2.50:8443", role: "active", answered_last: true, serving: true, bgp_address: "203.0.113.5" },
  { node: "b", hostname: "core-b", base_url: "https://192.0.2.51:8443", role: "standby", answered_last: false, serving: false, bgp_address: "203.0.113.6" },
];
const imsNode = (node: string, sessions: ReturnType<typeof nb>[], over = {}) => ({ node, reported: true, sessions, ...over });
const coreBody = (nodes: ReturnType<typeof imsNode>[], over = {}) => ({ paired: true, linked: true, core_pair: true, core_asn: 65010, core: coreNodes, nodes, ...over });
const ROLES = { a: "active", b: "standby" };
const full = () => [
  imsNode("a", [nb("203.0.113.5", { core_node: "a" }), nb("203.0.113.6", { core_node: "b" })]),
  imsNode("b", [nb("203.0.113.5", { core_node: "a" }), nb("203.0.113.6", { core_node: "b" })]),
];

test("durationText", () => {
  assert.equal(durationText(5), "5 s");
  assert.equal(durationText(125), "2 min");
  assert.equal(durationText(7440), "2 h 4 min");
  assert.equal(durationText(7200), "2 h");
  assert.equal(durationText(90000), "1 d 1 h");
});

test("coreWire: established, down, no neighbor, not reported", () => {
  const up = coreWire("a", "a", nb("203.0.113.5"), { reported: true });
  assert.deepEqual([up.tone, up.dashed, up.up], ["ok", false, true]);
  assert.equal(up.line1, "BGP up 2 h 4 min");
  assert.equal(up.line2, "announcing 3 prefixes · learning 1 prefix");
  assert.match(up.hover, /sent 3, received 1 prefixes/);
  const quiet = coreWire("a", "a", nb("203.0.113.5", { sent: 0, received: 0 }), { reported: true });
  assert.equal(quiet.line2, "announcing nothing");
  const d = coreWire("b", "a", nb("203.0.113.5", down), { reported: true });
  assert.deepEqual([d.tone, d.dashed, d.up], ["err", true, false]);
  assert.equal(d.line1, "BGP down (Active)");
  assert.match(d.hover, /last reset: Hold timer expired/);
  const none = coreWire("b", "a", undefined, { reported: true });
  assert.deepEqual([none.tone, none.line1], ["neutral", "no BGP neighbor"]);
  const unk = coreWire("b", "a", undefined, { reported: false, detail: "not reachable: timeout" });
  assert.deepEqual([unk.tone, unk.dashed], ["neutral", true]);
  assert.match(unk.line2, /timeout/);
});

test("coreModel: a healthy pair against a core pair is four green wires, no warnings", () => {
  const m = coreModel(coreBody(full()), ROLES)!;
  assert.equal(m.linked, true);
  assert.equal(m.pair, true);
  assert.equal(m.warnings.length, 0);
  assert.deepEqual(m.wires.map((w) => `${w.ims}>${w.core}:${w.tone}`), ["a>a:ok", "a>b:ok", "b>a:ok", "b>b:ok"]);
  assert.deepEqual(m.nodes.map((n) => [n.node, n.serving, n.answeredLast]), [["a", true, true], ["b", false, false]]);
  assert.equal(m.rows.length, 4);
  assert.equal(m.asn, 65010);
});

test("coreModel: sessions are matched by the loopback when the core node is not named", () => {
  const body = coreBody([imsNode("a", [nb("203.0.113.6")]), imsNode("b", [])]);
  const m = coreModel(body, ROLES)!;
  assert.equal(m.wires.find((w) => w.ims === "a" && w.core === "b")?.tone, "ok");
  assert.equal(m.wires.find((w) => w.ims === "a" && w.core === "a")?.tone, "neutral");
});

test("coreModel: only the active IMS node's session to the serving core node warns", () => {
  // A standby IMS node, or a standby core node, down: red wire, no banner.
  const sbIms = coreModel(coreBody([full()[0], imsNode("b", [nb("203.0.113.5", { ...down, core_node: "a" }), nb("203.0.113.6", { core_node: "b" })])]), ROLES)!;
  assert.equal(sbIms.wires.find((w) => w.ims === "b" && w.core === "a")?.tone, "err");
  assert.equal(sbIms.warnings.length, 0);
  const sbCore = coreModel(coreBody([imsNode("a", [nb("203.0.113.5", { core_node: "a" }), nb("203.0.113.6", { ...down, core_node: "b" })]), full()[1]]), ROLES)!;
  assert.equal(sbCore.warnings.length, 0);
  // The active IMS node to the serving core node down: a banner.
  const act = coreModel(coreBody([imsNode("a", [nb("203.0.113.5", { ...down, core_node: "a" }), nb("203.0.113.6", { core_node: "b" })]), full()[1]]), ROLES)!;
  assert.equal(act.warnings.length, 1);
  assert.match(act.warnings[0].text, /IMS node a's BGP session to the serving core node a is down/);
  // After an IMS switchover the warning follows the active node.
  const flipped = coreModel(coreBody([imsNode("a", [nb("203.0.113.5", { ...down, core_node: "a" })]), full()[1]]), { a: "standby", b: "active" })!;
  assert.equal(flipped.warnings.length, 0);
  // The serving core node moved: the warning follows it.
  const moved = coreModel(coreBody(full(), { core: [{ ...coreNodes[0], serving: false, role: "standby" }, { ...coreNodes[1], serving: true, role: "active" }] }), ROLES)!;
  assert.equal(moved.warnings.length, 0);
});

test("coreModel: an unreadable active node warns, and so does a failing link call", () => {
  const body = coreBody([imsNode("a", [], { reported: false, detail: "bgpd is not running" }), full()[1]], { last_error: "core unreachable" });
  const m = coreModel(body, ROLES)!;
  assert.equal(m.warnings.length, 2);
  assert.match(m.warnings[0].text, /cannot be read: bgpd is not running/);
  assert.match(m.warnings.at(-1)!.text, /core unreachable/);
});

test("coreModel: a single core and a single IMS node", () => {
  const single = { paired: false, linked: true, core_pair: false, core: [{ node: "", base_url: "https://192.0.2.50:8443", answered_last: true, serving: true, bgp_address: "203.0.113.5" }], nodes: [imsNode("local", [nb("203.0.113.5")])] };
  const m = coreModel(single, {})!;
  assert.deepEqual([m.pair, m.wires.length, m.wires[0].ims, m.wires[0].tone, m.warnings.length], [false, 1, "local", "ok", 0]);
  // A down session on a single node warns (nothing else serves).
  const bad = coreModel({ ...single, nodes: [imsNode("local", [nb("203.0.113.5", down)])] }, {})!;
  assert.equal(bad.warnings.length, 1);
});

test("coreModel: not linked is the placeholder (the sessions stay listed), no answer yet is null", () => {
  const m = coreModel({ paired: false, linked: false, core_pair: false, core: [], nodes: [imsNode("local", [nb("203.0.113.5")])] }, {})!;
  assert.deepEqual([m.linked, m.wires.length, m.warnings.length, m.rows.length], [false, 0, 0, 1]);
  assert.equal(coreModel(undefined, ROLES), null);
});

test("fileSyncView: ok, failing, refused trees, unknown", () => {
  const base = { known: true, at: iso(12), last_ok: iso(12), ok: true, checked: 40, written: 2, trashed: 0, refused: [] as string[] };
  const ok = fileSyncView(base, NOW)!;
  assert.deepEqual([ok.tone, ok.text], ["ok", "file sync ok"]);
  assert.deepEqual(ok.rows[0], ["Last pass", "12 s ago"]);
  assert.deepEqual(ok.rows.find((r) => r[0] === "Work done"), ["Work done", "40 checked, 2 copied, 0 moved to the trash"]);
  const bad = fileSyncView({ ...base, ok: false, error: "the active node refused the token", last_ok: iso(900) }, NOW)!;
  assert.deepEqual([bad.tone, bad.text], ["err", "file sync failing"]);
  assert.ok(bad.rows.some((r) => r[0] === "Error"));
  const ref = fileSyncView({ ...base, refused: ["/var/lib/vectorcore-mmsc/store"] }, NOW)!;
  assert.deepEqual([ref.tone, ref.rows.at(-1)], ["warn", ["Refused trees", "/var/lib/vectorcore-mmsc/store"]]);
  assert.equal(fileSyncView({ ...base, known: false }, NOW), null);
  assert.equal(fileSyncView(undefined, NOW), null);
});

test("nodeRoles maps this node and its peer", () => {
  assert.deepEqual(nodeRoles(status({ node: "b", role: "standby" }, { node: "a", role: "active" })), { b: "standby", a: "active" });
});
