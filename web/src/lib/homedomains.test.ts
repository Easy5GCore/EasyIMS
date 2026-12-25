// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { coreRefusedDomains, homeDomain, homeDomainProblems, refusedWarning, type PrimaryIdentity } from "./homedomains.ts";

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

test("the home domains the core refused in the last DNS push", () => {
  const d2 = "ims.mnc010.mcc315.3gppnetwork.org";
  const d3 = "ims.mnc020.mcc315.3gppnetwork.org";
  const refused = {
    error_code: "link.dns_zone_foreign",
    error: `the core answered 422 link.dns_zone_foreign: zone "${d2}" is not an IMS zone of this core (ims.mnc001.mcc001.3gppnetwork.org, ims.mnc001.mcc001.pub.3gppnetwork.org, ${d3}): the core serves its own zones itself`,
  };
  assert.deepEqual(coreRefusedDomains(refused, [d2, d3]), [d2]);
  // An older core's message without the list still names the zone.
  assert.deepEqual(coreRefusedDomains({ error_code: "link.dns_zone_foreign", error: `zone "${d2}" is foreign` }, [d2, d3]), [d2]);
  assert.deepEqual(coreRefusedDomains({ error_code: "link.scope_missing", error: refused.error }, [d2]), []);
  assert.deepEqual(coreRefusedDomains({}, [d2]), []);
  assert.deepEqual(coreRefusedDomains(undefined, [d2]), []);
  // The push's own list wins and needs no message parsing.
  assert.deepEqual(coreRefusedDomains({ refused_zones: [d2, "ims.mnc010.mcc315.pub.3gppnetwork.org"] }, [d2, d3]), [d2]);
  const done = refusedWarning(d2, "315", "010", true);
  assert.match(done, /primary domain's zones were published without it/);
  assert.match(done, /add PLMN 315-010 under Core setup → Identity → Additional PLMNs and turn IMS on/);
  assert.doesNotMatch(done, /whole DNS publication/);
  const w = refusedWarning(d2, "315", "010");
  assert.match(w, /add PLMN 315-010 under Core setup → Identity → Additional PLMNs and turn IMS on/);
  assert.match(w, /refuses EasyIMS's whole DNS publication/);
});
