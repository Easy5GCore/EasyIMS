# Diagnostics and support bundle API

Troubleshooting without a shell. The tools below run on this node as short root jobs (the API process has no raw
sockets, netlink or journal access), with fixed limits, and the answer comes back through the API. They work on a
standby with the owner token. Permission: `diag.run` (admin and operator). The page is System, Diagnostics.

| Method and path | What it does |
| --- | --- |
| GET `/diag` | the tools, their limits, the units whose journal can be read |
| POST `/diag/ping` | ping (1 to 20 packets, up to 1472 payload bytes) |
| POST `/diag/traceroute` | traceroute (udp, icmp, tcp) or mtr, at most 30 hops |
| POST `/diag/dig` | one dig query, against the node's resolvers or a server you give |
| POST `/diag/port` | TCP connect, or a UDP datagram, to a host and port |
| POST `/diag/dump` | `ip` addr, link, route, route6, rule, neigh, or `ss -s` |
| POST `/diag/sockets` | `ss` with protocol, listening, process and port filters |
| POST `/diag/journal` | the last lines of one unit of the node, or the kernel; secret-looking values are masked |
| POST `/diag/capture` | tcpdump into a file: interface or `any`, a filter, seconds (max 120), packets (max 200 000), bytes (max 64 MiB) |
| GET, DELETE `/diag/captures/{id}` | download or delete a finished capture (pcap) |
| POST `/support/bundle` | the support bundle: a tar.gz of versions, unit status, journals, redacted configuration, HA state, network and disk, capped at 4 to 256 MiB |
| GET, DELETE `/support/bundle/{id}` | download or delete a bundle |
| GET `/diag/jobs`, `/diag/jobs/{id}`, POST `/diag/jobs/{id}/cancel` | follow or cancel a job |

A quick tool answers 200 with the job and its result (`result.output`, `result.exit_code`). If it is still running
after 25 s the answer is 202: poll `/diag/jobs/{id}`. A capture or a bundle always answers 202; when the job
`succeeded`, the file is at the path in `download`.

Limits: one capture at a time per node (a second one gets 409 `diag.busy`), and a tool is run by one request at a
time. The node keeps the newest five captures and three bundles. Arguments are checked twice, are never put in a
shell string, and a filter may use only letters, digits, space and `. : / _ - ( ) [ ] ! & | < > = + * % ,`.

A capture holds subscriber traffic and a bundle holds configuration: every start, download and delete is audited
(`diag.capture`, `diag.capture.download`, `support.bundle`, ...). The bundle's secrets are masked by the shared rules
(passwords, tokens, keys, credentials in URLs, PEM private keys) plus the product's own; a private key file is never
included. The manifest is the last member of the archive and is also the job result.
