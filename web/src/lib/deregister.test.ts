// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { deregisterSummary, type DeregisterOutcome } from "./deregister.ts";

const base: DeregisterOutcome = {
  mode: "reregister",
  was_registered: false,
  sent_to: "",
  scscf_checked: true,
  scscf_registered: false,
  scscf_ended: [],
  scscf_contacts: 0,
};

test("de-registration: the S-CSCF held a phone the HSS did not know of", () => {
  const s = deregisterSummary({
    ...base,
    scscf_registered: true,
    scscf_ended: ["sip:001010000009901@ims.mnc001.mcc001.3gppnetwork.org"],
    scscf_contacts: 1,
  });
  assert.equal(s.acted, true);
  assert.match(s.text, /HSS had no S-CSCF recorded/);
  assert.match(
    s.text,
    /ended that registration at the S-CSCF directly \(1 binding of sip:001010000009901@/,
  );
  assert.match(s.text, /it registers again\.$/);
  const b = deregisterSummary({
    ...base,
    mode: "block",
    scscf_registered: true,
    scscf_ended: ["tel:+15550009901"],
    scscf_contacts: 2,
  });
  assert.match(b.text, /2 bindings/);
  assert.match(b.text, /refused, as the subscriber is disabled/);
});

test("de-registration: the HSS's S-CSCF is not connected but holds the phone", () => {
  const s = deregisterSummary({
    ...base,
    was_registered: true,
    scscf_registered: true,
    scscf_ended: ["tel:+15550009901"],
    scscf_contacts: 1,
  });
  assert.match(s.text, /not connected/);
  assert.equal(s.acted, true);
});

test("de-registration: the HSS had a record the S-CSCF did not", () => {
  const s = deregisterSummary({
    ...base,
    was_registered: true,
    sent_to: "scscf.ims.mnc001.mcc001.3gppnetwork.org",
  });
  assert.equal(s.acted, false);
  assert.equal(s.tone, "info");
  assert.match(s.text, /out of date and is cleared/);
});

test("de-registration: both had it (the normal case) says nothing extra", () => {
  const s = deregisterSummary({
    ...base,
    was_registered: true,
    scscf_registered: true,
    sent_to: "scscf.ims.mnc001.mcc001.3gppnetwork.org",
  });
  assert.equal(s.acted, true);
  assert.equal(s.text, "");
});

test("de-registration: nothing registered anywhere, or the S-CSCF not answering", () => {
  assert.match(deregisterSummary(base).text, /Neither the HSS nor the S-CSCF/);
  const d = deregisterSummary({
    ...base,
    scscf_checked: false,
    scscf_error: "the S-CSCF isn't answering: timeout",
  });
  assert.equal(d.tone, "warn");
  assert.match(d.text, /not known/);
  const n = deregisterSummary({ ...base, was_registered: true });
  assert.match(n.text, /not connected, and the S-CSCF holds no registration/);
});
