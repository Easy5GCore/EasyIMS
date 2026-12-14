# ADR-0020: Emergency calling is unsupported in v1, and the product says so plainly

- **Amended by [ADR-0025](0025-pstn-asterisk-gateway.md)** (2026-12-12; owner decision 2026-12-11): **no 911 routing at all, not even a lab route.** `999` is a test number that stands in for 911 and is answered locally. See [the amendment](#amendment-2026-12-12-no-911-999-is-a-test-number).
- **Status:** Accepted as amended. Built 2026-12-12. The `999` test number was answered locally in the dev lab's regression run (2026-12-13); the emergency cases as a whole (EMG) run in the [final acceptance test](../testing/final-acceptance-test.md)
- **Date:** 2026-12-10
- **Research** (local notes, not published): `08-policy-charging-emergency.md`

## Context

IMS emergency calling (TS 23.167) needs an E-CSCF, an LRF, PSAP connectivity, and emergency PDN/PDU session support in the packet core. What exists today:
- Kamailio has no E-CSCF or LRF, only sos detection and a `lost` module.
- The Open5GS AMF has no emergency support.
- The Open5GS MME maps emergency requests only onto a configured APN, and only for authenticated UEs.

Shipping a partial implementation could mislead operators about life-safety capability.

## Decision

- **Not supported in v1.** The UI, the docs and the setup wizard state this explicitly, and the admin acknowledges it during setup.
- **Configurable response:** the S-CSCF answers emergency URNs and the configured emergency numbers with a response the admin chooses, so UEs can try other means.
- **Lab test route (optional):** a carrier route for emergency numbers can be enabled with explicit warnings. It is never on by default and is audited. *(Withdrawn by ADR-0025: no route may match an emergency number. `999` is the test number instead.)*

## Consequences

- EasyIMS is not suitable where emergency calling is a regulatory requirement. The docs say so.
- Emergency support can be revisited when the components that would provide it mature.

## Amendment (2026-12-12): no 911; 999 is a test number

The owner decided on 2026-12-11 (research note 14, [ADR-0025](0025-pstn-asterisk-gateway.md)) that there is no 911 routing, and that `999` stands in for 911 in emergency-routing tests. As built (`internal/ims/pstn.go`, the S-CSCF's `pstn.cfg`, the gateway's dialplan):

- **Refused at the S-CSCF.** `route[EMERGENCY]` runs first in `route[PSTN_handling]`, for every originating initial INVITE (`route[FINAL_ORIG]`). It catches `urn:service:sos` and the configured emergency numbers (default **911 and 933**) and answers with the configured response. They are never routed.
  - The default response is **380 with an `application/3gpp-ims+xml` alternative-service body of type `emergency`**, reason "Emergency calls are not supported", so the UE tries another domain.
  - 403, 404, 488, 500 and 503 can be chosen instead.
- **Refused again at the gateway.** The Asterisk gateway's `[from-ims]` context refuses emergency numbers again (cause 21) before short codes and routes.
- **Never sent to a carrier.**
  - The site validator refuses a route that would match an emergency number, and a short code or DID that is one.
  - The PSTN page's checks and the number tester report emergency numbers as never routed.
  - There is no lab test route, and no setting to enable one.
- **`999` is a test number, not an emergency number.** It is a default short code (`emergency_test`) that the gateway answers locally, logs, beeps and reads back. It never reaches a carrier. It can be disabled like any short code, and it can't be added to the emergency numbers while it is a short code.
- **Disclosure.** The PSTN Breakout page states plainly that emergency calls are not routed.
- **Setup-time acknowledgement** (built 2026-12-12; unverified until Phase 8). The IMS setup wizard's Review step has a required **No emergency calling** checkbox with the statement (`internal/ims/emergency.go`, versioned).
  - The wizard records the acknowledgement (`POST /api/v1/ims/emergency-ack`) before it deploys. It is stored apart from the site, in `app_settings` row `ims.emergency_ack`, so a site rollback can't undo it. It records the user name and ID and the time, and writes audit record `ims.emergency_ack`. The first acknowledgement is kept.
  - The API refuses a deployment from the wizard, and the first deployment of a site from any page, until it is acknowledged. Sites that were already deployed keep deploying from the PSTN, SMS and MMTel pages until the wizard deploys again.
  - A new statement version asks again.
  - The stored acknowledgement is shown read-only in the wizard and in the PSTN Breakout page's emergency notice.
