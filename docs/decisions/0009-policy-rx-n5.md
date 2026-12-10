# ADR-0009: Policy: Rx for VoLTE, N5 for VoNR (upstream module, patched in if needed), degraded mode without either

- **Amended by [ADR-0022](0022-align-with-reference-vm103.md)** (VM 103 baseline: archive packages, MariaDB, Rx+N5 script, DNS-less default).
- **Status:** Proposed. Q1 answered: EasyIMS never registers with the core's NRF
- **Date:** 2026-12-10
- **Research:** [08-policy-charging-emergency.md](../research/08-policy-charging-emergency.md), [01-kamailio-ims.md](../research/01-kamailio-ims.md) §7

## Context

- **Rx is optional for calls to connect.** VoLTE calls connect without it, on the QCI 5 bearer, but some handsets drop calls after about 8 s without a dedicated bearer.
- **The PCRF rejects unknown Diameter peers.** The Open5GS PCRF needs a `ConnectPeer` entry for the P-CSCF.
- **VoNR has no Rx path.** The Open5GS PCF has no Rx, only N5 (`Npcf_PolicyAuthorization`).
- **No released Kamailio supports N5.** Upstream PR #5068 (`ims_qos_n5`) went under maintainer review on 2026-12-08.
- **docker_open5gs works around it in script,** with blocking HTTP/2 calls and no plain-HTTP callback server.
- **EPS fallback is unavailable:** Open5GS has no N26.

## Options considered (VoNR)

| Option | Pros | Cons |
|---|---|---|
| **Upstream `ims_qos_n5`**: use the release when it ships; before that, carry the PR as a documented patch on an EasyIMS-built Kamailio package | Upstream code, and our patch disappears once it's released | We must build Kamailio packages until then. PR churn |
| Script-based N5 (docker_open5gs approach) | Already exists | Blocking calls on SIP workers, no callback handling, fragile |
| EasyIMS Go "AF shim" sidecar | Full control | New telecom code we'd own. Duplicates upstream work |
| No N5 in v1 | Simplest | VoNR calls run without 5QI 1, which risks drops on some UEs |

## Decision

- **VoLTE:** Rx through `ims_qos`, enabled once the operator has added the PCRF peer. Until then the UI shows "QoS degraded", with an optional "require QoS" policy (503 when unavailable).
- **VoNR:** ship **without N5** until `ims_qos_n5` is available. In Phase 4, evaluate the PR:
  - if it is still unreleased but sound, carry it as a patch, flagged **experimental**;
  - the Go AF shim is the documented fallback if the PR stalls.
- **AF registration with the NRF:** never (owner decision, Q1). PCF discovery happens through NRF/BSF lookups only, or a configured PCF address.

## Consequences

- A "QoS status" indicator per access type: VoLTE Rx up or degraded; VoNR N5 active, experimental or off.
- The device test matrix must cover behaviour with and without a dedicated bearer.
- EPS fallback is documented as unavailable with Open5GS.
