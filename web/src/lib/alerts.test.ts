import test from "node:test";
import assert from "node:assert/strict";
import {
  channelError,
  channelSummary,
  inputFrom,
  newChannel,
  ruleError,
  ruleSummary,
  sameRules,
  severityTone,
  stateTone,
  type AlertChannel,
  type AlertRule,
} from "./alerts.ts";

test("new channels start with sensible defaults", () => {
  const e = newChannel("email");
  assert.equal(e.security, "starttls");
  assert.equal(e.port, 587);
  assert.equal(newChannel("ntfy").server, "https://ntfy.sh");
});

test("channelError", () => {
  const e = { ...newChannel("email"), name: "ops", host: "smtp.example.test", from: "a@example.test", to: ["b@example.test"] };
  assert.equal(channelError(e, false), "");
  assert.match(channelError({ ...e, username: "u" }, false), /password/);
  assert.equal(channelError({ ...e, username: "u" }, true), "");
  assert.match(channelError({ ...e, to: [] }, false), /recipient/);
  assert.match(channelError({ ...newChannel("webhook"), name: "w" }, false), /URL/);
  assert.match(channelError({ ...newChannel("webhook"), name: "w", secret: "ftp://x" }, false), /http/);
  assert.equal(channelError({ ...newChannel("webhook"), name: "w", secret: "https://hooks.example.test/x" }, false), "");
  assert.equal(channelError({ ...newChannel("webhook"), name: "w" }, true), "");
  assert.match(channelError({ ...newChannel("telegram"), name: "t", chat_id: "abc", secret: "x" }, false), /chat ID/);
  assert.equal(channelError({ ...newChannel("telegram"), name: "t", chat_id: "-1001", secret: "123456:abc" }, false), "");
  assert.match(channelError({ ...newChannel("ntfy"), name: "n", topic: "a b" }, false), /topic/);
  assert.match(channelError({ ...newChannel("slack"), name: "" }, false), /name/);
});

test("inputFrom never carries a secret", () => {
  const c = { id: "c1", name: "ops", type: "slack", enabled: true, secret_set: true } as AlertChannel;
  const f = inputFrom(c);
  assert.equal(f.secret, "");
  assert.equal("secret_set" in f, false);
});

test("channelSummary", () => {
  const c = { id: "c1", name: "x", type: "email", enabled: true, host: "smtp.example.test", port: 0, security: "tls", to: ["a@example.test"], secret_set: false } as AlertChannel;
  assert.equal(channelSummary(c), "a@example.test via smtp.example.test:465 (tls)");
  assert.equal(channelSummary({ ...c, type: "telegram", chat_id: "-5" }), "chat -5");
});

const rule = (o: Partial<AlertRule>) =>
  ({ id: "function_down", enabled: true, severity: "critical", hold_minutes: 2, repeat_minutes: 60, notify_resolved: true, channels: [], ...o }) as AlertRule;

test("ruleError and ruleSummary", () => {
  assert.equal(ruleError(rule({})), "");
  assert.match(ruleError(rule({ id: "registered_drop", threshold: 0, window_minutes: 60 })), /percent/);
  assert.match(ruleError(rule({ id: "registered_drop", threshold: 50, window_minutes: 1 })), /5 minutes/);
  assert.match(ruleError(rule({ id: "crash_loop", threshold: 3, window_minutes: 0 })), /minutes/);
  assert.equal(ruleSummary(rule({})), "critical, after 2 min, reminder every 60 min, resolved message");
  assert.equal(ruleSummary(rule({ hold_minutes: 0, repeat_minutes: 0, notify_resolved: false })), "critical, at once, no reminders");
  assert.equal(ruleSummary(rule({ enabled: false })), "Off");
  assert.equal(ruleSummary(rule({ event: true, severity: "warning" })), "One warning message per occurrence");
});

test("tones and sameRules", () => {
  assert.equal(severityTone("critical"), "err");
  assert.equal(stateTone("resolved"), "ok");
  assert.equal(sameRules([rule({})], [rule({})]), true);
  assert.equal(sameRules([rule({})], [rule({ hold_minutes: 3 })]), false);
});
