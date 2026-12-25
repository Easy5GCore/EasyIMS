// Run: npm --prefix web test. The DNS page's words and helpers.
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  bannerShown,
  checksSummary,
  checkWords,
  CHECK_WORDS,
  CHANGE_WORDS,
  dnsTabs,
  errorWords,
  nodeName,
  PHASE_WORDS,
  pushView,
  roleTone,
  stepWords,
  validateDNSSearch,
  validLookup,
} from "./easydns.ts";

test("the BIND tab shows in every mode, BIND runs throughout", () => {
  assert.ok(dnsTabs("local").includes("bind"));
  assert.ok(dnsTabs("easydns").includes("bind"));
  assert.deepEqual(validateDNSSearch({ tab: "lookup" }), { tab: "lookup" });
  assert.deepEqual(validateDNSSearch({ tab: "nope" }), {});
});

test("the banner needs EasyDNS linked and a local mode", () => {
  assert.ok(bannerShown({ easydns_linked: true, mode: "local" }));
  assert.ok(!bannerShown({ easydns_linked: true, mode: "easydns" }));
  assert.ok(!bannerShown({ easydns_linked: false, mode: "local" }));
  assert.ok(!bannerShown(undefined));
});

test("every check, change and phase has full words", () => {
  for (const [id, w] of Object.entries(CHECK_WORDS)) {
    assert.ok(w.title && w.means && w.fix, id);
  }
  for (const [id, w] of Object.entries(CHANGE_WORDS)) assert.ok(w.length > 20, id);
  for (const [id, w] of Object.entries(PHASE_WORDS)) assert.ok(w.label && w.text, id);
  assert.match(checkWords("unknown_check").means, /no words/);
});

test("the job's steps are explained", () => {
  assert.match(stepWords("Check that the local BIND answers"), /127\.0\.0\.1/);
  assert.equal(stepWords("Reload systemd unit definitions"), "");
});

test("checksSummary counts what fails", () => {
  assert.equal(checksSummary([{ ok: true }, { ok: false }]).tone, "err");
  assert.equal(checksSummary([{ ok: true }]).text, "All 1 checks hold.");
  assert.equal(checksSummary([]).tone, "neutral");
});

test("the publication's state reads right", () => {
  const base = { stored: true, published: true, hash: "x" };
  assert.equal(pushView(base, true, true).label, "Published");
  assert.equal(pushView({ ...base, published: false }, true, true).label, "Stored");
  const part = pushView({ ...base, refused_zones: ["ims.mnc010.mcc315.3gppnetwork.org"] }, true, true);
  assert.equal(part.label, "Partly Published");
  assert.match(part.text, /primary domain's zones were published/);
  assert.match(part.text, /ims\.mnc010\.mcc315\.3gppnetwork\.org/);
  assert.match(part.text, /Additional PLMNs with IMS on in the core, then deploy/);
  assert.equal(pushView(base, false, true).label, "Out Of Date");
  assert.equal(pushView({ ...base, stored: false }, false, true).label, "Not Stored");
  assert.equal(pushView({ ...base, error: "boom" }, false, true).tone, "err");
  assert.equal(pushView(base, true, false).label, "Not Sent");
});

test("core codes are explained", () => {
  assert.match(errorWords("link.dns_zone_foreign"), /PLMN/);
  assert.equal(errorWords(undefined), "");
});

test("lookup input is checked", () => {
  assert.equal(validLookup("pcscf.ims.mnc001.mcc001.3gppnetwork.org", "A"), "");
  assert.equal(validLookup("_sip._udp.ims.example", "SRV"), "");
  assert.match(validLookup("", "A"), /Enter a name/);
  assert.match(validLookup("bad name", "A"), /letters/);
  assert.match(validLookup("a".repeat(64) + ".example", "A"), /63/);
  assert.match(validLookup("example.org", "MX"), /type/);
});

test("roles use the label colors: active green, standby blue", () => {
  assert.equal(roleTone("active"), "ok");
  assert.equal(roleTone("standby"), "info");
  assert.equal(roleTone("fault"), "err");
  assert.equal(nodeName("a"), "Node A");
  assert.equal(nodeName("b"), "Node B");
});
