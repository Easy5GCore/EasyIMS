# ADR-0011: Loopback-first service bindings with computed exposure classes

- **Amended by [ADR-0022](0022-align-with-reference-vm103.md)** (VM 103 addresses), **[ADR-0025](0025-pstn-asterisk-gateway.md)** (PSTN trunk and gateway slots instead of the SBC carrier leg) and **[ADR-0026](0026-confirm-or-rollback-and-version-history.md)** (moving a slot is a confirm-or-rollback transaction).
- **Status:** Accepted as amended; built in part. Built: the service-address slots, with the side each faces and who must reach it (`internal/ims/bindings.go`). Their checks refuse an address not on the host, a loopback address that something outside must reach, and clashes, and the generated firewall rules follow the slots. Not built: the internal NFs use the VM 103 loopback addresses (`127.0.1.x` on `lo`: the I-CSCF, S-CSCF, HSS, PSTN gateway, SMSC, TAS, conference focus and charging gateway), with no `127.0.10.0/24` block (only the trace collector is at `127.0.10.80`) and no `ims0` dummy or ULA addresses. Used live in the dev lab: on 2026-12-13 the EasyIMS VM's outside-facing services got their own addresses (P-CSCF, media, DNS, Ut, Rx/N5 and the PSTN trunk), with the firewall rules generated from them, and the real-phone VoLTE and 4G↔5G calls that night (real eNodeB and gNodeB, Open5GS 2.8.0) used them, with every internal NF on loopback. The checks' refusals are covered by unit tests only. Not verified: moving the P-CSCF and the trunk address as the acceptance cases NET-12 and NET-13 of the [final acceptance test](../testing/final-acceptance-test.md) describe
- **Date:** 2026-12-10
- **Research** (local notes, not published): `09-host-os-networking.md` §A3/R5, `07-open5gs-integration.md` §A7
- **Architecture:** [10-service-bindings.md](../architecture/10-service-bindings.md)

## Context

Internal IMS traffic should not touch the physical network. Only a few services need external reachability. The admin must see clearly what is exposed, and nothing should bind to `0.0.0.0` by default.

Facts on Linux:
- Any 127/8 address binds with no configuration (tested).
- 127/8 traffic is martian off the host.
- Only `::1` exists for IPv6.
- systemd-resolved ignores loopback for per-link DNS.
- Packets from the UPF tun to 127/8 are dropped, so the P-CSCF access leg can't be loopback.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **127.0.10.0/24 aliases + ULA /128s on a dummy `ims0`** | No IPv4 setup needed. IPv6 parity. `ims0` is a first-class object EasyIMS can roll back. resolved can route the IMS zone to it | Needs an anti-leak firewall rule (weak host model) |
| A private /24 on `ims0` for everything | Uniform | Needs anti-leak handling anyway, and risks collisions with site networks |
| Bind everything to `0.0.0.0` | Trivial | Exposes every internal NF. Rejected by the brief |

## Decision

- Internal NFs bind to `127.0.10.x` and to ULA /128s on `ims0`, from a random RFC 4193 /48 generated per install.
- Externally reached slots (P-CSCF access, media, SBC carrier, Ut, UI, Rx/N5 toward the core) bind to chosen addresses. *(As built: the PSTN gateway's trunk and RTP slots replace the SBC carrier leg, ADR-0025.)*
- Every slot declares the reachability it **requires**. Its exposure **class** (host-local, internal, private, external) is computed from the address, and the validator rejects a mismatch.
- `route_localnet` and a global `ip_nonlocal_bind` are never set.

## Consequences

- The Service Bindings page and the topology view render the classes.
- The firewall generator adds allow rules for every exposed slot and anti-leak drops for internal addresses.
- The address block can be changed, and the wizard checks for collisions, including with existing listeners on the host.
