// Run: npm --prefix web test   (node --test; Node strips the TS types)
// The P-CSCF's log lines about each UE's access: the record's lifecycle
// (route UE_ACCESS_FORGET, event_route[pcscf:contact-removed]) and
// the packet core's access reports (UE_ACCESS_POLICY, ims_qos patch 0030), and
// the end of a registration's Rx session (ims_qos patch 0031).
import { test } from "node:test";
import assert from "node:assert/strict";
import { tokenizeLogs } from "./tokenize.ts";

function titleOf(message: string): string | undefined {
  const [l] = tokenizeLogs([{ ts: "2026-12-13T10:00:00Z", unit: "kamailio-pcscf.service", priority: 6, message }], {});
  return l.ex?.()?.title;
}

test("access: the script's access lines are explained", () => {
  for (const [line, title] of [
    [
      "IMS: UE 10.46.0.7 changed access from 2 to 0 (0 LTE, 1 NR, 2 Wi-Fi), from rx: RAR Specific-Action 6, IP-CAN-Type 5, RAT-Type 1004",
      "10.46.0.7 changed access (2 to 0)",
    ],
    [
      "IMS: UE 10.46.0.7 changed access from 0 to 2 (0 LTE, 1 NR, 2 Wi-Fi), from sip: IEEE-802.11;i-wlan-node-id=a0b1c2d3e4f5",
      "10.46.0.7 changed access (0 to 2)",
    ],
    [
      "QoS: UE 10.46.0.7 left Wi-Fi: a call it has up runs on the default bearer until the UE updates it (re-INVITE or UPDATE), whose answer requests the voice bearer",
      "10.46.0.7 left Wi-Fi: its call keeps the default bearer for now",
    ],
    [
      "IMS: UE 10.46.0.7: the sip access of 1800000000 is older than the one recorded at 1800000200, dropped",
      "Older sip access of 10.46.0.7 dropped",
    ],
    [
      "IMS: contact sip:001010000009902@10.46.0.7:5060 of UE 10.46.0.7 expired; another contact of that address is still registered: its access stays",
      "A contact of 10.46.0.7 went (expired); its access stays",
    ],
    [
      "IMS: UE 10.46.0.7 is no longer registered (contact sip:001010000009902@10.46.0.7:5060 deregistered): its access record is removed",
      "10.46.0.7 no longer registered: access record removed",
    ],
    [
      "IMS: the packet core (rx) reports the access of UE 10.46.0.7: RAR Specific-Action 6, IP-CAN-Type 6, RAT-Type 0",
      "Packet core (rx) reports the access of 10.46.0.7",
    ],
    [
      "IMS: the report on UE 10.46.0.7 names no access type or RAT type: its access stays",
      "Report on 10.46.0.7 names no access",
    ],
    ["IMS: saving ue_acc failed: 500 Internal error", "Saving ue_acc failed (500)"],
    ["IMS: cannot read pcscf_location: the access records are not reconciled", "Access records not reconciled after the start"],
    ["IMS: access records reconciled with pcscf_location: 2 removed (UEs no longer registered)", "Access records reconciled (2 removed)"],
  ]) {
    assert.equal(titleOf(` 7(123) NOTICE: <script>: ${line}`), title, line);
  }
});

test("access: ims_qos's RAR access line is explained", () => {
  const t = titleOf(
    " 9(130) INFO: ims_qos [rx_rar.c:250]: rar_access_run(): RAR on the registration Rx session [pcscf.ims;123;4] of UE 10.46.0.7 reports its access: Specific-Action 6, IP-CAN-Type 6, RAT-Type 0, AN-GW 172.22.0.41",
  );
  assert.equal(t, "PCRF reports the access of 10.46.0.7 (RAR)");
});

test("access: ims_qos's line for the end of a gone contact's Rx session is explained (patch 0031)", () => {
  const t = titleOf(
    " 9(130) INFO: ims_qos [cdpeventprocessor.c:286]: cdp_cb_event_process(): Rx registration session [pcscf.ims;123;2] ended after its contact [sip:001010000009902@10.46.0.4:55143;transport=UDP] went: no contact is changed",
  );
  assert.equal(t, "Rx registration session of a contact that went has ended");
});

test("access: ims_qos's line for the contacts of an address whose connection ended is explained (patch 0031)", () => {
  const t = titleOf(
    " 9(130) INFO: ims_qos [cdpeventprocessor.c:242]: rx_reg_unregister_address(): Rx registration session [pcscf.ims;123;1] ended by the packet core: 1 other contact(s) received from UE 10.46.0.6 de-registered",
  );
  assert.equal(t, "Phone 10.46.0.6 lost its IMS connection: 1 more contact(s) de-registered");
});
