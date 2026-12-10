# Service bindings: loopback-first design

- **Status:** Proposed (Phase 0)
- **Date:** 2026-12-10
- **Evidence:** [research/09-host-os-networking.md](../research/09-host-os-networking.md) §A3/R5, [research/01-kamailio-ims.md](../research/01-kamailio-ims.md), [research/07-open5gs-integration.md](../research/07-open5gs-integration.md) §A7
- **Decision:** [ADR-0011](../decisions/0011-loopback-first-bindings.md)

## 1. Principles

1. **Internal NF traffic stays on the host.** CSCF↔CSCF, CSCF↔HSS, CSCF↔TAS, ng control, DNS and internal APIs bind to `127.0.10.0/24` (IPv4) and to ULA /128s on the dummy interface `ims0` (IPv6).
2. **Only functions that must be reached from outside get routable bindings:**
   - the P-CSCF access leg and IPsec ports;
   - `rtpengine@access` media;
   - Rx/N5 toward the core's PCRF/PCF;
   - the SBC carrier leg and `rtpengine@interconnect` media;
   - the Ut gateway and UE-facing DNS, when enabled;
   - the management UI.
3. **Never bind `0.0.0.0` or `::` by default.** The one exception is a documented, explicit "any address" binding that the admin picks for a service whose address is DHCP-assigned. The UI flags it in red as exposed on every interface.
4. **Nothing is hard-coded.** Interfaces and addresses are always references to objects in the network model, so renaming an interface or renumbering re-renders every dependent config through the config engine.
5. **IPv4 and IPv6 throughout.** Every binding slot accepts v4, v6 or both. Internal IPv6 uses the per-install ULA, because `lo` only has `::1`.

## 2. Binding classes (computed, not typed by the admin)

| Class | Rule | UI badge | Meaning |
|---|---|---|---|
| **Host-local** | `127.0.0.0/8` or `::1` | grey "host-local" | Cannot leave the host. 127/8 is martian on the wire, and `route_localnet` is never enabled. |
| **Internal** | An address on `ims0` (ULA /128 or a private /32 with `AddPrefixRoute=no`) that is not covered by any route advertised or exported off the host | blue "internal" | Reachable only on the host. The nftables anti-leak rule drops non-`lo` ingress to these addresses. |
| **Private network** | RFC 1918 / ULA / CGNAT address on a physical, VLAN or bond interface, or a routed `ims0` address the operator routes to | amber "private" | Reachable from the site network. |
| **Externally routable** | A global unicast address | red "external" | Reachable from wherever upstream routing allows. |

Each **binding slot** in a service definition declares what it *requires*:

| Requirement | Meaning | Allowed classes |
|---|---|---|
| `host-only` | Only local processes connect | host-local, internal |
| `reachable-from:ue-ims-pool` | UEs reach it through the UPF | private or external; or an `ims0` address that the core's network routes to the EasyIMS host |
| `reachable-from:core` | PCRF/PCF/NRF reach it | private or external |
| `reachable-from:carriers` | SIP carriers reach it | private (carrier VLAN) or external |
| `reachable-from:admins` | Management | any non-loopback; the admin chooses |

The validator rejects any binding whose class can't meet its requirement and explains why. For example: "The P-CSCF access leg cannot use 127.0.10.13: packets from the UPF tun to loopback are dropped as martians."

## 3. Default binding plan

`<access>`, `<carrier>` and `<mgmt>` are chosen in the setup wizard from detected addresses. Everything else is pre-filled.

| Service | Slot | Default address | Port(s) | Required reachability | Class |
|---|---|---|---|---|---|
| P-CSCF | Gm access SIP | `<access>` | 5060 UDP/TCP | ue-ims-pool | private / internal-routed |
| P-CSCF | IPsec protected ports | `<access>` | 5100–5131 (client), 6100–6131 (server) | ue-ims-pool | same |
| P-CSCF | Core SIP | `127.0.10.13`, `[ULA::13]` | 5060 | host-only | host-local |
| P-CSCF | Rx Diameter | `<core-facing>` | 3871 TCP | core | private |
| P-CSCF | N5 client / notification listener | `<core-facing>` | 7777 (configurable) | core | private |
| P-CSCF | RPC socket, metrics | Unix socket; `127.0.10.13` | —; 9101 | host-only | host-local |
| I-CSCF | SIP, Diameter, metrics | `127.0.10.11`, `[ULA::11]` | 4060, 3869, 9102 | host-only | host-local |
| S-CSCF | SIP, Diameter, metrics | `127.0.10.12`, `[ULA::12]` | 6060, 3870, 9103 | host-only | host-local |
| TAS | SIP, metrics | `127.0.10.31` | 5065, 9104 | host-only | host-local |
| Conference focus | SIP | `127.0.10.32` | 5070 | host-only | host-local |
| HSS (pyHSS) | Diameter, REST API, metrics | `127.0.10.21` | 3868, 8080, 9191 | host-only | host-local |
| rtpengine@access | ng control, HTTP ng and metrics | `127.0.10.41` | 2223, 9910 | host-only | host-local |
| rtpengine@access | Media `access` | `<access>` | 30000–39999 UDP | ue-ims-pool | private / internal-routed |
| rtpengine@access | Media `core` | `127.0.10.41` | same range | host-only | host-local |
| SBC | Core SIP | `127.0.10.51` | 5080 | host-only | host-local |
| SBC | Carrier SIP | `<carrier>` | 5060 UDP/TCP (5061 TLS) | carriers | private / external |
| rtpengine@interconnect | ng control, metrics | `127.0.10.42` | 2223, 9910 | host-only | host-local |
| rtpengine@interconnect | Media `carrier` (+ optional advertised public IP) | `<carrier>` | 40000–49999 UDP | carriers | private / external |
| DNS (BIND) | IMS zone | `[ULA::53]` on `ims0`, `127.0.10.53` | 53 | host-only | internal / host-local |
| DNS (UE-facing, optional) | Recursive or stub for UEs | `<access>` | 53 | ue-ims-pool | private |
| OpenXCAP (optional) | XCAP | `127.0.10.33` | 8000 | host-only | host-local |
| Ut gateway (optional) | HTTPS/HTTP | `<ut>` (often the internet-APN-reachable address) | 443/80 | ue-ims-pool (or internet pool) | private / external |
| easyims-api | Management UI/API | `<mgmt>` | 443 | admins | admin choice |
| easyims-api | Internal hook API, HEP collector | `127.0.10.80` | 8080, 9060 UDP | host-only | host-local |
| PostgreSQL, Valkey, agent | — | Unix sockets only | — | host-only | — |

**Reaching the access address.** `<access>` is either an address on a physical, VLAN or bond interface that the core's PGW/UPF routes to, or an `ims0` address (for example `10.250.0.1/32`) that the core's network routes to the EasyIMS host. The second option is the "dummy-ims0" pattern from the brief, which keeps the P-CSCF off the physical NIC's own address. Either way, EasyIMS adds its **own** route, `<UE IMS pool> via <core next hop>`, through the network engine.

## 4. Validation rules (run on every change to bindings, network or services)

1. The address exists in the network model (and will exist after any pending network transaction).
2. The class meets the slot's required reachability (§2).
3. No two services claim the same `(address, port, protocol)`, including port ranges. Existing non-EasyIMS listeners (`ss -lntup`) count as conflicts, for example another SIP or Diameter stack already listening.
4. IPv6 slots have a v6 address when the service is configured dual-stack. An IPv6 P-CSCF access leg needs an IPv6 UE pool on the core side (core requirements sheet).
5. The firewall plan has an allow rule for every non-host-only binding and an anti-leak rule for every internal address. Both are generated automatically.
6. A changed binding marks the dependent services dirty, and the UI shows the restart impact before apply: "P-CSCF restart: all UEs re-register", "rtpengine@interconnect restart: drops carrier calls".

## 5. UI flow (Service Bindings page)

The page shows one table row per slot: service, slot, description, address, port, transport, class badge, required reachability and status (bound / not bound / conflict). Editing a row takes five steps:
1. **Service:** the row being edited.
2. **Interface:** a picker of detected interfaces with their state.
3. **Address:** the addresses on that interface, with class badges. "Add address…" opens the network transaction flow inline.
4. **Purpose:** pre-filled from the slot, with an explanation of whether it must be externally routable and why.
5. **Apply:** validation runs, a diff of rendered configs is shown with the restart impact, and the change goes through the config engine (and the network engine, if an address was added).

A **topology view** (React Flow) draws every NF, its bindings and the links between them: Cx, Rx/N5, ISC, Gm, ng, carrier trunks, the packet core. Bindings are coloured by class, so it is obvious what is exposed. Clicking a node opens its service page.

## 6. Anti-leak and exposure controls

- nftables input drops packets to internal `ims0` addresses and to the ULA /48 unless `iifname "lo"`. Linux is weak-host, so without this an `ims0` address would answer on any interface.
- Every non-host-only binding gets an allow rule scoped to its source set:
  - UE pools for access;
  - carrier sets for interconnect;
  - core peers (PCRF/PCF) for Rx/N5;
  - management sources for the UI.
- Diagnostics include an **exposure audit**. It lists every listening socket on the host, its class, and whether the firewall exposes it, and flags any listener EasyIMS didn't expect.
