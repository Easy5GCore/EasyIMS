// Run: npm --prefix web test. The Service bindings diagram's model.
import { test } from "node:test";
import assert from "node:assert/strict";
import { altText, buildServiceMap, cidrContains, flowPills, shortLabel, type HostIn, type NetIn, type SlotIn } from "./servicemap.ts";

const slot = (o: Partial<SlotIn> & { id: string }): SlotIn => ({
  component: "C",
  purpose: "p",
  face: "ue",
  address: "",
  multi: false,
  ports: "5060",
  proto: "udp",
  editable: true,
  inherited: false,
  active: true,
  ...o,
});
const host = (o: Partial<HostIn> & { interface: string; address: string }): HostIn => ({
  prefix: 24,
  family: "ipv4",
  up: true,
  management: false,
  ...o,
});
const net = (o: Partial<NetIn> = {}): NetIn => ({
  ue_pools: [],
  ospf: false,
  ospf_areas: [],
  bgp: false,
  bgp_peers: [],
  transits: [],
  advertised: [],
  ...o,
});

test("cidrContains", () => {
  assert.ok(cidrContains("10.100.0.0/24", "10.100.0.9"));
  assert.ok(!cidrContains("10.100.0.0/24", "10.10.51.9"));
  assert.ok(cidrContains("10.100.0.9/32", "10.100.0.9"));
  assert.ok(!cidrContains("nope", "10.100.0.9"));
});

test("shortLabel", () => {
  assert.equal(shortLabel({ id: "pcscf", component: "P-CSCF", purpose: "x" }), "P-CSCF");
  assert.equal(shortLabel({ id: "trunk:acme", component: "PSTN", purpose: "x" }), "trunk acme");
  assert.equal(shortLabel({ id: "whatever", component: "Thing", purpose: "x" }), "Thing");
});

test("L3: services on a dummy interface are grouped, routed and announced", () => {
  const slots = [
    slot({ id: "pcscf", component: "P-CSCF", address: "10.100.0.1" }),
    slot({ id: "pcscf.ipsec", follows: "pcscf", address: "10.100.0.1", ports: "5100-5109" }),
    slot({ id: "media", component: "rtpengine", address: "10.100.0.2", ports: "20000-30000" }),
    slot({ id: "pcscf.rx", face: "core", address: "10.100.0.3", inherited: false }),
    slot({ id: "icscf", face: "internal", editable: false, address: "127.0.1.1" }),
  ];
  const hosts = [
    host({ interface: "eth0", address: "192.0.2.10", management: true, kind: "ethernet", gateway: "192.0.2.1" }),
    host({ interface: "svc0", address: "10.100.0.1", prefix: 32, kind: "dummy" }),
    host({ interface: "svc0", address: "10.100.0.2", prefix: 32, kind: "dummy" }),
    host({ interface: "svc0", address: "10.100.0.3", prefix: 32, kind: "dummy" }),
  ];
  const m = buildServiceMap(slots, hosts, net({ ospf: true, advertised: [{ prefix: "10.100.0.0/24", via: ["ospf"] }] }));
  assert.equal(m.mode, "l3");
  assert.equal(m.groups.length, 1);
  const g = m.groups[0];
  assert.equal(g.reach, "l3");
  assert.deepEqual(g.announcedVia, ["ospf"]);
  assert.deepEqual(g.services.map((s) => s.label), ["P-CSCF", "media", "Rx"]);
  assert.deepEqual(g.services[0].alsoPorts, ["C 5100-5109"]);
  assert.equal(m.internal.length, 1);
  assert.match(altText(m), /Routed layout.*announced by OSPF/);
});

test("L2: services on an interface's subnet; a missing address gets its own group", () => {
  const slots = [
    slot({ id: "pcscf", address: "192.0.2.20" }),
    slot({ id: "media", address: "192.0.2.21" }),
    slot({ id: "trunk:x", face: "carrier", address: "198.51.100.9" }),
    slot({ id: "dns", multi: true, address: "", addresses: ["192.0.2.20", "192.0.2.21"] }),
  ];
  const hosts = [host({ interface: "eth1", address: "192.0.2.20", kind: "ethernet", gateway: "192.0.2.1" }), host({ interface: "eth1", address: "192.0.2.21" })];
  const m = buildServiceMap(slots, hosts, net());
  assert.equal(m.mode, "l2");
  const eth1 = m.groups.find((g) => g.interface === "eth1")!;
  assert.equal(eth1.reach, "l2");
  assert.equal(eth1.subnet, "192.0.2.0/24");
  assert.equal(eth1.services.filter((s) => s.slot === "dns").length, 2);
  const missing = m.groups.find((g) => g.reach === "missing")!;
  assert.deepEqual(missing.services.map((s) => s.slot), ["trunk:x"]);
  assert.equal(m.groups[m.groups.length - 1], missing);
  assert.match(altText(m), /Not on this host/);
});

test("flowPills wraps and never overflows", () => {
  const r = flowPills([{ key: "a", w: 100 }, { key: "b", w: 100 }, { key: "c", w: 100 }], 0, 220, 10);
  assert.deepEqual(r.pos.map((p) => [p.x, p.y]), [[0, 10], [106, 10], [0, 38]]);
  assert.equal(r.h, 50);
  const wide = flowPills([{ key: "a", w: 900 }], 0, 200, 0);
  assert.equal(wide.pos[0].w, 200);
  assert.equal(flowPills([], 0, 10, 0).h, 0);
});
