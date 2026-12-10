# ADR-0019: Observability: an in-app metrics collector with PostgreSQL rollups, a HEP collector, journald

- **Status:** Proposed
- **Date:** 2026-12-10
- **Research:** [11-technology-stack.md](../research/11-technology-stack.md) §3/§5
- **Architecture:** [12-management-plane.md](../architecture/12-management-plane.md) §5–§6

## Context

The dashboard needs real time series: registrations, calls, RTP, Diameter and host. The diagnostics need SIP and Diameter traces. The appliance should not have to run a full monitoring stack.

## Options considered

| Option | Pros | Cons |
|---|---|---|
| **In-app collector + PostgreSQL rollups** | No extra services. Every component already exposes Prometheus metrics | We write the rollup logic |
| Local Prometheus | Standard | Another service and storage. Downsampling not built in |
| VictoriaMetrics single-node | Efficient | Downsampling is Enterprise-only. Another service |
| TimescaleDB | Integrated with PostgreSQL | The useful features are under the Timescale License |
| Homer for SIP | Mature UI | A heavy extra stack |

## Decision

- **Metrics:** a collector in `easyims-api` scrapes Kamailio `xhttp_prom`, rtpengine `/metrics`, and pyHSS every 10 s, keeps a 1-hour ring buffer in memory, and writes 1-minute and 1-hour rollups to partitioned PostgreSQL tables. The data is re-exported on `/metrics` for an external Prometheus.
- **SIP tracing:** Kamailio `siptrace` sends HEPv3 to an in-app collector, scoped and time-boxed. Optional forwarding to Homer.
- **Diameter tracing:** on-demand, bounded pcap.
- **Logs:** journald, streamed through the agent with redaction.
- **CDRs:** from dialog events into PostgreSQL.

## Consequences

- No fabricated numbers: every dashboard card names its source and shows "no data" when the source is down.
- VictoriaMetrics is documented as the scale-out option.
