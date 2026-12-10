# ADR-0020: Emergency calling is unsupported in v1, and the product says so plainly

- **Status:** Proposed
- **Date:** 2026-12-10
- **Research:** [08-policy-charging-emergency.md](../research/08-policy-charging-emergency.md)

## Context

IMS emergency calling (TS 23.167) needs an E-CSCF, an LRF, PSAP connectivity, and emergency PDN/PDU session support in the packet core. What exists today:
- Kamailio has no E-CSCF or LRF, only sos detection and a `lost` module.
- The Open5GS AMF has no emergency support.
- The Open5GS MME maps emergency requests only onto a configured APN, and only for authenticated UEs.

Shipping a partial implementation could mislead operators about life-safety capability.

## Decision

- **Not supported in v1.** The UI, the docs and the setup wizard state this explicitly, and the admin acknowledges it during setup.
- **Configurable response:** the S-CSCF answers emergency URNs and the configured emergency numbers with a response the admin chooses, so UEs can try other means.
- **Lab test route (optional):** a carrier route for emergency numbers can be enabled with explicit warnings. It is never on by default and is audited.

## Consequences

- EasyIMS is not suitable where emergency calling is a regulatory requirement. The docs say so.
- Emergency support can be revisited when the components that would provide it mature.
