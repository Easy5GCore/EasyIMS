# Credits

EasyIMS stands on the work of many open-source projects. It packages, configures and manages them;
it does not replace them. Thank you to everyone who built and maintains them.

Licences and the exact terms for material EasyIMS installs or ships are in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).

## Packet core and access

| Project | What EasyIMS owes it |
|---|---|
| [Open5GS](https://open5gs.org/) ([GitHub](https://github.com/open5gs/open5gs)) | The 4G/5G packet core EasyIMS is built for and tested against: Rx to its PCRF, N5 to its PCF, and the subscriber import from its database. Every real-radio call so far went through Open5GS. |
| [VectorCore SMSC](https://github.com/vectorcore-mobile/vectorcore-smsc) | The SMSC behind SMS over IMS, built from source with EasyIMS's patches. |
| [VectorCore MMSC](https://github.com/vectorcore-mobile/vectorcore-mmsc) | The MMSC behind picture and group messages, built from source with EasyIMS's patches, including the group-messaging and SMPP fixes from [Beamlink's fork](https://github.com/Beamlink/vectorcore-mmsc). |
| [VectorCore ePDG](https://github.com/vectorcore-mobile/vectorcore-ePDG) and [VectorCore AAA](https://github.com/vectorcore-mobile/vectorcore-aaa) | The ePDG and AAA for Wi-Fi calling. The EasyCore stack runs EasyCore's fork of the ePDG, [EasyCore-ePDG](https://github.com/Easy5GCore/EasyCore-ePDG). |
| [osmo-epdg](https://github.com/herlesupreeth/osmo-epdg) and [strongswan-epdg](https://github.com/herlesupreeth/strongswan-epdg) | An alternative ePDG for Wi-Fi calling, tested in the lab (historical); the stack's ePDG is EasyCore-ePDG (Osmocom's ePDG with the community branches maintained by Supreeth Herle). |

## IMS core

| Project | What EasyIMS owes it |
|---|---|
| [Kamailio](https://www.kamailio.org/) | The P-CSCF, I-CSCF, S-CSCF and the TAS front end, including the IMS modules that descend from Fraunhofer FOKUS's OpenIMSCore. |
| [pyHSS](https://github.com/pyhss/pyhss) | The HSS: Cx, Sh and the subscriber database. |
| [rtpengine](https://github.com/sipwise/rtpengine) by Sipwise | Media anchoring at the P-CSCF for every call. |
| [Asterisk](https://www.asterisk.org/) | The PSTN gateway, the conference focus and the spoken announcements. |
| Asterisk core sounds, voiced by Allison Smith | The prompts for the spoken star-code confirmations and the charging announcements. |

## Charging

| Project | What EasyIMS owes it |
|---|---|
| [SigScale OCS](https://github.com/sigscale/ocs) and SigScale CHF | The reference online charging system EasyIMS's Ro client and charging gateway were tested against. |
| [free5GC](https://free5gc.org/) | Its CHF, a second implementation the charging gateway's Nchf side was checked against in the lab. |

## Host services

| Project | Role |
|---|---|
| [BIND](https://www.isc.org/bind/) by ISC | IMS DNS |
| [FRRouting](https://frrouting.org/) | OSPF and BGP |
| [MariaDB](https://mariadb.org/) and [Redis](https://redis.io/) | Databases |
| [Prometheus](https://prometheus.io/) and [Grafana](https://grafana.com/oss/grafana/) | Metrics and dashboards |
| [chrony](https://chrony-project.org/), [nftables](https://netfilter.org/projects/nftables/), [systemd](https://systemd.io/) | Time, firewall, services |
| [Ubuntu](https://ubuntu.com/) | The platform EasyIMS installs on |

## Testing

| Project | Role |
|---|---|
| [sipp_ipsec](https://github.com/carstenbock/sipp_ipsec) by Carsten Bock, on [SIPp](https://github.com/SIPp/sipp) | Simulated phones with IMS AKA and IPsec |
| [UERANSIM](https://github.com/aligungr/UERANSIM) | Simulated 5G UEs and gNodeB |
| [SWu-IKEv2](https://github.com/fasferraz/SWu-IKEv2) | A software Wi-Fi calling client |
| [CryptoMobile](https://github.com/mitshell/CryptoMobile) and [card](https://github.com/mitshell/card) | Milenage and SIM-card tooling in the lab |
| [sngrep](https://github.com/irontec/sngrep) by Irontec | The call-flow view that inspired EasyIMS's SIP trace |

## Libraries

- **Go:** [chi](https://github.com/go-chi/chi), [Huma](https://github.com/danielgtaylor/huma),
  [coder/websocket](https://github.com/coder/websocket), [go-systemd](https://github.com/coreos/go-systemd),
  [go-sql-driver/mysql](https://github.com/go-sql-driver/mysql), [goose](https://github.com/pressly/goose),
  [go-webauthn](https://github.com/go-webauthn/webauthn), [otp](https://github.com/pquerna/otp),
  [go-yaml](https://github.com/goccy/go-yaml), [netlink](https://github.com/vishvananda/netlink),
  [sftp](https://github.com/pkg/sftp), [minio-go](https://github.com/minio/minio-go) (S3 backup targets, Apache-2.0), [go-udiff](https://github.com/aymanbagabas/go-udiff), the
  [MongoDB Go driver](https://github.com/mongodb/mongo-go-driver),
  [age](https://github.com/FiloSottile/age) by Filippo Valsorda (backup encryption),
  [modernc.org/sqlite](https://gitlab.com/cznic/sqlite) (the pure-Go SQLite in the SMSC and MMSC builds)
  and the Go `x/` libraries.
- **Web:** [React](https://react.dev/), [TanStack Router and Query](https://tanstack.com/),
  [Radix UI](https://www.radix-ui.com/), [Tailwind CSS](https://tailwindcss.com/),
  [Monaco Editor](https://microsoft.github.io/monaco-editor/), [React Flow](https://reactflow.dev/),
  [ELK.js](https://github.com/kieler/elkjs), [Lucide](https://lucide.dev/),
  [react-markdown](https://github.com/remarkjs/react-markdown), [sonner](https://sonner.emilkowal.ski/),
  [openapi-typescript](https://openapi-ts.dev/), [Vite](https://vite.dev/) and
  [TypeScript](https://www.typescriptlang.org/).

## Standards

The behaviour EasyIMS implements comes from the [3GPP](https://www.3gpp.org/) specifications (TS 24.229,
TS 29.228/229, TS 29.214, TS 29.514, TS 32.299, TS 24.623 and many more) and the IETF RFCs they build
on, among them RFC 3261, RFC 3329 and RFC 4169.
