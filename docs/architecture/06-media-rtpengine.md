# Media architecture: RTPengine

> **Amended (2026-12-12).** Two later ADRs change this design:
> - [ADR-0022](../decisions/0022-align-with-reference-vm103.md): rtpengine comes from the Ubuntu 26.04 archive (13.5.x, `rtpengine-daemon.service`), with kernel forwarding when the module loads and userspace otherwise. One configuration, `/etc/rtpengine/rtpengine.conf`: one media interface (the media address, with an optional advertised address for NAT), ng control on `127.0.0.1:2223`, ports 20000–30000 and TOS 184 by default, and metrics on `127.0.0.1:9164`.
> - [ADR-0025](../decisions/0025-pstn-asterisk-gateway.md): **there is no `rtpengine@interconnect` and no `libavcodec-extra` codec pack.** One rtpengine anchors UE media. PSTN calls continue from it to the Asterisk gateway, which is the TrGW: it relays carrier media on its own RTP range (32000–35999) and transcodes AMR/AMR-WB with `codec_amr`, on by default with a licence notice.
>
> The interconnect and codec-pack text below is the Phase 0 design and is marked where it no longer applies.

- **Status:** Phase 0 design, amended as above. Built: one archive rtpengine that anchors UE media at the P-CSCF, on every call (there is no direct-media setting). Carried real-phone calls in the dev lab on 2026-12-13 ([lab baseline](../../test/lab/vms/BASELINE-2026-12-13.md))
- **Date:** 2026-12-10
- **Evidence:** research notes 05-rtpengine.md and 06-pstn-interconnect.md (local, not published)
- **Decision:** [ADR-0006](../decisions/0006-media-rtpengine.md)

## 1. Version and packaging

- **Version.** Pin **rtpengine 26.0 LTS** (`mr26.0`, April 2026). Upstream moved to year-based branches, so there is no mr14. Packages come from `rtpengine.dfx.at`, the repository upstream points to, which builds for noble and resolute. They are mirrored into the EasyIMS APT snapshot, so the archive's 13.5 or 11.5 packages, which use the same names, can never be pulled in.
- **Kernel forwarding.** In mr26 this is the `nft_rtpengine` nftables expression, built with DKMS (`rtpengine-kernel-dkms`). The daemon creates and removes its own `rtpengine` chain in table `filter`.
- **Fallback.** If the module is missing or fails to load, the daemon falls back to userspace forwarding, which EasyIMS allows. The UI shows **"Media forwarding: kernel"** or **"userspace (degraded)"** and links to the reason.
- **Kernel risk (R-01).** Kernel 7.0 needs no source gate in mr26.0. Kernels 7.1 and later need upstream commit `36a347e`, which is in mr26.3 but not in mr26.0.1.30.
  - CI builds the module against every supported kernel's headers.
  - On Ubuntu 26.04, EasyIMS keeps to the GA kernel and documents that HWE kernels are unsupported until CI passes on them.
  - If a needed kernel moves ahead, EasyIMS either moves to the 26.3 line or carries the backport as a documented patch.
- **Secure Boot** needs a one-time MOK enrollment for the DKMS module. The installer detects Secure Boot and guides the admin through it (R-19).

## 2. Two instances

| Instance | Serves | Control (ng) | Media interfaces | Port range (default) | Kernel table |
|---|---|---|---|---|---|
| `rtpengine@access` | UE-facing legs (P-CSCF), announcements (TAS), conference focus legs | `127.0.10.41:2223` (UDP + TCP ng; HTTP/JSON ng on `127.0.10.41:2225` for EasyIMS queries) | `access` (UE-facing address, v4 and/or v6), `core` (loopback, for internal legs) | 30000–39999 | 0 |
| `rtpengine@interconnect` | Carrier legs (SBC), transcoding | `127.0.10.42:2223` | `core`, `carrier` (carrier-facing address, with an optional `!advertised` public IP for 1:1 NAT) | 40000–49999 | 1 |

*Not built (ADR-0025): the interconnect row. The Asterisk gateway takes the carrier legs and the transcoding.*

Why two instances instead of one with several interfaces:
- **Fault and restart isolation.** rtpengine has **no config reload**: SIGHUP makes it exit. Changing a carrier media binding then drops only carrier calls, not UE↔UE calls.
- **Separation.** The prompt requires PSTN breakout to be a separate logical subsystem. Port ranges and firewall sets stay separate too.
- **Transcoding containment.** The extra libraries are loaded only in the interconnect instance.

The cost is a double relay for PSTN calls (UE → access → interconnect → carrier; *as built, UE → rtpengine → Asterisk gateway → carrier*). On one host with kernel forwarding this is negligible. It is a known tradeoff ([ADR-0006](../decisions/0006-media-rtpengine.md)).

Redis-backed call persistence is **off in v1**. Restarts are already rare and scheduled, and Valkey is shared only with pyHSS. If restarts ever need to keep calls up, that would be a v1.1 option.

## 3. Anchoring policy

- **Optional in the standard.** TS 23.228 Annex G anchors media at the P-CSCF only when NAT or address translation is needed. UE↔UE media can hairpin through the UPF without any IMS media element.
- **On by default in EasyIMS** at the P-CSCF, for every call, because it provides:
  1. real RTP session and bandwidth statistics (MOS, loss and jitter per interface) for the dashboard;
  2. a single, predictable media address, which keeps firewalls and NAT safe;
  3. announcements and future recording or lawful-interception hooks;
  4. one place to enforce codec and SRTP policy.
- **Open check.** Whether Rx/N5 flow descriptions stay correct when media is anchored is still to be verified with a pcap in Phase 8 (R-15). *(Checked on real phones on 2026-12-13: Rx gave every 4G leg its QCI 1 bearer, and N5's 5QI 1 flow was accepted once its flow descriptions pointed downlink at the UE, `925ae1e`.)*
- **Direct-media mode.** "Anchor UE↔UE media" is a profile setting, so a deployment that wants UPF hairpinning can turn it off. That mode gives fewer statistics, and the UI says so. *(Not built: media is always anchored.)*

## 4. Codecs and transcoding

| Codec | Where | Support |
|---|---|---|
| AMR-NB, AMR-WB | All VoLTE/VoNR UEs (mandatory per TS 26.114) | Passed through untouched on UE↔UE calls. **Encoding** for transcoding needs `libavcodec-extra` (Ubuntu builds the OpenCORE and VisualOn wrappers only there; GPLv3) |
| EVS | Newer UEs | Passed through on UE↔UE calls. Transcoding works only if the operator supplies a 3GPP reference library (`evs-lib-path`). EasyIMS never bundles one, because of active patent pools. Without it, the SDP offer to the carrier leg drops EVS and the UE falls back to AMR-WB |
| G.711 (PCMA/PCMU) | Most SIP carriers. TS 26.114 §12.7.2.2.1 requires G.711 on the far side of a gateway | Native |
| telephone-event (RFC 4733) | Both sides | Passed through. Converting to or from in-band DTMF forces the whole call through the transcoder; enabled per carrier only |

- **The codec pack.** "Transcoding codec pack" is an **opt-in** install from the PSTN carrier wizard: `libavcodec-extra` plus a licence and patent notice the admin must accept.
  - *Not built (ADR-0025):* rtpengine does not transcode. The gateway transcodes, using `codec_amr` from Ubuntu's `asterisk-modules`. It offers AMR-WB, AMR, G.722 and G.711 on the IMS leg, and carriers get ulaw, alaw and g722. The setting is on by default with a licence notice. EVS is not available.
  - Without it, a carrier that accepts only G.711 cannot complete calls with UEs that offer only AMR-family codecs. The carrier wizard tests for this case and explains it.
  - Per-carrier codec policy is turned into rtpengine flags (`codec-transcode=PCMA`, `codec-strip=EVS`, `codec-accept`, `always-transcode` when needed) on the carrier leg only.

## 5. Kamailio integration

- **Access instance.** The P-CSCF calls `rtpengine_manage()` with access/core direction flags (`direction=access direction=core` or the reverse), `ICE=remove`, `replace-origin`, `replace-session-connection`, `RTP/AVP`, `rtcp-mux-demux` (VoLTE UEs normally don't mux), `media-address=` when IPv6 and IPv4 legs differ, and `SDES-off` (VoLTE uses IPsec, not SRTP).
- **Interconnect instance.** The SBC calls it with core/carrier direction flags plus the carrier's codec policy. *(Not built, ADR-0025. Only the P-CSCF drives rtpengine; the gateway relays and transcodes the carrier side itself.)*
- **Both.** The `rtpengine` module's `rtpengine_sock` points at the instance's loopback control address. The `ping` health checks are surfaced in the UI.

## 6. Observability and management

| Need | Source |
|---|---|
| Dashboard aggregates: sessions, bandwidth, MOS, loss, jitter per interface | Prometheus `/metrics` on `listen-http` (`127.0.10.41:9910`, `127.0.10.42:9910`), scraped by the in-app collector (*as built: `127.0.0.1:9164`, scraped by the local Prometheus, ADR-0019*) |
| Per-call details for the RTP sessions table and call diagnostics | ng `list` and `query` over the HTTP/JSON ng endpoint (call-id → streams, codecs, packet and byte counters, MOS) |
| Global health | ng `statistics`, `ping`; `rtpengine --nftables-status` through the agent |
| Logs | journald `SYSLOG_IDENTIFIER=rtpengine-<instance>` |
| Config | `/etc/easyims/generated/rtpengine/<instance>.conf`, rendered from the bindings model. Changes are applied by restart, with the impact warning "drops active calls on this instance" (*as built: `/etc/rtpengine/rtpengine.conf`*) |

## 7. Security

- **Control sockets.** The ng control sockets bind only to loopback, and nftables blocks them from anywhere else. ng has no authentication.
- **Media ports.** They are allowed only from the UE IMS pool(s) for the access instance and from carrier address sets for the interconnect instance. The firewall applies this using named sets maintained by the config engine. *(As built, ADR-0025: the gateway's RTP range is open on each trunk address to any source, guarded by Asterisk's `strictrtp`.)*
- **Capabilities.** rtpengine runs as the `rtpengine` user with `CAP_NET_ADMIN` only, needed for the nftables chain and the kernel table. It also needs `CAP_SYS_NICE` if realtime scheduling is turned on.
