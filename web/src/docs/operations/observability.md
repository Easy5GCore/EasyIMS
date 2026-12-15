---
title: Observability (metrics and dashboards)
summary: The Prometheus and Grafana stack built into EasyIMS, the dashboards including IMS: PSTN breakout, which metrics matter, the Health page, and retention settings.
order: 3
routes: [/dashboards, /health]
settings: ["metrics.*"]
tags: [Prometheus, Grafana, metrics, dashboards, exporter, health, retention, scrape interval, KPI, registrations, active calls, MOS, jitter, packet loss, ASR, Diameter, PSTN breakout, crash, coredump, acknowledge]
---

EasyIMS collects metrics from every component and shows them on ready-made Grafana dashboards inside the GUI. The **Health** page shows the live state of each service right now; the **Dashboards** page shows how things changed over time.

![Metrics and logs](img/operations-observability-stack.svg "How metrics reach the dashboards, and how logs reach the live log and your log server")

## Concepts

- **Health** answers "is it working now?": is each daemon up, are its Diameter peers connected, do the IMS names resolve.
- **Metrics** answer "how is it doing, and since when?": registrations, active calls, response codes, Diameter latency, media quality, CPU and memory, as time series.
- **Logs** and the **call trace** answer "why?" for one event. See [Logs](/docs/operations/logs) and [Call trace](/docs/operations/call-trace).

Prometheus pulls ("scrapes") each component's metrics endpoint at a fixed interval and stores the samples; Grafana queries Prometheus and draws dashboards.

## How EasyIMS does it

| Source | What it exposes | Endpoint (loopback) |
|---|---|---|
| P-CSCF, I-CSCF, S-CSCF | Kamailio statistics (`xhttp_prom`): registrations, dialogs, transactions by response class, Diameter (cdp) | `9161`, `9162`, `9163` |
| Media (rtpengine) | Sessions, packets, MOS, jitter, packet loss, round-trip time | `9164` |
| HSS (pyHSS) | Diameter requests and answers | `9191` |
| PSTN gateway (Asterisk) | Calls, channels, endpoint and registration state (`res_prometheus`), when the gateway is on | `9188` |
| TAS (Kamailio) and `easyims-mmtel` | The TAS's Kamailio statistics, and the MMTel service decisions, Ut requests and conferences, when MMTel is on | `9165`, `9166` |
| SMSC | Messages, queue and delivery attempts, when the built-in SMSC is on | `8092` |
| Charging gateway (`easyims-chfgw`) | Ro requests and CHF answers, when charging uses a CHF | `9167` |
| FRR | Neighbours and routes (FRR exporter), when dynamic routing is on | `9342` |
| Host | CPU, memory, disk, and the systemd state of the IMS units (node exporter) | `9100` |
| MariaDB, Redis | Database and cache exporters | `9104`, `9121` |
| Prometheus | Its own health | `9090` |

Everything listens on `127.0.0.1` only; nothing is reachable from the network.

**Grafana** has no network port at all: it listens on a Unix socket, and `easyims-api` serves it under `/grafana/` after checking your EasyIMS session. Your Grafana role follows your EasyIMS permissions:

| EasyIMS permission | Grafana role |
|---|---|
| `users.manage` | Admin |
| `config.write` | Editor |
| `services.read` | Viewer |
| none of these | Refused ("your EasyIMS role does not include the dashboards") |

Grafana's own login form, basic authentication, anonymous access, sign-up, plugin installation, public dashboards and external snapshots are all off.

## The dashboards

All in the Grafana folder **EasyIMS**, read-only, refreshing every 30 seconds, showing the last 6 hours by default.

| Dashboard | What it shows | Use it for |
|---|---|---|
| **IMS overview** (home) | Service health; registered IMPUs and contacts; active calls; media sessions; INVITE answer ratio over 1 h; SIP final responses by class; Diameter; media quality; HSS; host | The daily glance. A drop in registered contacts or the answer ratio is the earliest sign of trouble |
| **IMS: CSCFs** | Per role (pick it with `$role`): SIP traffic, transactions, TCP connections, memory, Diameter | Load and errors on one CSCF |
| **IMS: HSS and Diameter** | pyHSS, Cx at the CSCFs, Rx at the P-CSCF, the Diameter stack per CSCF | Authentication and QoS problems, Diameter latency and errors |
| **IMS: Media (rtpengine)** | Sessions and packets; voice quality from RTCP (MOS, jitter, packet loss, round-trip time); control protocol and ports | Audio quality complaints; port exhaustion |
| **IMS: Host and data stores** | Host resources, IMS units' systemd state, MariaDB, Redis, Prometheus | Capacity, restarts |
| **IMS: PSTN breakout** | Gateway: metrics, service state, calls and channels now and over time, call rate, uptime. Carrier trunks: trunk state, trunk registration, channels per trunk, and the gateway's IMS side | Trunk outages, registration flaps, channel usage against your limits, unusual call rates (toll fraud) |
| **IMS: SMS** | The SMSC: service state, messages in and out, the queue, delivery reports, expired messages, SMPP sessions | Messages that wait, expire or fail |
| **IMS: MMTel services** | The TAS and `easyims-mmtel`: service decisions and their time, requests from the S-CSCF, dialled feature codes, Ut requests and changes, conferences and participants | Forwarding, barring, Ut and conference problems |
| **IMS: Charging** | Ro at the S-CSCF (credit-control requests, decisions at setup, calls ended for credit, timeouts), SMS charging at the SMSC, and in CHF mode the gateway (Ro requests, Nchf outcomes and latency, failovers) | Charging outages, refusals and slow answers |
| **IMS: Dynamic routing** | FRR: BGP sessions and prefixes, OSPF neighbours and LSAs, BFD peers, the route table | Flapping neighbours, routes lost |
| **IMS: VoWiFi** | Registered phones on Wi-Fi, LTE and 5G; access changes (handovers); call legs answered on each access; Wi-Fi registrations refused for the wrong APN; the ePDG check and its IKE round trip | Is Wi-Fi calling used, do phones hand over, is the ePDG reachable |

On the PSTN dashboard, trunks appear as the gateway's `carrier-<id>` endpoints and `ims` is the gateway's side toward the IMS. Its key metrics are `asterisk_calls_count`, `asterisk_channels_count`, `asterisk_endpoints_state`, `asterisk_endpoints_channels_count` and `asterisk_pjsip_outbound_registration_status`.

## The Dashboards page

[/dashboards](/dashboards) shows status tiles (Prometheus running, scrape targets up, Grafana, your Grafana role), the dashboards embedded in the EasyIMS theme with a switcher, **Open in Grafana** for the full Grafana interface, and a **Scrape targets** table with each source's endpoint, state, last scrape and error. A target that is down there means that component's panels are empty.

## The Health page

[/health](/health) reads each daemon and systemd directly every 10 seconds, independent of Prometheus, in one request. The top row shows **Functions healthy**, **Problems**, **Restarts** (systemd restarts and crashes in the last 24 hours) and **Uptime** (the youngest and oldest running service). Under it, every problem is listed with a link that scrolls to the card of the function it belongs to, and a **Host** card shows load, memory, disk use, uptime, kernel and the chrony time sync.

Every function has its own card. The cards are all the same size, in one grid with as many columns as the window has room for, ordered by group: **Signalling** (P-, I- and S-CSCF), **Subscriber data** (HSS), **Media** (rtpengine), **Services** (MMTel services, PSTN gateway, SMSC, MMSC, charging, voicemail and conference where they are on) and **Platform** (DNS, monitoring, host time, backups, `easyims-api`, `easyims-agent`, MariaDB, Redis). Each card names its group above the function's name, and the **Functions** heading over the grid shows how many functions of each group are healthy; click a group there to go to its first card. A card is **Healthy**, **Needs attention**, **Down** or **Not running**, and a card with problems has a coloured outline. Its problems and its links stay in view; when its figures and details don't fit, they scroll inside the card (a fade at the bottom shows there is more). On a narrow screen the cards are in one column and each takes the height it needs. A card is split into cells, each with a tooltip saying what it counts:

- the figures the daemon reports (registered contacts and IMPUs, dialogs, Diameter timeouts, media sessions and packet rates, SMS waiting, carriers up, and so on), plus the function's uptime, memory, CPU time and restarts;
- **Services**: each systemd unit with its state, uptime, main PID, memory, CPU time, restarts and whether it starts at boot;
- **Checks**: what was checked in this refresh and its result, with the time;
- **Diameter peers** (Cx, Rx, Ro, N5) with their connection state and the applications they advertise;
- **Listening sockets**: the TCP listeners and bound UDP sockets of the function's processes;
- **Latest errors**: the newest error-level journal lines of its services. Secrets are redacted by the agent and long numbers such as IMSIs and phone numbers are masked;
- links to the function's configuration, its logs, the SIP trace and Grafana.

A detail the host can't report is left out of the card instead of being shown empty. Below the cards, the test phone, Wi-Fi calling and a **DNS names** table show whether each IMS name resolves.

The P-CSCF card's **Registered contacts** and **Registered IMPUs** count the contacts the P-CSCF holds as registered, and their public identities. **Contacts not registered** counts the other records it keeps: a UE between its first REGISTER and the challenge's answer (at most 30 s), a UE that de-registered (kept for two minutes), and a UE the P-CSCF de-registered but keeps until its registration would have expired, after 10 failed keepalives or after the PCRF or PCF ended its signalling path (a UE that vanished). Those no longer count as registered. The S-CSCF is not told about those P-CSCF de-registrations: no procedure in the IMS standards (TS 24.229) has the P-CSCF end a registration at the S-CSCF, which keeps the binding until it expires or the UE registers again, and a call to such a UE fails at the P-CSCF. So the Overview's **Registered** figure follows the P-CSCF (the UEs it can reach), and its **at the S-CSCF** figure shows the S-CSCF's bindings: more there means UEs that calls can't reach until they register again. The subscriber list's **registered** follows the HSS (an S-CSCF is assigned) and keeps such a UE too.

The S-CSCF card's **Registered IMPUs** counts the public identities registered at the S-CSCF. **IMPUs kept unregistered** counts the identities whose profile the S-CSCF holds without a registration: it downloads an unregistered user's profile for a call or an SMS to it (Cx SAR, unregistered user) and keeps it, so a few here is normal. **Contacts** counts the S-CSCF's bindings.

The P-CSCF card counts lost signalling paths since the P-CSCF started: **Rx signalling lost** (the PCRF reported the bearer of a phone's SIP signalling lost or released, or aborted its session) and **N5 signalling lost** (the PCF reported it). Each one cost that phone its registration: it has to register again. Both also count in the Overview's error total.

**Crashes.** EasyIMS installs systemd-coredump as the host's crash handler. A card shows **Crashes (7 days)** when one of its services crashed in the last week, and **Needs attention** when one crashed in the last 24 hours, with the service, the time, the signal and its cause when the core file was kept: **a fault in the process** (the kernel raised the signal, e.g. a bad memory access: a real crash), **raised by the process itself** (abort or a failed assertion), or **sent by another process** with that process's PID and user (someone ran `kill -SEGV`, say: not a fault). The cause comes from the siginfo the kernel writes into the core file; the sender's name is not recorded anywhere, so only its PID and user are shown. systemd restarts a crashed service by itself.

Once you have looked at a crash, **Acknowledge** on the card (permission `config.write`) clears the warning: a confirm step lists the crashes it covers, and you can add a note. The crashes at or before the latest one listed no longer make the card a warning; they still count in **Crashes (7 days)**, marked acknowledged, and the card shows who acknowledged them, when and the note. A crash after that warns again. Each acknowledgement is in the audit log (`ims.crash_ack`, per service, with the note) and is stored apart from the site, so a site rollback does not bring the warning back. The crash record, with its backtrace, is also in that function's logs (and shipped with them). The cores are kept compressed in `/var/lib/systemd/coredump`, at most 1 GB in all and never below 4 GB free; `coredumpctl list` on the host lists them, and `coredumpctl info <pid>` shows one with its backtrace.

## Monitoring settings

In **IMS setup**, card **Monitoring**:

| Setting | What it does | Default | Range |
|---|---|---|---|
| **Monitoring** | Runs Prometheus, the exporters and Grafana | On | Off stops and disables them, and the components drop their metrics listeners |
| **Keep metrics for (days)** | Prometheus retention | 15 | 1 to 3650 |
| **Size limit (GB)** | The largest the metrics database may grow; older data is dropped first | 0 (no limit) | 0 to 10000 |
| **Scrape interval (s)** | Seconds between scrapes | 15 | 5 to 300 |

The **Loopback ports** of each metrics endpoint can also be changed there, if they clash with something else on the host. Ports must be 1024 to 65535 and avoid the ports other services use.

## Best practices

- **Keep monitoring on.** It costs little and is the only record of what happened before a complaint.
- **Set a size limit** on small disks. Retention in days alone doesn't bound disk use when the number of subscribers grows.
- **Don't scrape faster than 15 s** unless you need to. It multiplies disk use and rarely shows anything new.
- **Watch these first**: registered contacts (sudden drops mean the P-CSCF, IPsec or the packet core), the INVITE answer ratio, `5xx` responses, Diameter errors, MOS and packet loss, and on the PSTN dashboard trunk state and calls per hour.
- **Investigate night-time PSTN call spikes** at once: they are the classic sign of toll fraud.
- **Use Health for "now", dashboards for "since when"**, and the call trace for "why this call".

## See also

- [Logs](/docs/operations/logs)
- [Call trace](/docs/operations/call-trace)
- [Troubleshooting](/docs/operations/troubleshooting)
- [Users, roles and tokens](/docs/operations/users-roles-and-tokens): who may see the dashboards
