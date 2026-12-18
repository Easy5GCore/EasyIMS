// Run: npm --prefix web test. The wizard's addressing helpers.
import { test } from "node:test";
import assert from "node:assert/strict";
import { interfaceSubnets, maskSubnet, startProblem, subnetProblem } from "./addressing.ts";

test("maskSubnet normalises and rejects", () => {
  assert.equal(maskSubnet("10.100.0.7/24"), "10.100.0.0/24");
  assert.equal(maskSubnet("192.168.1.130/25"), "192.168.1.128/25");
  assert.equal(maskSubnet("10.0.0.1/32"), "10.0.0.1/32");
  assert.equal(maskSubnet("10.0.0.1"), null);
  assert.equal(maskSubnet("10.0.0.256/24"), null);
  assert.equal(maskSubnet("10.0.0.1/33"), null);
  assert.equal(maskSubnet("10.0.0.1/24/1"), null);
  assert.equal(maskSubnet("::1/64"), null);
});

test("subnetProblem", () => {
  assert.equal(subnetProblem("10.100.0.0/24"), "");
  assert.equal(subnetProblem("10.100.0.0/30"), "");
  assert.match(subnetProblem(""), /Enter the subnet/);
  assert.match(subnetProblem("banana"), /Not an IPv4/);
  assert.match(subnetProblem("10.0.0.0/8"), /larger than a \/16/);
});

test("interfaceSubnets groups IPv4 addresses by interface", () => {
  const got = interfaceSubnets([
    { interface: "eth0", address: "192.0.2.10", prefix: 24, family: "ipv4", up: true },
    { interface: "eth0", address: "192.0.2.11", prefix: 24, family: "ipv4", up: true },
    { interface: "eth0", address: "2001:db8::1", prefix: 64, family: "ipv6", up: true },
    { interface: "eth1", address: "198.51.100.5", prefix: 25, family: "ipv4", up: false },
  ]);
  assert.deepEqual(got, [
    { interface: "eth0", subnets: ["192.0.2.0/24"], up: true },
    { interface: "eth1", subnets: ["198.51.100.0/25"], up: false },
  ]);
});

test("startProblem requires an address and refuses .1, network and broadcast", () => {
  assert.match(startProblem("", "10.100.0.0/24"), /Enter the address/);
  assert.match(startProblem("abc", "10.100.0.0/24"), /Not an IPv4/);
  assert.match(startProblem("10.100.0.1", "10.100.0.0/24"), /\(\.1\)/);
  assert.match(startProblem("10.100.0.0", "10.100.0.0/24"), /network address/);
  assert.match(startProblem("10.100.0.255", "10.100.0.0/24"), /broadcast/);
  assert.match(startProblem("10.200.0.30", "10.100.0.0/24"), /outside/);
});

test("startProblem accepts a later address, and any while the subnet is unknown", () => {
  assert.equal(startProblem("10.100.0.30", "10.100.0.0/24"), "");
  assert.equal(startProblem("10.100.0.30", ""), "");
});
