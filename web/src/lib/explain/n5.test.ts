// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { explain } from "./engine.ts";
import { tokenizeN5, tokenizeLogs } from "./tokenize.ts";
import { messageLook } from "./colors.ts";

// As the trace stores an N5 record: the P-CSCF's head, the body indented.
const req = [
  "POST http://scp.5gc.mnc001.mcc001.3gppnetwork.org:7777/npcf-policyauthorization/v1/app-sessions HTTP/2",
  "Content-Type: application/json",
  "3gpp-sbi-discovery-target-nf-type: PCF",
  "x-easyims-n5: registration",
  "",
  "{",
  '  "ascReqData": {',
  '    "medComponents": {',
  '      "0": {',
  '        "flowUsage": "AF_SIGNALLING"',
].join("\r\n");

test("N5: records tokenize against the N5 KB", () => {
  const lines = tokenizeN5(req, {});
  assert.equal(lines.length, 10);
  assert.equal(
    lines[0].ex?.().title.startsWith("Create an application session"),
    true,
  );
  assert.equal(lines[1].ex?.().known, true); // content-type
  assert.equal(lines[2].ex?.().known, true); // discovery header
  assert.equal(lines[6].tokens[1].text, '"ascReqData"');
  assert.equal(lines[6].ex?.().known, true);
  assert.equal(lines[8].ex?.().known, true); // map index "0"
  assert.equal(lines[9].ex?.().known, true); // flowUsage
  const ans = tokenizeN5("HTTP/2 403\r\nx-easyims-n5: call\r\n\r\n{}", {});
  assert.equal(ans[0].tokens[2].text, "403");
  assert.equal(ans[0].ex?.().known, true);
  assert.equal(
    explain("n5", "POST /npcf-policyauthorization/v1/app-sessions/3/delete")
      .known,
    true,
  );
});

test("N5: colors follow the server's error flag", () => {
  const base = { proto: "n5", method: "Delete", is_request: false };
  assert.equal(
    messageLook({ ...base, status: 404, error: false }).severity,
    "info",
  );
  assert.equal(messageLook({ ...base, status: 403, error: true }).tag, "N5!");
  assert.equal(
    messageLook({ ...base, status: 7, error: true }).severity,
    "error",
  );
  assert.equal(messageLook({ ...base, is_request: true, status: 0 }).tag, "N5");
});

test("N5: the P-CSCF's registration session log lines are known", () => {
  for (const [line, title] of [
    [
      "N5: creating the registration session for UE 10.45.0.2 (sip:001010000000002@ims.mnc001.mcc001.3gppnetwork.org)",
      "N5: registration session for 10.45.0.2",
    ],
    [
      "N5: registration session 3 created for UE 10.45.0.2",
      "N5: registration session 3 created",
    ],
    [
      "N5: registration session for UE 10.45.0.2 not created: HTTP 403 [{}]; the registration goes on without it",
      "N5: registration session refused or unanswered (403)",
    ],
    [
      "N5: registration session 3 of UE 10.45.0.2 kept (660s)",
      "N5: registration session 3 kept",
    ],
    [
      "N5: UE 10.45.0.2 de-registered (reg event from the S-CSCF): its registration session 3 is deleted",
      "N5: 10.45.0.2 de-registered (reg event)",
    ],
    [
      "N5: deleting registration session 3 of UE 10.45.0.2 (de-registration)",
      "N5: deleting registration session 3 (de-registration)",
    ],
    [
      "N5: registration session 3 of UE 10.45.0.2 deleted",
      "N5: registration session 3 deleted",
    ],
    [
      "N5: call session 7 of UE 10.45.0.9 already gone (HTTP 404)",
      "N5: call session 7 already gone",
    ],
    [
      "N5: deleting registration session 3 of UE 10.45.0.2 returned HTTP 500 []",
      "N5: delete of 3 answered 500",
    ],
    [
      "N5: POST /x from 192.0.2.41 is no PCF notification (404)",
      "N5: POST /x is not a PCF notification",
    ],
    [
      "N5: PCF terminate from 192.0.2.41 for session 99, which the P-CSCF does not know (204)",
      "N5: terminate for an unknown session",
    ],
    [
      "N5: PCF terminate from 192.0.2.41 for /n5/reg/3130/terminate, which the P-CSCF does not know (204)",
      "N5: terminate for an unknown session",
    ],
    [
      "N5: the PCF ended registration session 3 of UE 10.45.0.2 (PDU_SESSION_TERMINATION)",
      "N5: the PCF ended the registration session 3 (PDU_SESSION_TERMINATION)",
    ],
    [
      "N5: the PCF could not allocate the resources of call session 7 (Call-ID abc@10.45.0.9): ending the call",
      "N5: no resources for call session 7",
    ],
    [
      "N5: the PCF reports the signalling resources of UE 10.45.0.2 lost (session 3)",
      "N5: signalling resources of 10.45.0.2 lost",
    ],
    [
      "N5: UE 10.45.0.2 changed access (RAT NR, session 3)",
      "N5: 10.45.0.2 changed access (NR)",
    ],
    [
      "N5: UE 10.45.0.2 changed access (accessType NON_3GPP_ACCESS, RAT WLAN, session 3)",
      "N5: 10.45.0.2 changed access (WLAN)",
    ],
    [
      "N5: de-registering contact sip:001010000000002@10.45.0.2:5060 of UE 10.45.0.2: its registration session ended (terminated by the PCF: PDU_SESSION_TERMINATION)",
      "N5: de-registering 10.45.0.2",
    ],
    [
      "N5: UE 10.45.0.2 registered again after its registration session ended (signalling path lost): its contacts stay",
      "N5: 10.45.0.2 registered again; its contacts stay",
    ],
    [
      "N5: cannot read the contacts of UE 10.45.0.2 to de-register them",
      "N5: cannot read the contacts of 10.45.0.2",
    ],
    [
      "N5: the PCF reports QOS_NOTIF for call session 7 of UE 10.45.0.9",
      "N5: QOS_NOTIF on call session 7",
    ],
    [
      "N5: cannot end call abc@10.45.0.9: its dialog tags were not recorded",
      "N5: cannot end call abc@10.45.0.9",
    ],
    [
      "N5: call abc@10.45.0.9 has already ended",
      "N5: call abc@10.45.0.9 already ended",
    ],
    [
      "N5: call abc@10.45.0.9 ended (terminated by the PCF: PDU_SESSION_TERMINATION)",
      "N5: call abc@10.45.0.9 ended (terminated by the PCF: PDU_SESSION_TERMINATION)",
    ],
    [
      "N5: ending call abc@10.45.0.9 failed: 404 Dialog not found",
      "N5: ending call abc@10.45.0.9 failed (404)",
    ],
  ]) {
    const [l] = tokenizeLogs(
      [
        {
          ts: "2026-12-12T10:00:00Z",
          unit: "kamailio-pcscf.service",
          priority: 6,
          message: ` 7(123) INFO: <script>: ${line}`,
        },
      ],
      {},
    );
    const ex = l.ex?.();
    assert.equal(ex?.title, title, line);
  }
});

test("N5: the PCF's notifications are explained", () => {
  const term = [
    "POST http://203.0.113.20:7777/terminate HTTP/2",
    "content-type: application/json",
    "x-easyims-n5: call",
    "x-easyims-from: 192.0.2.41",
    "",
    "{",
    '  "resUri": "http://pcf/npcf-policyauthorization/v1/app-sessions/7",',
    '  "termCause": "PDU_SESSION_TERMINATION"',
    "}",
  ].join("\r\n");
  const seen = new Set(
    tokenizeN5(term).flatMap((t) => (t.ex ? [t.ex()?.id] : [])),
  );
  for (const id of [
    "n5.notify-terminate",
    "n5.header.easyims-from",
    "n5.key.resUri",
    "n5.key.termCause",
  ])
    assert.ok(seen.has(id), id);
  assert.equal(explain("n5", "POST /notify")?.id, "n5.notify-events");
  for (const k of ["key evSubsUri", "key evNotifs", "key ratType"])
    assert.ok(explain("n5", k), k);
});
