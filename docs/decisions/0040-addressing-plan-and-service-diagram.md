# ADR-0040: Addressing plan in the IMS setup wizard and the Service bindings diagram

- **Status:** Accepted (owner request, 2026-12-17). Built; unit tested. Not yet exercised on a live host.
- **Date:** 2026-12-17
- **Relates to:** ADR-0011 (service addresses), ADR-0010 (network transactions), ADR-0023 (dynamic routing)
- **Numbering:** descriptive filename; another branch may also take 0040.

## Context

Service addresses were chosen one by one: the wizard asked for the P-CSCF address, the Network page's
lanes view moved services between host addresses. A routed layout (every service a `/32` on a dummy
interface, announced by OSPF or BGP) needs about ten addresses that must not clash with each other,
the host, the packet core or the UE pools, and nothing showed how an address is reached.

## Decision

1. **A plan, not a new setting.** `ims.PlanAddresses` takes the wizard's site, a mode and a subnet and
   edits the site through the existing `ApplyBindings`, so the plan can only set what the Service
   addresses page can set (P-CSCF, media, Rx/N5, Ut, MM1, PSTN media, trunks). Loopback services stay
   loopback. Nothing is saved or configured on the host.
   - L3: the pool is a subnet the operator reserves; each service gets the next free address, one
     `/32` each. Refused when it overlaps a UE pool or a directly connected (non-dummy) subnet.
   - L2: the pool is an interface's subnet; the gateway and host addresses are excluded.
   - Addresses a service already has inside the subnet are kept, so the plan is idempotent.
   - Validation (same function, `assign=false`): outside the subnet, network or broadcast, gateway,
     inside a UE pool, duplicates (a warning in L3), and a host address list of what is still to be
     configured.
2. **Probe is optional and read-only.** `POST /v1/net/probe` on the agent sends one UDP byte to each
   candidate (at most 64, IPv4, inside the interface's own subnets, socket bound to the interface) so
   the kernel ARPs, then reads the neighbour table. It needs `config.write` at the API.
3. **API:** `POST /ims/addressing/plan` (config.read; config.write with probe). `GET /ims/bindings`
   gains `network` (UE pools, OSPF/BGP, announced prefixes) and each host gains `kind` and `gateway`.
4. **Diagram:** the Service bindings tab draws those real bindings (`web/src/lib/servicemap.ts`
   builds the model, `ServiceDiagram.tsx` draws it) in the L3 and L2 styles of the owner's reference
   design. Editing goes through the existing change, save, review and apply flow; the lanes view stays
   as "By address" for drag and drop.

## Consequences

- The wizard cannot create the dummy interface or the routing announcement; it lists the addresses to
  add and links to the Network page. A later step could stage them in the network model.
- The diagram shows one layout (L3 if any service sits on a dummy interface, else L2); mixed hosts
  show per-card reach.
