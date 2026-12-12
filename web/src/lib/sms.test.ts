// Run: npm --prefix web test. Mirrors internal/sms TestEncode.
import { test } from "node:test";
import assert from "node:assert/strict";
import { smsCost } from "./sms.ts";

test("smsCost follows the server's encoder", () => {
  assert.deepEqual(smsCost("Hello"), { encoding: "gsm7", units: 5, parts: 1, outside: [] });
  assert.equal(smsCost("€[]").units, 6); // extension characters take two septets
  assert.equal(smsCost("a".repeat(160)).parts, 1);
  // Over 160 GSM septets goes as UCS-2 in parts of 67.
  const long = smsCost("a".repeat(161));
  assert.deepEqual([long.encoding, long.parts], ["ucs2", 3]);
  const cafe = smsCost("Grüße ☕");
  assert.deepEqual([cafe.encoding, cafe.parts, cafe.outside], ["ucs2", 1, ["☕"]]);
  assert.equal(smsCost("☕".repeat(71)).parts, 2);
  // A surrogate pair is never split: 66 + 2 + 66 units take 66, 67 and 1.
  assert.equal(smsCost("x".repeat(66) + "😀" + "y".repeat(66)).parts, 3);
  assert.equal(smsCost("").parts, 0);
});
