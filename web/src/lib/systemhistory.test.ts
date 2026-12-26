// Run: npm --prefix web test. The System page's History wording.
import { test } from "node:test";
import assert from "node:assert/strict";
import { describeSystemChange, systemHistoryGroups } from "./systemhistory.ts";

test("every group reads at least one audit action", () => {
  assert.deepEqual(
    systemHistoryGroups.map((g) => g.key),
    ["host", "os", "tls", "backup"],
  );
  for (const g of systemHistoryGroups) assert.ok(g.actions.length > 0, g.key);
});

test("records are worded", () => {
  assert.deepEqual(describeSystemChange({ action: "host.settings", details: { hostname: "ims-a" } }), {
    what: "Changed the hostname",
    detail: "to ims-a",
  });
  assert.equal(describeSystemChange({ action: "tls.issue", details: { dns_names: ["ims.example.net"], ips: ["192.0.2.10"] } }).detail, "ims.example.net, 192.0.2.10");
  assert.equal(describeSystemChange({ action: "something.else", target_id: "x" }).what, "something.else");
  assert.equal(describeSystemChange({ action: "host.settings", details: null }).detail, "");
});

test("describeSystemChange words the OS settings", () => {
  assert.equal(describeSystemChange({ action: "os.swap", details: { size_mb: 2048 } }).detail, "2048 MiB");
  assert.equal(describeSystemChange({ action: "os.swap", details: { size_mb: 0 } }).detail, "off");
  assert.equal(describeSystemChange({ action: "os.sysctl", details: { keys: ["vm.swappiness"] } }).detail, "vm.swappiness");
  assert.match(describeSystemChange({ action: "os.access", details: { enabled: true, listen: "mgmt", password_auth: false, break_glass_keys: 1 } }).detail, /keys only/);
  assert.equal(describeSystemChange({ action: "os.shutdown", details: { reason: "decommission" } }).what, "Shut the host down");
});
