# ADR-0040 (descriptive filename: cause-next-to-symptom): Show the cause next to the symptom

- **Status:** Accepted (owner item 7, 2026-12-17). Built; not yet verified on a live lab.
- **Date:** 2026-12-17
- **Relates to:** ADR-0028 (the ePDG check), ADR-0023 (dynamic routing)
- **Note:** if another branch takes number 0040, rename this file; nothing refers to the number.

## Context

A Health page that says "Diameter peer ... Closed" or "ePDG not reachable" leaves the operator to
find the cause. Two real incidents: OSPF to the upstream router stuck in ExStart (an MTU mismatch
between a 9000-byte host interface and a 1500-byte router VLAN interface), so no routes were
learned and the traffic to the PCRF left by the management interface's default route; and an ePDG
process crash-looping, which the check reported as "not reachable" although the host answered with
ICMP port unreachable.

## Decision

1. **Diagnosis of a down peer** (Diameter peers, the N5 SCP, the ePDG address). The **agent**
   runs it (`POST /v1/diag/peers`): it sees the host's real resolver files and routing tables,
   and is the one place for the cache and the rate limit. It resolves the name and says which
   resolver answered (`/etc/hosts` or a DNS server), runs `ip route get` plus `ip route show to
   match` (interface, gateway, route source: connected, static, OSPF, BGP, default), flags a route
   that is a default route or leaves by the interface of the default route, and tries one TCP or
   SCTP connection (ok, refused, timeout, unreachable). Everything is read-only.
2. **Limits.** At most 16 targets per request, 8 probes at a time, answers cached 20 s, a token
   bucket of 24 new probes refilled one per 2 s; hostnames and ports are validated; no shell.
3. **Where it shows.** The API picks the targets from the deployed site (the Rx peer's port, the
   charging peers and their transport, EasyIMS's own functions, the N5 SCP) and attaches the
   result to the peer on Health (`diagnosis`, `http_peers`, the ePDG result). The cause is also
   appended to the function's problem line, so the Overview shows it without further work.
4. **ePDG probe.** `no_route` joins `unreachable` (ICMP port unreachable: nothing listens) and
   `no_answer` (silence), each with its own hint and summary.
5. **OSPF neighbors.** Hints distinguish ExStart/Exchange (MTU, naming our interface MTU, which
   FRR reports as `mtuBytes`), Init, and 2-Way (normal against another DROther). A **ping at
   our MTU / at 1500** with the don't-fragment bit runs through the agent
   (`POST /v1/diag/pmtu`, API `POST /network/routing/ospf/mtu-test`, network-write permission): only
   to a directly connected address on the named interface, once per 2 s.

## Consequences

SCTP connect tests need the kernel's SCTP; without it the result says so. A silent MTU black hole
still looks like "no answer": the hint says to try 1500 as well.
