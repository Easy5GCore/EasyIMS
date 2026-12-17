# ADR-0045: Packet core status from the core's Prometheus metrics

Status: accepted (descriptive filename; the number may be taken by another branch).

## Context

When a radio is connected to the core but its cell is off air, it looks like an IMS problem. EasyIMS
never controls the core, but Open5GS functions expose Prometheus metrics (`metrics:` in each yaml).

## Decision

- The packet-core profile carries up to one metrics endpoint (`host:port`) per function: MME, AMF, SMF,
  UPF, PCF. They are validated on save (known function, one each, unicast IP or host name, port, no
  link-local) and versioned in the settings history with the rest of the profile.
- The API server reads `GET /metrics` of each endpoint over plain HTTP: 3 s timeout, 4 MiB cap, no
  redirects, no proxy, results cached 10 s, polled every 30 s by a background watcher. Read-only.
- Metric names are Open5GS's (`src/<nf>/metrics.c`): `enb`, `enb_ue`, `mme_session`, `gnb`, `ran_ue`,
  `amf_session`, `fivegs_amffunction_rm_registeredsubnbr`, `gtp2_sessions_active`,
  `fivegs_smffunction_sm_sessionnbr`, `bearers_active`, `fivegs_upffunction_upf_sessionnbr`,
  `fivegs_pcffunction_pa_sessionnbr`. Series of one name are summed; negative values count as zero.
- No metric carries a per-radio label, so there are totals only.
- "Radio connected, no phone for 15 minutes" needs memory: the watcher records the last time a UE was
  connected through the radio (4G: `enb_ue` above zero or the session count changing; 5G: `ran_ue` or
  the AMF registration, paging and authentication counters moving). It is in memory only and starts
  again after a restart or an endpoint change, which the status says.

## Consequences

The Packet core page and the Overview show radios, phones and sessions and the signals. The default
`127.0.0.x` metrics bind of Open5GS isn't reachable from EasyIMS: the core's administrator must bind
the metrics server to an address EasyIMS can reach.
