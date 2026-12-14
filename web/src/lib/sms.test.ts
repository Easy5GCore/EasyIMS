// Run: npm --prefix web test. Mirrors internal/sms TestEncode.
import { test } from "node:test";
import assert from "node:assert/strict";
import { smsCost } from "./sms.ts";

test("smsCost follows the server's encoder", () => {
  assert.deepEqual(smsCost("Hello"), { encoding: "gsm7", units: 5, parts: 1, perPart: 160, remaining: 155, outside: [] });
  assert.equal(smsCost("€[]").units, 6); // extension characters take two septets
  assert.equal(smsCost("a".repeat(160)).parts, 1);
  // Over 160 GSM septets goes in parts of 153; an escaped character is never split.
  const long = smsCost("a".repeat(161));
  assert.deepEqual([long.encoding, long.parts, long.remaining], ["gsm7", 2, 145]);
  assert.equal(smsCost("a".repeat(306)).parts, 2);
  assert.equal(smsCost("a".repeat(307)).parts, 3);
  const euro = smsCost("€".repeat(81));
  assert.deepEqual([euro.units, euro.parts, euro.remaining], [162, 2, 143]);
  const cafe = smsCost("Grüße ☕");
  assert.deepEqual([cafe.encoding, cafe.parts, cafe.outside], ["ucs2", 1, ["☕"]]);
  assert.equal(smsCost("☕".repeat(71)).parts, 2);
  // A surrogate pair is never split: 66 + 2 + 66 units take 66, 67 and 1.
  assert.equal(smsCost("x".repeat(66) + "😀" + "y".repeat(66)).parts, 3);
  assert.equal(smsCost("").parts, 0);
});
