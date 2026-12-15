// Run: npm --prefix web test. The Network page's list boxes (the firewall's
// UE pools and the other address sets, DNS servers, rule sources).
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { listText, parseList } from "./listfield.ts";

const routed = ["10.45.0.0/24", "10.46.0.0/24"];

test("one entry per line or comma, blanks dropped", () => {
  assert.deepEqual(parseList(""), []);
  assert.deepEqual(parseList("10.45.0.0/16\n\n 10.46.0.0/16 ,10.47.0.0/16,"), [
    "10.45.0.0/16",
    "10.46.0.0/16",
    "10.47.0.0/16",
  ]);
});

test("the box keeps what is being typed", () => {
  // A new line just started, a half-typed address, a trailing comma.
  assert.equal(listText("10.45.0.0/16\n", ["10.45.0.0/16"]), "10.45.0.0/16\n");
  assert.equal(listText("10.45.0.0/16\n10.4", ["10.45.0.0/16", "10.4"]), "10.45.0.0/16\n10.4");
  assert.equal(listText("10.45.0.0/16, ", ["10.45.0.0/16"]), "10.45.0.0/16, ");
  assert.equal(listText("", []), "");
});

test("Use the UE pool routes shows the pools in the box", () => {
  // The box was empty ("anywhere") and the link added the routed pools: the
  // box used to stay empty while the link vanished.
  assert.equal(listText("", routed), "10.45.0.0/24\n10.46.0.0/24");
  // Added after a pool typed by hand.
  assert.equal(
    listText("10.47.0.0/16", ["10.47.0.0/16", ...routed]),
    "10.47.0.0/16\n10.45.0.0/24\n10.46.0.0/24",
  );
});

test("typing after the link keeps the pools it added", () => {
  // The next keystroke edits what the box shows; it used to edit the old
  // text and silently drop the pools the link had added.
  const shown = listText("", routed);
  assert.deepEqual(parseList(`${shown}\n10.47.0.0/16`), [...routed, "10.47.0.0/16"]);
});

test("Discard empties the box with the list", () => {
  assert.equal(listText("10.47.0.0/16", []), "");
});

test("the Network page's list boxes show the list, not a stale copy", () => {
  const src = readFileSync(new URL("../routes/network.tsx", import.meta.url), "utf8");
  const field = /function ListField\([\s\S]*?\n}\n/.exec(src)?.[0] ?? "";
  assert.ok(field, "network.tsx has ListField");
  assert.match(field, /value=\{listText\(text, value\)\}/);
  assert.doesNotMatch(field, /value=\{text\}/);
});
