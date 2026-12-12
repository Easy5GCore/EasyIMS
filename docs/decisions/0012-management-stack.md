# ADR-0012: Management stack: a Go backend with a privileged agent, and a React/TypeScript UI

- **Status:** Accepted. Built: the Go `easyims-api` (chi and huma) and the privileged, allow-listed `easyims-agent`, plus the React/TypeScript UI. Per [ADR-0022](0022-align-with-reference-vm103.md), the MySQL driver replaces pgx
- **Date:** 2026-12-10
- **Research:** [11-technology-stack.md](../research/11-technology-stack.md)
- **Architecture:** [12-management-plane.md](../architecture/12-management-plane.md)

## Context

The backend must handle netlink, D-Bus/systemd, config rendering and validation, SIP and Diameter probes (including Digest-AKA with Milenage), PostgreSQL (plus read-only MongoDB for the optional Open5GS subscriber import), WebSockets and OpenAPI. It is installed on bare metal next to pyHSS's own Python environment.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **Go** | Single static binary with no runtime clash with pyHSS's Python. Strong libraries: vishvananda/netlink, godbus, go-systemd, pgx/sqlc/goose, huma, coder/websocket, sipgo, go-diameter (active again in 2026), Milenage, gopacket. Good concurrency for live streams | sipgo lacks Digest-AKA (about 200 lines to add). No Cx/Sh dictionaries in go-diameter (we write them) |
| Python (FastAPI) | Fast prototyping. python-diameter has Cx/Sh | Shares the host Python with pyHSS (packaging conflicts). Weaker SIP and AKA tooling |
| Rust | Safety, performance | Immature telecom crates. Slower to develop |

## Decision

**Backend:**
- Go 1.27 with chi and huma (OpenAPI 3.1), pgx, sqlc, goose, godbus, go-systemd and netlink.
- google/nftables for reading the ruleset; `nft -f` for atomic writes.
- coder/websocket, sipgo (+ an EasyIMS Digest-AKA extension), go-diameter (+ Cx/Sh/Rx dictionaries), free5gc Milenage, gopacket.
- Split into `easyims-api` (unprivileged) and `easyims-agent` (privileged, allow-listed).

**Frontend:**
- React 19, TypeScript, Vite 8, Tailwind 4, shadcn/ui (Base UI);
- TanStack Router and Query, an orval-generated API client;
- uPlot (live series), Recharts (summaries), React Flow (topology).

## Consequences

- One repository, one Go module, several binaries.
- The Digest-AKA support in sipgo and the go-diameter dictionaries become EasyIMS-maintained code. They are offered upstream.
- **Dependency notes:**
  - go-diameter depends on essentially one maintainer (R-21).
  - openapi-typescript and openapi-fetch are in maintenance mode, hence orval (R-24).
  - TypeScript 7 needs the TS6 API alias for typescript-eslint.
