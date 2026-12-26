// Run: npm --prefix web test. System > Operating system: the parameter and source lists, the key rows, the countdown.
import { test } from "node:test";
import assert from "node:assert/strict";
import { fmtMB, formatSysctl, jobDone, jobWords, keyProblem, parseSources, parseSysctl, powerBody, secondsLeft } from "./ossettings.ts";

test("parseSysctl reads key = value lines and names the bad line", () => {
  const r = parseSysctl("# comment\nvm.swappiness = 10\n\nnet.core.rmem_max=26214400\n");
  assert.deepEqual(r.values, { "vm.swappiness": "10", "net.core.rmem_max": "26214400" });
  assert.equal(r.error, undefined);
  assert.match(parseSysctl("vm.swappiness 10").error ?? "", /Line 1/);
  assert.match(parseSysctl("ok.key = 1\nBad Key = 2").error ?? "", /Line 2/);
});

test("formatSysctl sorts the keys and round-trips", () => {
  const v = { "vm.swappiness": "10", "net.core.rmem_max": "26214400" };
  assert.equal(formatSysctl(v), "net.core.rmem_max = 26214400\nvm.swappiness = 10");
  assert.deepEqual(parseSysctl(formatSysctl(v)).values, v);
  assert.equal(formatSysctl(undefined), "");
});

test("parseSources takes CIDRs by line or comma", () => {
  assert.deepEqual(parseSources("192.0.2.0/24, 2001:db8::/32\n198.51.100.7/32").list, ["192.0.2.0/24", "2001:db8::/32", "198.51.100.7/32"]);
  assert.match(parseSources("192.0.2.1").error ?? "", /CIDR/);
  assert.equal(parseSources("").list.length, 0);
});

test("keyProblem refuses root, options and a bad date", () => {
  const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMq ops@example";
  assert.equal(keyProblem({ user: "ops", key }), "");
  assert.notEqual(keyProblem({ user: "root", key }), "");
  assert.notEqual(keyProblem({ user: "ops", key: `command="x" ${key}` }), "");
  assert.notEqual(keyProblem({ user: "ops", key, expires: "not a date" }), "");
  assert.equal(keyProblem({ user: "ops", key, expires: "2026-12-31T00:00:00Z" }), "");
});

test("secondsLeft counts down and stops at zero", () => {
  const now = Date.parse("2026-12-26T10:00:00Z");
  assert.equal(secondsLeft("2026-12-26T10:02:00Z", now), 120);
  assert.equal(secondsLeft("2026-12-26T09:59:00Z", now), 0);
  assert.equal(secondsLeft(undefined, now), 0);
  assert.equal(secondsLeft("nonsense", now), 0);
});

test("jobWords and jobDone", () => {
  assert.equal(jobWords({ state: "awaiting_confirm", kind: "os.access" }), "Applied, waiting for you to confirm");
  assert.match(jobWords({ state: "failed", kind: "os.swap", error: "no space" }), /no space/);
  assert.match(jobWords({ state: "reverted", kind: "os.access" }), /old settings are back/);
  assert.equal(jobDone("running"), false);
  assert.equal(jobDone("reverted"), true);
});

test("powerBody switches first on the active node of a pair, forces on request, and adds nothing elsewhere", () => {
  assert.deepEqual(powerBody({ paired: true, role: "active" }, true, " why "), { acknowledge: true, reason: "why", switch_first: true });
  assert.deepEqual(powerBody({ paired: true, role: "active" }, false, ""), { acknowledge: true, reason: undefined, force: true });
  assert.deepEqual(powerBody({ paired: true, role: "standby" }, true, ""), { acknowledge: true, reason: undefined });
  assert.deepEqual(powerBody({ paired: false }, true, ""), { acknowledge: true, reason: undefined });
});

test("fmtMB", () => {
  assert.equal(fmtMB(2048), "2 GiB");
  assert.equal(fmtMB(1536), "1536 MiB");
});
