// Run: npm --prefix web test. The Charging page's form logic; mirrors
// internal/ims/charging.go (defaults, limits, validation messages).
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  addPeer,
  addRoot,
  canon,
  chargedSummary,
  checkLabel,
  checkTone,
  chfTimeoutProblem,
  counterWarn,
  exemptError,
  fromServer,
  MAX_PEERS,
  modeFields,
  newPeer,
  peerStateTone,
  probeTone,
  scopeOptions,
  toBody,
  type Charging,
} from "./charging.ts";

// DefaultCharging() as the server returns it (charging.go normalize).
function saved(): Charging {
  return {
    enabled: true,
    mode: "ocs",
    ocs: { peers: [{ host: "ocs.example.net", ip: "192.0.2.10", port: 3868, transport: "tcp", metric: 10 }], realm: "epc.example.net" },
    chf: {
      api_roots: [],
      nrf: { enabled: false },
      protocol: "auto",
      dialect: "standard",
      timeout_ms: 1500,
      oauth2: { enabled: true, token_url: "https://nrf.example.net/oauth2/token", client_id: "easyims", has_client_secret: true, scope: "nchf-convergedcharging" },
      nf_instance_id: "",
      gateway_ip: "127.0.1.8",
      gateway_port: 3868,
      status_port: 9167,
      log_level: "info",
    },
    scope: { originating: true, terminating: false, forwarding: true, conference: true, sms: true, exempt_short_codes: true, exempt: [] },
    failure: { setup: "continue", mid_call: "continue", cap_minutes: 60, reject_code: 503 },
    timers: { reservation_secs: 30, update_secs: 30, early_secs: 5, validity_secs: 7200, tx_secs: 5 },
    identity: "msisdn",
    service: { context_ext: "ext", context_release: "8", voice_service_id: 1000, voice_rating_group: 100, video_service_id: 1001, video_rating_group: 200, sms_context_id: "32274@3gpp.org" },
    out_of_credit: { announce: true, prompt: "im-sorry&cannot-complete-as-dialed", response_code: 402, warning: true, warning_secs: 15, tone_file: "/usr/share/asterisk/sounds/en/beep.wav" },
    sigscale: { url: "http://192.0.2.10:8080", username: "admin", has_password: true },
  };
}

const all = { forwarding_available: true, conference_available: true, sms_available: true };

test("the PUT body carries a secret only when one was entered", () => {
  const w = fromServer({ ...saved(), $schema: "x" } as Charging);
  assert.equal("$schema" in w, false);
  // Nothing typed: the stored secrets stay, and the has_* flags never go.
  const b = toBody(w);
  assert.equal("client_secret" in b.chf.oauth2, false);
  assert.equal("has_client_secret" in b.chf.oauth2, false);
  assert.equal("password" in b.sigscale, false);
  assert.equal("has_password" in b.sigscale, false);
  // Rotated: the new secrets go.
  w.chf.oauth2.client_secret = "s3cret";
  w.sigscale.password = "pw";
  const r = toBody(w);
  assert.equal(r.chf.oauth2.client_secret, "s3cret");
  assert.equal(r.sigscale.password, "pw");
  // An emptied input is the same as nothing typed.
  w.chf.oauth2.client_secret = "";
  assert.equal("client_secret" in toBody(w).chf.oauth2, false);
  // toBody doesn't change the editable copy.
  assert.equal(w.sigscale.has_password, true);
});

test("a secret typed in is an unsaved change; the stored flag isn't", () => {
  const w = fromServer(saved());
  const base = canon(w);
  const flagged = structuredClone(w);
  flagged.sigscale.has_password = false;
  assert.equal(canon(flagged), base);
  const typed = structuredClone(w);
  typed.sigscale.password = "new";
  assert.notEqual(canon(typed), base);
});

test("blank list entries are dropped from the body", () => {
  const w = fromServer(saved());
  w.chf.api_roots = ["https://chf.example.net", " "];
  w.scope.exempt = ["*86", ""];
  const b = toBody(w);
  assert.deepEqual(b.chf.api_roots, ["https://chf.example.net"]);
  assert.deepEqual(b.scope.exempt, ["*86"]);
});

test("at most two OCS peers and two apiRoots, with the server's defaults", () => {
  assert.deepEqual(newPeer(0), { host: "", ip: "", port: 3868, transport: "tcp", metric: 10 });
  assert.equal(newPeer(1).metric, 20);
  let c = fromServer(saved());
  c = addPeer(c);
  assert.equal(c.ocs.peers.length, MAX_PEERS);
  assert.equal(c.ocs.peers[1].metric, 20);
  assert.equal(addPeer(c), c, "a full list is returned unchanged");
  c = addRoot(addRoot(addRoot(c)));
  assert.equal(c.chf.api_roots.length, 2);
});

test("fields follow the charging server type", () => {
  assert.deepEqual(modeFields("ocs"), { ocs: true, chf: false, probe: true });
  assert.deepEqual(modeFields("chf"), { ocs: false, chf: true, probe: false });
});

test("scope switches that need another feature say why", () => {
  assert.ok(scopeOptions(all).every((o) => !o.unavailable));
  const none = scopeOptions({ forwarding_available: false, conference_available: false, sms_available: false });
  const why = Object.fromEntries(none.map((o) => [o.key, o.unavailable]));
  assert.equal(why.originating, undefined);
  assert.equal(why.terminating, undefined);
  assert.match(why.forwarding!, /MMTel/);
  assert.match(why.conference!, /conferences/);
  assert.match(why.sms!, /SMSC/);
});

test("two CHF attempts must fit in Tx (CHF mode only)", () => {
  const c = fromServer(saved());
  assert.equal(chfTimeoutProblem(c), undefined, "OCS mode");
  c.mode = "chf";
  assert.equal(chfTimeoutProblem(c), undefined, "2 × 1500 ms < 5 s");
  c.chf.timeout_ms = 2500;
  assert.match(chfTimeoutProblem(c)!, /2 × 2500 ms.*Tx 5 s/);
});

test("the summary says what is charged", () => {
  const c = fromServer(saved());
  assert.match(chargedSummary(c, all), /^Charged: calls subscribers make, forwarded legs .*, conference dial-outs .* and SMS they send\./);
  // Unavailable features aren't claimed.
  assert.equal(
    chargedSummary(c, { forwarding_available: false, conference_available: false, sms_available: false }),
    "Charged: calls subscribers make. Emergency calls and the emergency routing test number never are.",
  );
  c.enabled = false;
  assert.match(chargedSummary(c, all), /off/);
});

test("tones of probe results, peers, counters and checklist items", () => {
  assert.equal(probeTone({ connected: false, ok: false, message: "No TCP connection" }), "err");
  assert.equal(probeTone({ connected: true, ok: false, message: "Refused: the charging system doesn't know this host." }), "err");
  assert.equal(probeTone({ connected: true, ok: true, message: "Accepted, with Ro: the S-CSCF and the SMSC can connect from 192.0.2.1." }), "ok");
  assert.equal(probeTone({ connected: true, ok: true, message: "Accepted, with Ro. The peer's realm is a, not b: set the OCS realm to a so CCRs are routed to it." }), "warn");
  assert.equal(peerStateTone(true, "I_Open"), "ok");
  assert.equal(peerStateTone(false, "Wait_I_CEA"), "warn");
  assert.equal(peerStateTone(false, "Closed"), "err");
  assert.equal(counterWarn({ tone: "warn", value: 3 }), true);
  assert.equal(counterWarn({ tone: "warn", value: 0 }), false);
  assert.equal(counterWarn({ value: 3 }), false);
  for (const s of ["ok", "todo", "warn", "manual", "skipped"] as const) {
    assert.ok(checkTone[s] && checkLabel[s]);
  }
});

test("exempt numbers are checked like the server checks them", () => {
  for (const ok of ["*86", "#31#", "+18005551212", "611"]) assert.equal(exemptError(ok), undefined, ok);
  for (const bad of ["abc", "+*1", "", "1".repeat(21)]) assert.ok(exemptError(bad), bad);
});
