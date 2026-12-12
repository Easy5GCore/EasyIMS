// Run: npm --prefix web test. Mirrors internal/ims/wifi.go (WiFi.validate,
// Site.EPDGName) and access.go (impuUser).
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  ageText,
  cellAccessLabel,
  epdgAddressError,
  epdgName,
  identityKeys,
  identityUser,
  parseIP,
  resolverError,
} from "./wifi.ts";

test("epdgName pads a two-digit MNC", () => {
  assert.equal(epdgName("001", "01"), "epdg.epc.mnc001.mcc001.pub.3gppnetwork.org");
  assert.equal(epdgName("310", "260"), "epdg.epc.mnc260.mcc310.pub.3gppnetwork.org");
  assert.equal(epdgName("31", "260"), "");
  assert.equal(epdgName("001", ""), "");
});

test("parseIP reads IPv4 and IPv6 like netip", () => {
  assert.deepEqual(parseIP("192.0.2.1"), { v: 4, bytes: [192, 0, 2, 1] });
  assert.equal(parseIP("192.0.2.01"), null);
  assert.equal(parseIP("256.0.0.1"), null);
  assert.equal(parseIP("1.2.3"), null);
  assert.equal(parseIP("::")?.v, 6);
  assert.equal(parseIP("2001:db8::1")?.bytes[15], 1);
  assert.equal(parseIP("2001:db8:0:0:0:0:0:1")?.bytes[3], 0xb8);
  assert.deepEqual(parseIP("::ffff:10.0.0.1")?.bytes.slice(10), [0xff, 0xff, 10, 0, 0, 1]);
  assert.equal(parseIP("1::2::3"), null);
  assert.equal(parseIP("1:2:3:4:5:6:7"), null);
  assert.equal(parseIP("fe80::1%eth0"), null);
  assert.equal(parseIP("epdg.example.net"), null);
});

test("the ePDG address is blank, a unicast IP or a host name", () => {
  assert.equal(epdgAddressError(""), undefined);
  assert.equal(epdgAddressError("  "), undefined);
  assert.equal(epdgAddressError("203.0.113.10"), undefined);
  assert.equal(epdgAddressError("2001:db8::10"), undefined);
  assert.equal(epdgAddressError("ePDG.Example.NET"), undefined);
  assert.equal(epdgAddressError("epdg.epc.mnc001.mcc001.pub.3gppnetwork.org"), undefined);
  for (const bad of ["0.0.0.0", "127.0.0.1", "::1", "::", "224.0.0.1", "ff02::1", "::ffff:127.0.0.1"]) {
    assert.ok(epdgAddressError(bad), bad);
  }
  for (const bad of ["epdg", "epdg_1.example.net", "-epdg.example.net", "epdg.example.1", "http://epdg.example.net"]) {
    assert.ok(epdgAddressError(bad), bad);
  }
});

test("the DNS server is blank or an IP address", () => {
  assert.equal(resolverError(""), undefined);
  assert.equal(resolverError("192.168.1.1"), undefined);
  assert.equal(resolverError("127.0.0.53"), undefined); // loopback is allowed
  assert.equal(resolverError("2001:4860:4860::8888"), undefined);
  for (const bad of ["dns.example.net", "0.0.0.0", "::", "239.1.1.1", "8.8.8"]) {
    assert.ok(resolverError(bad), bad);
  }
});

test("identities reduce to the user part the server matches", () => {
  assert.equal(identityUser("sip:001010000009901@ims.mnc001.mcc001.3gppnetwork.org"), "001010000009901");
  assert.equal(identityUser("tel:+15550009901"), "15550009901");
  assert.equal(identityUser("tel:+15550009901;phone-context=x"), "15550009901");
  assert.equal(identityUser("001010000009901@ims.example"), "001010000009901");
  assert.equal(identityUser("+15550009901"), "15550009901");
  assert.deepEqual(
    identityKeys(["001010000009901", "15550009901", "sip:15550009901@ims.example", "tel:+15550009901", "", null, undefined]),
    ["001010000009901", "15550009901"],
  );
});

test("cell access and age read plainly", () => {
  assert.equal(cellAccessLabel("3GPP-E-UTRAN-FDD"), "LTE");
  assert.equal(cellAccessLabel("3GPP-NR-TDD"), "5G NR");
  assert.equal(cellAccessLabel("3GPP-UTRAN-FDD"), "3G");
  assert.equal(cellAccessLabel(""), "");
  assert.equal(cellAccessLabel("other"), "other");
  assert.equal(ageText(45), "45 s");
  assert.equal(ageText(180), "3 min");
  assert.equal(ageText(7500), "2 h 5 min");
  assert.equal(ageText(7200), "2 h");
  assert.equal(ageText(3 * 86400), "3 days");
});
