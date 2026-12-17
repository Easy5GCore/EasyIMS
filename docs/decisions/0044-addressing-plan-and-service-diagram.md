# ADR-0044: Addressing plan in the IMS setup wizard and the Service bindings diagram

- **Status:** Accepted (owner request, 2026-12-17). Built; unit tested. Not yet exercised on a live host (the host side, decision 5, added the same day).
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

5. **Host side of an L3 plan (added 2026-12-17).** Accepting an L3 plan also stages the network changes
   that make the `/32`s real, through the Network page's own path; the wizard never applies anything.
   - `network.PlanServiceHost` (`internal/network/servicehost.go`) takes the current network model and
     the plan's addresses and returns an edited copy plus a description of what changed. It is pure.
   - **One shared dummy, `ims0`** holds every service `/32`. Reasons: the model already gives a dummy
     any number of addresses (`Interface.Addresses`), the Network page proposes `ims0` and its lanes view
     groups addresses per interface, a service moving to another address needs no new link, and
     one dummy per service would add about ten networkd units for no routing benefit (announcements
     are per prefix, not per interface). An existing `ims0` dummy is reused; if the name belongs to
     another kind of link the next free `imsN` is used.
   - **Announcements** use the existing `Routing.Advertise` entries (`service-address`, on the holding
     interface). A new entry uses the protocols of the existing `service-address` entries (the
     operator's practice); with none, OSPF when set up (the interior protocol carries host routes;
     the BGP session is often only the one that learns the UE pools), else BGP with an IPv4
     neighbor. No raw FRR text. Existing entries are never changed.
   - **No routing configured:** the dummy and addresses are still created, `no_routing` is set and the
     wizard says in plain words that the upstream router needs static routes to the `/32`s.
   - **Idempotent:** an address already on an interface of the model, and an announcement already
     present, are skipped; a second run returns `changed=false` and an identical model. A plan
     address on the host outside the model (an unmanaged interface) is not added, with a note.
   - **Flow:** `POST /ims/addressing/host-plan` (network.read) derives the model from `Service.Current`,
     validates it with `Model.Validate` (problems block the button) and returns it. The wizard
     lists the interface, addresses and announcements, then stores the model in `sessionStorage` and
     opens the Network page, which takes it as its draft and opens the standard review (preview,
     `nft -c`, `vtysh -C`, apply, confirm-or-rollback; network.write). The wizard's site (IMS
     config) deploys separately, as before.
   - L2 is unchanged: the addresses live on the interface's subnet and are only listed.

## Consequences

- Deploying the IMS site and applying the network change are two reviewed steps (two permissions,
  two histories). The wizard does not order them; the `/32`s should be on the host before phones
  register, and the card keeps showing "to add" until they are.
- The staged model is a whole-model draft derived at the click. If the network changed in between,
  the Network page's review shows the difference as usual.

- The diagram shows one layout (L3 if any service sits on a dummy interface, else L2); mixed hosts
  show per-card reach.
