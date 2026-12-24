// Run: npm --prefix web test. The cluster diagram's model: four pairs, both
// nodes of each always drawn, the floating addresses on their holder, This
// Host, each node's own health, the pair's state when not simply OK, the
// pairs' own lines and their links to the core.
// SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS (see cluster.ts).
import { test } from "node:test";
import assert from "node:assert/strict";
import { ageWords, CLUSTER_KINDS, clusterView, nodeHealth, pairLines, pairsOf, roleView, upWords, type ClusterBGPSession, type ClusterModel, type ClusterPair } from "./cluster.ts";

const AT = "2026-01-01T10:00:00Z";
const NOW = Date.parse(AT) + 3000;

function fixture(): ClusterModel {
  return {
    schema: "easycore.cluster/v1",
    at: AT,
    reporter: "b",
    pairs: [
      {
        kind: "core",
        product: "EasyOpen5GS",
        name: "CORE-00101",
        state: "ok",
        paired: true,
        active: "b",
        degraded: false,
        floating: [1, 2, 3, 4, 5, 6, 7, 8].map((i) => ({ address: `192.0.2.${10 + i}`, purpose: "core-nf", holder: "b" })),
        nodes: [
          { id: "a", hostname: "CORE-00101", management: "198.51.100.10", transit: "203.0.113.10", loopback: "192.0.2.100", link: "192.0.2.200", role: "standby", answering: true, version: "v1" },
          { id: "b", hostname: "CORE-00101-B", management: "198.51.100.11", transit: "203.0.113.11", loopback: "192.0.2.101", link: "192.0.2.201", role: "active", answering: true, version: "v1" },
        ],
        health: { link_up: true, heartbeat_up: true, replication_ok: true, replication_lag_seconds: 0, last_pulse: AT },
        source: "local",
        at: AT,
      },
      {
        kind: "ims",
        product: "EasyIMS",
        name: "IMS-00101",
        state: "ok",
        paired: true,
        active: "a",
        degraded: false,
        floating: [{ address: "192.0.2.40", purpose: "ims", holder: "a" }],
        nodes: [
          { id: "a", hostname: "IMS-00101", role: "active" },
          { id: "b", hostname: "IMS-00101-B", role: "standby" },
        ],
        health: { link_up: true, heartbeat_up: true, replication_ok: true, last_pulse: AT },
        source: "link",
        at: AT,
      },
      {
        kind: "epdg",
        product: "EasyCore-ePDG",
        state: "unknown",
        paired: false,
        degraded: false,
        reason: "the ePDG nodes' management addresses are not set",
        floating: [],
        nodes: [],
        source: "none",
      },
      {
        kind: "dns",
        product: "EasyDNS",
        name: "DNS-00101",
        state: "ok",
        paired: true,
        active: "a",
        degraded: false,
        floating: [
          { address: "192.0.2.60", purpose: "dns-auth", holder: "a" },
          { address: "192.0.2.61", purpose: "dns-recursive", holder: "a" },
        ],
        nodes: [
          { id: "a", hostname: "DNS-00101", ns_name: "ns1.dns.example.net.", role: "active", answering: true },
          { id: "b", hostname: "DNS-00101-B", ns_name: "ns2.dns.example.net.", role: "standby", answering: true },
        ],
        health: { heartbeat_up: true, last_pulse: AT },
        source: "owner",
        at: AT,
      },
    ],
  };
}

test("every pair is drawn, in order, each with both nodes", () => {
  const v = clusterView(fixture(), NOW, { kind: "dns", node: "b" });
  assert.deepEqual(
    v.pairs.map((p) => p.kind),
    CLUSTER_KINDS,
  );
  for (const p of v.pairs) assert.deepEqual(
    p.nodes.map((n) => n.title),
    ["Node A", "Node B"],
  );
  // A pair the model does not carry, or no model at all: both boxes, greyed, Unknown.
  const none = clusterView(null, NOW);
  assert.equal(none.pairs.length, 4);
  for (const p of none.pairs) {
    assert.equal(p.stateWord, "Unknown");
    for (const n of p.nodes) {
      assert.equal(n.greyed, true);
      assert.equal(n.roleWord, "Unknown");
      assert.equal(n.empty, false);
    }
  }
  const partial = pairsOf({ schema: "easycore.cluster/v1", at: AT, reporter: "", pairs: [fixture().pairs![3], fixture().pairs![0]] });
  assert.deepEqual(
    partial.map((p) => [p.kind, p.state]),
    [
      ["core", "ok"],
      ["ims", "unknown"],
      ["epdg", "unknown"],
      ["dns", "ok"],
    ],
  );
});

test("the floating addresses sit on their holder; the other node says who holds them", () => {
  const v = clusterView(fixture(), NOW);
  const [a, b] = v.pairs[0].nodes;
  assert.equal(b.holds, true);
  assert.equal(b.floatCount, 8);
  assert.equal(b.pills.length, 6);
  assert.equal(b.pillsMore, 2);
  assert.equal(v.pairs[0].twoCol, true);
  assert.equal(a.holds, false);
  assert.equal(a.pillNote, "None: Node B Holds Them");
  // Mixed purposes: one per row, with the purpose written.
  const dns = v.pairs[3];
  assert.equal(dns.twoCol, false);
  assert.deepEqual(
    dns.nodes[0].pills.map((p) => p.purpose),
    ["Authoritative", "Recursive"],
  );
  assert.ok(dns.nodes[0].rows.some((r) => r.k === "NS Name" && r.v === "ns1.dns.example.net."));
});

test("This Host is the node the page is served from, and only that one", () => {
  const v = clusterView(fixture(), NOW, { kind: "ims", node: "b" });
  const here = v.pairs.flatMap((p) => p.nodes.filter((n) => n.here).map((n) => `${p.kind}:${n.id}`));
  assert.deepEqual(here, ["ims:b"]);
  assert.deepEqual(
    clusterView(fixture(), NOW).pairs.flatMap((p) => p.nodes.filter((n) => n.here)),
    [],
  );
});

test("roles: active green, standby blue, a node that does not answer is down", () => {
  assert.deepEqual(roleView("active"), { word: "Active", tone: "ok" });
  assert.deepEqual(roleView("standby"), { word: "Standby", tone: "standby" });
  assert.deepEqual(roleView("single"), { word: "Single", tone: "ok" });
  assert.deepEqual(roleView("active", false), { word: "Down", tone: "err" });
  assert.deepEqual(roleView(""), { word: "Unknown", tone: "neutral" });
  const m = fixture();
  m.pairs![3].nodes![1].answering = false;
  const n = clusterView(m, NOW).pairs[3].nodes[1];
  assert.equal(n.roleWord, "Down");
  assert.equal(n.attach, "down");
});

test("each node's own health: OK when it answers or its pair reports its role, Failing when it does not answer or reports a fault, Not Known otherwise; the pair's state only when it is not simply OK", () => {
  // The fixture's ePDG is not known: its nodes' health neither, its state said.
  const v = clusterView(fixture(), NOW);
  assert.deepEqual(
    v.pairs.flatMap((p) => p.nodes.map((n) => n.health.word)),
    ["OK", "OK", "OK", "OK", "Not Known", "Not Known", "OK", "OK"],
  );
  assert.deepEqual(
    v.pairs.map((p) => p.stateLine),
    [null, null, { text: "State: Unknown", tone: "neutral" }, null],
  );
  assert.deepEqual(nodeHealth({ id: "a", role: "standby", answering: true }, true), { word: "OK", tone: "ok", why: "Answering" });
  assert.deepEqual(nodeHealth({ id: "a", role: "active" }, true), { word: "OK", tone: "ok", why: "Its Pair Reports Its Role" });
  assert.deepEqual(nodeHealth({ id: "a", role: "unknown", answering: false, detail: "connection refused" }, true), { word: "Failing", tone: "err", why: "Not Answering: Connection refused" });
  assert.deepEqual(nodeHealth({ id: "a", role: "fault", answering: true }, true), { word: "Failing", tone: "err", why: "In Fault" });
  assert.deepEqual(nodeHealth({ id: "a", role: "active", answering: true, detail: "two units failed" }, true), { word: "Failing", tone: "err", why: "Two units failed" });
  assert.deepEqual(nodeHealth({ id: "a", role: "unknown" }, true), { word: "Not Known", tone: "neutral", why: "Not Known" });
  assert.deepEqual(nodeHealth({ id: "a", role: "active", answering: true }, false).word, "Not Known");
  assert.deepEqual(nodeHealth(undefined, true).word, "Not Known");
  // A degraded pair, a pair whose nodes are not known and a single node: the state line in their tones; a single node's empty slot has no chip.
  const m = fixture();
  m.pairs![1] = { ...m.pairs![1], state: "degraded", reason: "the standby does not follow" };
  m.pairs![2] = { ...m.pairs![2], state: "unknown", nodes: [] };
  m.pairs![0] = { ...m.pairs![0], paired: false, active: "a", nodes: [{ id: "a", hostname: "CORE-00101", role: "single", answering: true }], health: null };
  const w = clusterView(m, NOW);
  assert.deepEqual(
    w.pairs.map((p) => p.stateLine),
    [{ text: "State: Single Node", tone: "neutral" }, { text: "State: Degraded", tone: "warn" }, { text: "State: Unknown", tone: "neutral" }, null],
  );
  assert.deepEqual(
    w.pairs.map((p) => p.nodes.map((n) => n.health.word)),
    [
      ["OK", ""],
      ["OK", "OK"],
      ["Not Known", "Not Known"],
      ["OK", "OK"],
    ],
  );
});

test("the pair lines: ha0 link, heartbeat and replication from the active node", () => {
  const core = clusterView(fixture(), NOW).pairs[0].lines;
  assert.deepEqual(
    core.map((l) => [l.key, l.detail, l.tone, l.arrow]),
    [
      ["link", "Up", "ok", ""],
      ["heartbeat", "Up", "ok", ""],
      ["replication", "A <- B, In Step", "ok", "up"],
    ],
  );
  assert.equal(core[1].pulseKey, AT);
  // Each end says what is at that end: the node's ha0 address, when the pair last heard it, whether it sends or receives the copy.
  assert.deepEqual(
    core.map((l) => [l.ends, l.endsMono]),
    [
      [["192.0.2.200", "192.0.2.201"], true],
      [["Heard: \u2014", "Heard: \u2014"], false],
      [["Receives", "Sends"], false],
    ],
  );
  const heard: ClusterPair = { ...fixture().pairs![1], nodes: [{ id: "a", role: "active", last_heard: AT }, { id: "b", role: "standby", last_heard: new Date(Date.parse(AT) - 60000).toISOString() }] };
  assert.deepEqual(pairLines(heard, "ims", true, NOW)[1].ends, ["Heard: 3 s Ago", "Heard: 63 s Ago"]);
  assert.deepEqual(
    pairLines(heard, "ims", false, NOW).map((l) => l.ends),
    [
      ["\u2014", "\u2014"],
      ["\u2014", "\u2014"],
      ["\u2014", "\u2014"],
    ],
  );
  // EasyDNS reports no link and no replication: the link is not reported, there is no replication line.
  const dns = clusterView(fixture(), NOW).pairs[3].lines;
  assert.deepEqual(
    dns.map((l) => [l.key, l.detail, l.tone]),
    [
      ["link", "Not Reported", "neutral"],
      ["heartbeat", "Up", "ok"],
    ],
  );
  const down: ClusterPair = { ...fixture().pairs![1], health: { link_up: false, heartbeat_up: false, replication_ok: false, replication_lag_seconds: 12 } };
  assert.deepEqual(
    pairLines(down, "ims", true).map((l) => [l.detail, l.tone, l.dashed]),
    [
      ["Down", "err", true],
      ["Lost", "err", true],
      ["A -> B, 12 s Behind", "err", true],
    ],
  );
  const single: ClusterPair = { ...fixture().pairs![1], paired: false, nodes: [{ id: "a", role: "single", link: "192.0.2.9" }] };
  assert.deepEqual(
    pairLines(single, "ims", true).map((l) => [l.detail, l.ends]),
    [["Single Node", ["192.0.2.9", "\u2014"]]],
  );
});

/** session is one core node's BGP session with a node of another pair, up upS seconds at the model's time (0: not Established); the page reads it 3 s later. */
function session(from: string, pair: string, to: string, state: string, upS = 0, sent = 0): ClusterBGPSession {
  return {
    from: { pair: "core", node: from },
    to: { pair, node: to },
    address: "192.0.2.150",
    state,
    up_since: upS ? new Date(Date.parse(AT) - upS * 1000).toISOString() : null,
    prefixes_sent: sent,
    prefixes_received: 1,
  };
}

test("a single node keeps an empty Node B box", () => {
  const m = fixture();
  m.pairs![0] = { ...m.pairs![0], paired: false, active: "a", nodes: [{ id: "a", hostname: "CORE-00101", role: "single" }], health: null, floating: [{ address: "192.0.2.11", purpose: "core-nf", holder: "a" }] };
  const v = clusterView(m, NOW, { kind: "core", node: "a" });
  const [a, b] = v.pairs[0].nodes;
  assert.equal(a.roleWord, "Single");
  assert.equal(a.here, true);
  assert.equal(a.holds, true);
  assert.equal(b.empty, true);
  assert.equal(b.subtitle, "No Standby: Single Node");
  m.bgp = [session("a", "ims", "a", "Established", 60, 3), session("a", "ims", "b", "Established", 60)];
  const bgp = clusterView(m, NOW).links.find((l) => l.key === "bgp:ims")!;
  assert.deepEqual(
    bgp.sessions.map((c) => [c.title, c.from, c.to, c.live]),
    [
      ["Core A \u2192 IMS A", "a", "a", true],
      ["Core A \u2192 IMS B", "a", "b", false],
    ],
  );
  assert.equal(bgp.live, true);
});

test("the links to the core: a line per BGP session with every pair that takes the UE pools, the ePDG not known, EasyDNS fed", () => {
  const m = fixture();
  m.bgp = [
    session("a", "ims", "a", "Established", 2 * 86400 + 21 * 3600),
    session("a", "ims", "b", "Active"),
    session("b", "ims", "a", "Established", 3600 * 5 + 180, 3),
    session("b", "ims", "b", "Established", 40, 3),
  ];
  const v = clusterView(m, NOW);
  assert.deepEqual(
    v.links.map((l) => l.key),
    ["bgp:ims", "epdg", "bgp:dns", "dns"],
  );
  const by = Object.fromEntries(v.links.map((l) => [l.key, l]));
  const ims = by["bgp:ims"];
  assert.equal(ims.lines[0], "eBGP, Loopback To Loopback: 3 of 4 Established");
  assert.deepEqual(
    ims.sessions.map((c) => [c.key, c.title, c.detail, c.figures, c.tone, c.live]),
    [
      ["aa", "Core A \u2192 IMS A", "Established: Up 2 d 21 h", "Sent: 0, Received: 1", "ok", false],
      ["ab", "Core A \u2192 IMS B", "Down: Active", "Sent: 0, Received: 1", "err", false],
      ["ba", "Core B \u2192 IMS A", "Established: Up 5 h 3 Min", "Sent: 3, Received: 1", "ok", true],
      ["bb", "Core B \u2192 IMS B", "Established: Up 43 s", "Sent: 3, Received: 1", "ok", false],
    ],
  );
  // Each end: the core node's names the session, with the state its FRR reads and what it announces; the other's names its node and address, with what that node announces.
  assert.deepEqual(ims.sessions[1].ends, [
    { title: "Core A \u2192 IMS B", state: "Down: Active", figure: "Announces: 0" },
    { title: "IMS B: 192.0.2.150", state: "Down", figure: "Announces: 1" },
  ]);
  assert.deepEqual(
    ims.sessions[2].ends.map((e) => e.state),
    ["Established: Up 5 h 3 Min", "Established"],
  );
  // The live session: the active core node (b) with EasyIMS's active node (a).
  assert.equal(ims.up, true);
  assert.equal(ims.live, true);
  assert.match(ims.sessions[2].tip, /Prefixes Sent: 3, Received: 1, Neighbor: 192\.0\.2\.150/);
  // EasyDNS takes the pools too: its four lines are drawn, not configured until sessions exist.
  assert.match(by["bgp:dns"].lines[0], /^Not Configured/);
  assert.deepEqual(
    by["bgp:dns"].sessions.map((c) => [c.title, c.detail, c.tone, c.dashed]),
    [
      ["Core A \u2192 DNS A", "Not Configured", "neutral", true],
      ["Core A \u2192 DNS B", "Not Configured", "neutral", true],
      ["Core B \u2192 DNS A", "Not Configured", "neutral", true],
      ["Core B \u2192 DNS B", "Not Configured", "neutral", true],
    ],
  );
  assert.deepEqual(by["bgp:dns"].sessions[0].ends, [
    { title: "Core A \u2192 DNS A", state: "Not Configured", figure: "" },
    { title: "DNS A", state: "Not Configured", figure: "" },
  ]);
  // Under each header: its BGP with the core, its other link, or (the ePDG, by design) why it has none.
  assert.deepEqual(
    v.pairs.map((p) => p.notes.map((n) => [n.text, n.tone])),
    [
      [],
      [["BGP: 3 of 4 Established", "ok"]],
      [
        ["BGP: None Needed, User Plane in GTP to the UPF", "neutral"],
        ["S2b and SWx To the Core: Not Known", "neutral"],
      ],
      [
        ["BGP: Not Configured", "neutral"],
        ["Owned and Fed by the Core: Up", "ok"],
      ],
    ],
  );
  assert.equal(by.epdg.tone, "neutral");
  assert.equal(by.epdg.dashed, true);
  assert.equal(by.dns.up, true);
  assert.equal(by.dns.pulseKey, AT);
  assert.match(v.summary, /Core A \u2192 IMS B Down: Active/);

  // A session the reading core node does not have is not configured; one of a node not read, not known.
  m.bgp = [session("b", "ims", "a", "Established", 10), session("b", "dns", "b", "Idle")];
  const p = Object.fromEntries(clusterView(m, NOW).links.map((l) => [l.key, l]));
  assert.deepEqual(
    p["bgp:ims"].sessions.map((c) => c.detail),
    ["Not Known", "Not Known", "Established: Up 13 s", "Not Configured"],
  );
  assert.equal(p["bgp:ims"].live, true);
  // Sessions configured, none Established: red.
  assert.equal(p["bgp:dns"].tone, "err");
  assert.equal(p["bgp:dns"].lines[0], "eBGP, Loopback To Loopback: 0 of 4 Established");
  // An older core that leaves BGP out; a pair not known.
  delete m.bgp;
  assert.match(clusterView(m, NOW).links[0].lines[0], /^Not Known/);
  assert.deepEqual(
    clusterView(m, NOW).links[0].sessions.map((c) => c.detail),
    ["Not Known", "Not Known", "Not Known", "Not Known"],
  );
  m.bgp = [];
  m.pairs![1] = { kind: "ims", product: "EasyIMS", state: "unknown", paired: false, degraded: false, floating: [], nodes: [], source: "none" };
  assert.match(clusterView(m, NOW).links[0].lines[0], /^Not Known/);

  const d = fixture();
  d.bgp = [session("b", "ims", "a", "Idle"), session("b", "ims", "b", "Connect")];
  d.pairs![3] = { kind: "dns", product: "EasyDNS", state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" };
  const w = Object.fromEntries(clusterView(d, NOW).links.map((l) => [l.key, l]));
  assert.equal(w.dns.title, "EasyDNS: Not Set Up");
  assert.equal(w["bgp:dns"].lines[0], "Not Set Up: No EasyDNS Linked");
  assert.equal(w["bgp:dns"].sessions.length, 0);
  assert.deepEqual(
    clusterView(d, NOW).pairs[3].notes.map((n) => n.text),
    ["BGP: Not Set Up", "The Core Serves Its Own Names"],
  );
  assert.equal(w["bgp:ims"].tone, "err");
  assert.equal(w["bgp:ims"].up, false);
  assert.equal(w["bgp:ims"].live, false);
});

test("upWords: a session's uptime", () => {
  assert.equal(upWords(40), "40 s");
  assert.equal(upWords(12 * 60 + 5), "12 Min");
  assert.equal(upWords(5 * 3600 + 3 * 60), "5 h 3 Min");
  assert.equal(upWords(2 * 86400 + 21 * 3600 + 59), "2 d 21 h");
});

test("the words around the picture", () => {
  const v = clusterView(fixture(), NOW);
  assert.equal(v.footer, "Cluster View: From Core Node B, 3 s Ago");
  assert.equal(v.transit, "L3 Transit: OSPF");
  assert.equal(v.pairs[1].source, "Read: The Link Heartbeat, 3 s Ago");
  assert.equal(v.pairs[2].reason, "The ePDG nodes' management addresses are not set");
  assert.equal(v.pairs[2].source, "Read: Nothing to Read");
  assert.equal(ageWords(AT, Date.parse(AT) + 500), "Now");
  assert.equal(ageWords(AT, Date.parse(AT) + 300_000), "5 Min Ago");
  assert.equal(ageWords("", NOW), "");
  // No " · " separators anywhere in the words.
  const words = JSON.stringify(v);
  assert.equal(words.includes(" · "), false);
});
