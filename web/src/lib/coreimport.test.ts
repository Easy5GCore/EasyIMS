// Run: npm --prefix web test
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  bannerText,
  importBlocked,
  keysScopeHelp,
  overwriteCandidates,
  overwriteKeeps,
  overwriteReplaces,
  parseResult,
  previewSummary,
  reasonExplain,
  reasonWord,
  resultRows,
  resultSummary,
  rowReason,
  scopeWord,
  statuses,
  writtenProgress,
  mask4,
  type CoreEntry,
  type ImportResult,
} from "./coreimport.ts";

const counts = {
  core: 14, new: 3, existing: 8, not_eligible: 3, no_msisdn: 3, conflict: 0,
  needs_ims_access: 1, changed_on_core: 2, only_in_easyims: 0,
};

test("every reason the API can name has a word and an explanation", () => {
  for (const r of ["no_msisdn", "bad_msisdn", "no_keys", "bad_imsi", "msisdn_in_use"]) {
    assert.ok(reasonWord(r) && reasonWord(r) !== r, r);
    assert.ok(reasonExplain(r).length > 20, r);
  }
  assert.equal(reasonWord("something_new"), "something_new");
  assert.equal(reasonExplain(undefined), "");
});

test("every status has a word, a tone and an explanation", () => {
  for (const s of ["new", "existing", "not_eligible", "conflict"] as const) {
    assert.ok(statuses[s].word && statuses[s].explain && statuses[s].tone, s);
  }
});

test("preview summary and banner", () => {
  assert.equal(
    previewSummary(counts),
    "3 to add · 8 already in EasyIMS (skipped) · 3 without an MSISDN (not IMS subscribers)",
  );
  assert.match(previewSummary({ ...counts, not_eligible: 4, conflict: 1 }), /4 not IMS subscribers \(3 without an MSISDN\) · 1 in conflict/);
  assert.equal(bannerText(counts), "EasyOpen5GS has 3 subscribers not in EasyIMS.");
  assert.equal(bannerText({ ...counts, new: 1 }), "EasyOpen5GS has 1 subscriber not in EasyIMS.");
  assert.equal(bannerText({ ...counts, new: 0 }), null);
  assert.equal(bannerText(undefined), null);
});

test("the scope-off message says how to fix it", () => {
  assert.match(keysScopeHelp, /new pairing link/);
  assert.match(keysScopeHelp, /Let EasyIMS copy SIM keys/);
  assert.match(keysScopeHelp, /pair again/);
  const link = { linked: true, can_copy_keys: false, can_read_subscribers: true };
  assert.equal(importBlocked(link, false), keysScopeHelp);
  assert.equal(importBlocked({ ...link, can_copy_keys: true }, false), "");
  assert.match(importBlocked({ ...link, can_copy_keys: true }, true), /running/);
  assert.match(importBlocked({ ...link, linked: false }, false), /not linked/);
  assert.match(importBlocked({ ...link, can_read_subscribers: false }, false), /read subscribers/);
});

test("overwrite candidates: changed ones are pre-selected", () => {
  const e = (imsi: string, status: CoreEntry["status"], changed: boolean) =>
    ({ imsi, status, changed_on_core: changed, msisdns: [], needs_ims_access: false }) as CoreEntry;
  const c = overwriteCandidates([e("1", "existing", true), e("2", "existing", false), e("3", "new", false), e("4", "not_eligible", false)]);
  assert.deepEqual(c.all, ["1", "2"]);
  assert.deepEqual(c.preselected, ["1"]);
});

test("the overwrite confirmation lists what is replaced and what is kept", () => {
  assert.ok(overwriteReplaces.some((s) => /SIM keys/.test(s)));
  assert.ok(overwriteKeeps.some((s) => /voicemail/i.test(s)));
  assert.ok(overwriteKeeps.some((s) => /SQN/.test(s)));
});

test("progress from the write step's detail", () => {
  assert.equal(writtenProgress("120 of 300 written"), 40);
  assert.equal(writtenProgress("0 of 0 written"), 100);
  assert.equal(writtenProgress("300 of 300 written"), 100);
  assert.equal(writtenProgress("Reading"), null);
  assert.equal(writtenProgress(undefined), null);
});

test("results: summary, parse, ordering", () => {
  const r: ImportResult = {
    created: 2, overwritten: 1, skipped: 8, failed: 1, ims_access_added: 2, ims_access_failed: 0, core_restart_needed: true,
    rows: [
      { imsi: "3", action: "created" }, { imsi: "1", action: "failed", reason: "removed on the core meanwhile" },
      { imsi: "2", action: "skipped", reason: "no_msisdn" }, { imsi: "4", action: "overwritten" },
    ],
  };
  assert.equal(resultSummary(r), "2 created · 1 overwritten · 8 skipped · 1 failed · 2 given IMS access on the core");
  assert.equal(resultSummary({ ...r, overwritten: 0, ims_access_added: 0 }), "2 created · 8 skipped · 1 failed");
  assert.deepEqual(resultRows(r).map((x) => x.imsi), ["1", "2", "4", "3"]);
  assert.equal(parseResult(r)?.created, 2);
  assert.equal(parseResult(null), null);
  assert.equal(parseResult({ created: "x" }), null);
  assert.equal(rowReason("no_msisdn"), "no MSISDN");
  assert.equal(rowReason("removed on the core meanwhile"), "removed on the core meanwhile");
});

test("scope words and masking", () => {
  assert.equal(scopeWord("subscribers.keys"), "Copy SIM keys");
  assert.equal(scopeWord("x.y"), "x.y");
  assert.equal(mask4("001010000012345"), "…2345");
  assert.equal(mask4("123"), "123");
});
