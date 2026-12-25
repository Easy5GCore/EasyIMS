// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { homeDomain, homeDomainProblems, type PrimaryIdentity } from "./homedomains.ts";

const primary: PrimaryIdentity = {
  mcc: "001",
  mnc: "01",
  domain: "ims.mnc001.mcc001.3gppnetwork.org",
  epcRealm: "epc.mnc001.mcc001.3gppnetwork.org",
  domain5GC: "5gc.mnc001.mcc001.3gppnetwork.org",
};

test("home domain: derived from the PLMN, MNC padded; the override wins", () => {
  assert.deepEqual(homeDomain({ mcc: "315", mnc: "010" }), {
    domain: "ims.mnc010.mcc315.3gppnetwork.org",
    derived: "ims.mnc010.mcc315.3gppnetwork.org",
    epcRealm: "epc.mnc010.mcc315.3gppnetwork.org",
    pubZone: "ims.mnc010.mcc315.pub.3gppnetwork.org",
    imsiPrefix: "315010",
  });
  const h = homeDomain({ mcc: "310", mnc: "26", domain: " IMS.Example.NET. " });
  assert.equal(h.domain, "ims.example.net");
  assert.equal(h.derived, "ims.mnc026.mcc310.3gppnetwork.org");
  assert.equal(h.imsiPrefix, "31026");
  assert.equal(homeDomain({ mcc: "31", mnc: "010" }).domain, "");
});

test("home domain problems: as the server refuses them", () => {
  const p = (extras: { mcc: string; mnc: string; domain?: string }[]) => homeDomainProblems(primary, extras);
  assert.deepEqual(p([{ mcc: "315", mnc: "010" }]), [[]]);
  assert.deepEqual(p([{ mcc: "31", mnc: "010" }]), [["The MCC must be 3 digits."]]);
  assert.deepEqual(p([{ mcc: "315", mnc: "" }]), [["The MNC must be 2 or 3 digits."]]);
  assert.deepEqual(p([{ mcc: "001", mnc: "01" }]), [["PLMN 001-01 is already the primary PLMN."]]);
  assert.deepEqual(p([{ mcc: "315", mnc: "010" }, { mcc: "315", mnc: "010" }])[1], ["PLMN 315-010 is already additional home domain 1."]);
  assert.match(p([{ mcc: "001", mnc: "010" }])[0][0], /PLMN 001-010 and PLMN 001-01 overlap: an IMSI starting 001010/);
  assert.match(p([{ mcc: "315", mnc: "010", domain: primary.domain }])[0][0], /is already the IMS domain/);
  assert.match(p([{ mcc: "315", mnc: "010", domain: "x." + primary.domain }])[0][0], /inside one another/);
  assert.match(p([{ mcc: "315", mnc: "010", domain: "not a domain" }])[0][0], /is not a valid domain name/);
  assert.match(p([{ mcc: "315", mnc: "010" }, { mcc: "310", mnc: "260", domain: "ims.mnc010.mcc315.3gppnetwork.org" }])[1][0], /already additional home domain 1/);
});
