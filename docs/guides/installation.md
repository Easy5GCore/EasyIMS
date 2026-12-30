# Installation guide

This guide takes a fresh Ubuntu server to a running EasyIMS appliance: requirements, building the
release, running the installer, the first login, the setup wizard, upgrades, ports, file locations
and troubleshooting.

EasyIMS installs and runs everything on the IMS side. The packet core (Open5GS or another EPC/5GC)
is yours and runs on another host. Connecting it is covered in the
[Open5GS integration guide](open5gs-integration.md).

> [!NOTE]
> **Status (December 2026):** EasyIMS is under active development. There is no package repository:
> you build the tarball from `main` of this repository (the only release, `v0.1.0`, predates the HA pairs,
> EasyDNS and EasyManager) and install it with `install.sh`. In a whole cluster EasyIMS comes after
> EasyManager, the core and EasyDNS: see EasyManager's
> [deployment workflows](https://github.com/Easy5GCore/EasyManager/blob/main/docs/guides/deployment-workflows.md). See [what has been verified](open5gs-integration.md#status).

## Contents

- [How installation works](#how-installation-works)
- [Requirements](#requirements)
- [Get the release tarball](#get-the-release-tarball)
- [Run the installer](#run-the-installer)
- [What the installer installs and builds](#what-the-installer-installs-and-builds)
- [First login and the setup token](#first-login-and-the-setup-token)
- [First setup, step by step](#first-setup-step-by-step)
- [Upgrading](#upgrading)
- [Ports and firewall](#ports-and-firewall)
- [Where things live on disk](#where-things-live-on-disk)
- [Backups](#backups)
- [Removing EasyIMS](#removing-easyims)
- [Troubleshooting the installation](#troubleshooting-the-installation)

## How installation works

```mermaid
flowchart LR
  A["GitHub Release<br/>(or make dist)"] -->|"easyims-VERSION-linux-amd64.tar.gz"| B["Target host<br/>sudo ./install.sh"]
  B --> C["Installer prints<br/>web UI address + setup token"]
  C --> D["Browser: create the<br/>first administrator"]
  D --> E["IMS setup wizard<br/>review and deploy"]
  E --> F["Packet core page:<br/>apply the core's changes"]
  F --> G["UE pool route,<br/>subscribers, first call"]
```

The installer does no IMS configuration of its own. It installs and bootstraps the software, starts
the EasyIMS API and agent, and prints the web address and a one-time setup token. Everything else
(network, IMS identity, addresses, subscribers, carriers) is done in the web GUI.

**Every IMS setting is changed in the GUI.** The wizard pages (IMS setup, PSTN Breakout, SMS, MMTel
services, Wi-Fi Calling, Charging) describe the site; each component also has its own page under
**Components** in the left navigation, with every setting documented and an **Advanced** mode that
opens the raw configuration file in a code editor. You never need to edit files over SSH. See
[Configuration and deploy](../../web/src/docs/operations/configuration-and-deploy.md).

## Requirements

### The host

| Item | Requirement | Notes |
|---|---|---|
| Operating system | **Ubuntu 26.04 LTS** with systemd | The installer refuses any other release unless you pass `--force-os` (unsupported). |
| Architecture | **amd64** | The installer refuses other architectures. |
| Memory | **4 GB** minimum | The installer stops below about 3.5 GB of `MemTotal`. |
| Disk | **8 GB free on `/`** at install time | The installer checks this. Leave room for logs, metrics (15 days by default), call traces and crash dumps (capped at 1 GB). |
| CPU | No installer check | The architecture's sizing target is 4 vCPU, 8 GB RAM and 40 GB disk minimum, 8 vCPU and 16 GB recommended. These figures are not yet confirmed by performance testing. |
| Virtualisation | A VM is fine | The reference lab runs EasyIMS in a Proxmox VM. |
| Internet access during install | Required | The installer uses the Ubuntu archive (including its source packages), GitHub (pyHSS and the MMTel server), `go.dev` and `proxy.golang.org` (the MMTel server's Go toolchain and modules; without them a pin install uses the build bundled in the release), PyPI (pyHSS's Python packages) and, unless `--no-observability`, `apt.grafana.com`. |
| Host role | A dedicated host | Don't install EasyIMS on the packet core's host: co-location is not a supported deployment. Don't run ufw or firewalld beside EasyIMS's firewall. |

EasyIMS takes over the host's network configuration (it converts netplan to systemd-networkd files
the first time you apply a network change), its nftables firewall table, BIND, chrony, MariaDB and
Redis. Treat it as an appliance.

### Network interfaces and addresses

| Address | Purpose | Requirement |
|---|---|---|
| Management address | Web GUI and API (HTTPS, port 8443 by default), SSH | One explicit address. EasyIMS never listens on `0.0.0.0` or `::`. |
| UE-facing address (P-CSCF) | SIP and IPsec from phones, RTP media | **IPv4**: an IPv6 P-CSCF isn't supported yet. It must be routable from the packet core's UPF, and it must be a static address. |
| Core-facing address (optional) | Rx to the PCRF, N5 to the PCF | By default Rx and N5 use the P-CSCF address. You can move them to another address on **Network → Service bindings**. |
| Carrier-facing address (optional) | SIP trunks to PSTN carriers | Each carrier has its own **Local address**; it may share the P-CSCF's address on another port. |

One interface is enough for a lab. For anything else, keep management apart from the UE-facing and
carrier-facing addresses: separate NICs or VLANs. EasyIMS manages ethernet, VLAN, bond, bridge and
dummy interfaces from **Network → Interfaces**. See
[Interfaces and addresses](../../web/src/docs/network/interfaces-and-addresses.md) and
[Service addresses](../../web/src/docs/network/service-addresses.md).

### The build machine

`make dist` runs on a separate build machine:

- Linux on amd64 (the Makefile builds for the machine it runs on and names the tarball
  `linux-amd64`);
- Go 1.27 or later (`go.mod` asks for 1.27.5);
- Node.js 22 or later, with npm;
- `git`, `make`, `patch` and `tar`;
- internet access: npm fetches the GUI's packages and the Go toolchain fetches Go modules.

## Get the release tarball

### Download a release (once a current release exists)

Each release on [GitHub Releases](https://github.com/Easy5GCore/EasyIMS/releases) has the tarball
`easyims-<version>-linux-amd64.tar.gz` and a `SHA256SUMS` file. Download both onto the target host,
check the tarball, then extract it:

```sh
sha256sum --check --ignore-missing SHA256SUMS
tar -xzf easyims-<version>-linux-amd64.tar.gz
cd easyims-<version>-linux-amd64
sudo ./install.sh
```

`sha256sum` must print `OK` for the tarball. If it does not, download it again and do not install it.
Then go on with [Run the installer](#run-the-installer).

### Build it from source (today)

```sh
git clone https://github.com/Easy5GCore/EasyIMS.git
cd EasyIMS
make dist
```

`make dist` runs `make build` first, which:

1. builds the web GUI (`npm ci && npm run build` in `web/`);
2. builds the Go binaries `easyims-api`, `easyims-agent`, `easyimsctl`,
   `easyims-chfgw` and `easyims-mm1` as static binaries (`CGO_ENABLED=0`);
3. builds the SMSC: the vendored VectorCore SMSC source in `packaging/vectorcore-smsc/upstream/` with
   EasyIMS's patches applied (`packaging/vectorcore-smsc/patches/`), as one static binary;
4. builds the MMSC the same way, from `packaging/vectorcore-mmsc/upstream/` and
   `packaging/vectorcore-mmsc/patches/`.

It then packs `dist/easyims-<VERSION>-linux-amd64.tar.gz` and prints its path. `<VERSION>` is
`git describe --tags --match "v*" --always --dirty` (so a checkout of tag `v1.2.3` builds `v1.2.3`, and anything else gets the tag plus commit or just the commit), or `dev` outside a git checkout.

| In the tarball | What it is |
|---|---|
| `install.sh` | The installer |
| `VERSION` | The version string |
| `bin/` | `easyims-api`, `easyims-agent`, `easyimsctl`, `easyims-chfgw`, `easyims-mm1`, `vectorcore-smsc`, `vectorcore-mmsc` |
| `mmtel/` | `easyims-mmtel` built from EasyCore-MMTel at the pinned tag: the installer's offline fallback |
| `kamailio/` | The Kamailio module build script, EasyIMS's Kamailio patches, the vendored upstream P-CSCF module sources, and two helper scripts |
| `packaging/` | systemd units, the default `easyims.yaml`, the database bootstrap SQL, the pyHSS installer and patches, and the FRR, coredump, SMSC, MMSC and monitoring installers |

Nothing compiled for Kamailio or pyHSS is shipped: those are built on the target (see below).

## Run the installer

Copy the tarball to the target host, extract it and run the installer as root from the extracted
directory:

```sh
scp dist/easyims-*-linux-amd64.tar.gz admin@ims-host:
ssh admin@ims-host
tar -xzf easyims-*-linux-amd64.tar.gz
cd easyims-*-linux-amd64
sudo ./install.sh --listen 192.0.2.30
```

### Options

| Option | Default | What it does |
|---|---|---|
| `--listen ADDRESS` | The address of the interface that holds the default route (IPv4 first, then IPv6) | The one address the web GUI listens on. `0.0.0.0`, `::` and `[::]` are refused, and the address must exist on the host. |
| `--port PORT` | `8443` | The web GUI's HTTPS port. It is used with the address picked for a new installation, or with `--listen`. |
| `--no-observability` | Off | Doesn't install Prometheus, the exporters and Grafana. |
| `--yes`, `-y` | Off | Doesn't ask for confirmation. Without a terminal the installer doesn't ask anyway. |
| `--force-os` | Off | Installs on a release other than Ubuntu 26.04. Unsupported; it skips only the OS release check. |
| `--answers FILE` | None | Unattended install from a JSON answer file (address, host name, time zone, a preseeded setup token hash, the owner preseed for claim at birth, `observability`). Implies `--yes`; flags win. See [Unattended install](unattended-install.md). |
| `--keep-answers` | Off | Keeps the answer file; by default one with an owner preseed is shredded once its contents are in place. |
| `-h`, `--help` | | Prints the options. |

The installer logs every command it runs to `/var/log/easyims-install.log` (mode 0600). When a
command fails, it prints the last 25 lines of that log and stops. It waits up to 900 seconds for the
dpkg lock, for example while unattended-upgrades runs on a freshly booted host.

### What you see

The installer prints one line per stage:

1. **Checking the host**: root, systemd, Ubuntu 26.04, amd64, memory, free disk, the web GUI address.
2. **Installing host services (MariaDB, Redis, chrony, nftables)**.
3. **Setting up crash recording (systemd-coredump, size caps)**.
4. **Installing the IMS software (Kamailio 6.0, rtpengine, BIND, Asterisk)**, then building
   EasyIMS's Kamailio modules (about two minutes on the reference VM).
5. **Installing FRR (dynamic routing, off until set up)**.
6. **Installing pyHSS**.
7. **Installing the SMSC**.
8. **Installing the MMSC**.
9. **Installing EasyIMS `<VERSION>`**.
10. **Installing Prometheus and Grafana** (skipped with `--no-observability`).
11. **Waiting for the web UI**: up to 60 seconds for `https://<listen>/api/v1/setup/status` to answer.

It ends with:

```text
EasyIMS is installed.
  Web UI:  https://192.0.2.30:8443/
  Setup token (enter it in the web UI to create the first administrator):
           <token>
  It is also in /var/lib/easyims/setup-token and is removed once the administrator exists.
  The browser warns about the certificate until you trust the appliance CA:
  download it from System > Certificate after signing in.
  Install log: /var/log/easyims-install.log
```

> [!NOTE]
> The IMS services are installed but not running. The packages' own services (Kamailio, rtpengine,
> BIND, Asterisk) are kept from starting with their stock configuration, which would listen on every
> address. They start when you deploy from the IMS setup wizard.

## What the installer installs and builds

### From the Ubuntu archive

| Packages | Purpose |
|---|---|
| `mariadb-server`, `redis-server` | State for the IMS and EasyIMS. EasyIMS's own database is `easyims`, with an `easyims` account that signs in over the Unix socket (no password). |
| `chrony`, `nftables`, `iproute2`, `ca-certificates`, `curl`, `tcpdump` | Time, firewall, networking tools |
| `sqlite3` | Consistent online copies of the SMSC's, Asterisk's and Grafana's databases in full backups |
| `systemd-coredump` | Replaces apport as the crash handler, with caps: cores compressed, at most 1 GB in total, 4 GB kept free on `/var`. The Health page counts crashes per function. |
| `kamailio` and `kamailio-ims-modules`, `-mysql-modules`, `-tls-modules`, `-xml-modules`, `-json-modules`, `-presence-modules`, `-utils-modules`, `-extra-modules`, `-sctp-modules` | The P-, I- and S-CSCF (Kamailio 6.0) |
| `rtpengine-daemon`, `rtpengine-utils` | The media relay |
| `bind9`, `bind9-utils` | DNS for the IMS, EPC and 5GC names |
| `asterisk`, `asterisk-modules`, `asterisk-core-sounds-en-wav` | The PSTN gateway (Asterisk 22, with AMR transcoding) and the conference focus |
| `frr`, `frr-pythontools`, `prometheus-frr-exporter` | Dynamic routing (OSPF, BGP). Installed stopped and disabled until you turn routing on in **Network → Dynamic routing**. An FRR that was already installed is left alone. |
| `prometheus`, `promtool`, `prometheus-node-exporter`, `-mysqld-exporter`, `-redis-exporter` | Monitoring (skipped with `--no-observability`) |

For reference, the lab host verified on 2026-12-13 ran Kamailio 6.0.5, rtpengine 13.5.1.4,
Asterisk 22.5.2 and MariaDB 11.8.6 on Ubuntu 26.04.1.

### Built on the target: the Kamailio modules

Ubuntu 26.04 ships Kamailio 6.0.5, whose P-CSCF IPsec handling leaks security associations and
fails re-authentication. Upstream fixed it only on its master branch. So the installer runs
`kamailio/build-pcscf-modules.sh`, which:

1. adds a temporary deb-src entry (from `/etc/apt/sources.list.d/ubuntu.sources`) and downloads
   Ubuntu's source package for the **installed** `kamailio` version;
2. installs the build dependencies it needs, and purges the ones it added when it is done;
3. replaces the sources of four P-CSCF modules (`ims_ipsec_pcscf`, `ims_usrloc_pcscf`,
   `ims_registrar_pcscf`, `ims_qos`) with the vendored upstream master code in
   `kamailio/upstream/`, then applies EasyIMS's patches (`packaging/kamailio/patches/`, 42 patches);
4. configures the tree the way Ubuntu's `debian/rules` does and builds thirteen modules: the four
   above plus `ims_auth`, `auth`, `cdp`, `nghttp2` (the P-CSCF's listener for N5 notifications, which
   Ubuntu doesn't package), `ims_registrar_scscf`, `ims_usrloc_scscf`, `ims_dialog`,
   `ims_charging` and `ims_icscf`;
5. checks that every module carries the installed core's exact version string and compile flags
   (Kamailio refuses a module that differs), and stops if one doesn't;
6. installs them all together in `/usr/lib/easyims/kamailio/` with a `BUILD_INFO` file, and
   **holds the kamailio packages** (`apt-mark hold`), because a newer core would refuse these
   modules.

Every CSCF's module path lists `/usr/lib/easyims/kamailio/modules` first. A rerun with the same
kamailio version and the same inputs keeps the installed build. Why each patch exists is in
[packaging/kamailio/README.md](../../packaging/kamailio/README.md).

### Built on the target: pyHSS

`packaging/pyhss/install-pyhss.sh` installs the HSS:

1. fetches pyHSS **2.0.2** by its pinned commit from `github.com/Easy5GCore/pyhss`, the org's
   untouched mirror of `github.com/pyhss/pyhss`, and checks the commit;
2. applies EasyIMS's patches (`packaging/pyhss/patches/`, 9 patches: stability fixes, no SQL
   parameters in logs, metric queues, no requests before the capabilities exchange, de-registration
   that tells the phone, AKAv2-MD5 vectors, and closing database sessions on lookups that find
   nothing, among others);
3. creates a Python virtualenv in `/opt/pyhss/.venv` with pyHSS's requirements and `mysqlclient`;
4. installs it to `/opt/pyhss`, creates the unprivileged `pyhss` account and `/etc/pyhss`.

pyHSS's configuration and its systemd units are written later, when you deploy the IMS. The
installed version is stamped with the patch set, so a release with new patches reinstalls pyHSS and
restarts its running services.

### Built on the target: the MMTel server

`packaging/mmtel/install-mmtel.sh` runs as root and installs `easyims-mmtel` from the public module
[EasyCore-MMTel](https://github.com/Easy5GCore/EasyCore-MMTel):

1. installs the pinned Go toolchain and checks its SHA-256;
2. fetches the tag in `packaging/mmtel/source.env` and refuses it unless the tag points at the pinned
   commit;
3. builds it with CGO off into `/usr/lib/easyims/mmtel/<commit12>/`, keeps the previous build and
   points `current` and `previous` at them; `/usr/bin/easyims-mmtel` links to `current`;
4. restarts the service only when the binary changed, and switches back when the restart fails.

A pin install never goes below a newer patch of the same schema. It needs access to `github.com`,
`go.dev` and `proxy.golang.org`. Without it, and for every release install or upgrade
(`install.sh --offline`), the installer uses the build bundled in the release (`mmtel/easyims-mmtel`).
In an HA pair the build is on both nodes and the service runs on the active node only. To change only
this component later, see [the MMTel server alone](upgrade.md#the-mmtel-server-alone).

### Built on the build machine: the SMSC

The SMSC (VectorCore SMSC with EasyIMS's 17 patches) is compiled by `make dist` and installed to
`/usr/lib/easyims/bin/vectorcore-smsc`, with a `vectorcore-smsc` account and
`/etc/vectorcore-smsc`. EasyIMS writes its configuration and unit, and starts it, when SMS is
deployed.

### Built on the build machine: the MMSC

The MMSC (VectorCore MMSC with EasyIMS's 12 patches) is compiled by `make dist` and installed to
`/usr/lib/easyims/bin/vectorcore-mmsc`, with a `vectorcore-mmsc` account and
`/etc/vectorcore-mmsc`. It stays stopped until MMS is turned on and deployed on the MMS page.

### From Grafana Labs: Grafana

Grafana OSS comes from `apt.grafana.com`. The installer checks the repository's signing key against
a pinned fingerprint and holds Grafana at one major version. Prometheus, the exporters and Grafana
listen on `127.0.0.1` only (Grafana on a Unix socket); EasyIMS serves Grafana at `/grafana/` behind
its own login. The installer refuses to finish if any of them listens beyond loopback.

### EasyIMS itself

| What | Where |
|---|---|
| `easyims-api`, `easyims-agent`, `easyimsctl`, `easyims-chfgw` | `/usr/bin/` |
| `easyims-mmtel` | Built on the host from EasyCore-MMTel at the pinned tag (`/usr/lib/easyims/mmtel-installer/`); `/usr/bin/easyims-mmtel` links to the current build under `/usr/lib/easyims/mmtel/`, the previous one stays for a rollback |
| `easyims-api.service` | The API and web GUI, as the unprivileged `easyims` user, with strict systemd sandboxing |
| `easyims-agent.service` | The privileged agent: writes allow-listed files and controls the IMS units, over a Unix socket that checks the caller's credentials |
| `easyims-net-guard.service` | At boot, reverts a network change that wasn't confirmed before a restart |
| `easyims-firewall.service` | Loads EasyIMS's nftables table from `/etc/easyims/firewall.nft`, once a ruleset exists |
| `/etc/easyims/easyims.yaml` | The few settings the API needs before it reaches its database: listen address, TLS paths, database socket, agent socket, log level |
| `/etc/easyims/credentials/easyims-kek.cred` | The 256-bit key that encrypts secrets in the database, sealed with `systemd-creds` (to the TPM when there is one) |

The API applies its database migrations itself when it starts.

## First login and the setup token

1. Open the address the installer printed, for example `https://192.0.2.30:8443/`.
2. The certificate is self-signed on first start, so the browser warns. After signing in you can
   download the appliance's CA under **System → Certificate the GUI is served with → Download CA**
   and trust it, or issue or upload another certificate there.
3. While no user exists, the page is **Welcome to EasyIMS**. Fill in:

   | Field | Rule |
   |---|---|
   | Setup token | The token the installer printed |
   | Username | At least 2 characters; `admin` is proposed |
   | Display name | Optional |
   | Password | At least 12 characters |
   | Repeat password | Must match |

4. **Create administrator** signs you in. The token file is deleted once the user exists.

If you lost the token, it is in a root-only file until the first administrator exists:

```sh
sudo cat /var/lib/easyims/setup-token
```

> [!TIP]
> Turn on two-factor sign-in early: **Users & access**, **Users** tab, **Sign-in policy → Require
> two-factor sign-in**. Set up a passkey or an authenticator app on your own account first: you need
> one yourself to turn the policy on. See
> [Users, roles and tokens](../../web/src/docs/operations/users-roles-and-tokens.md).

## First setup, step by step

This is the path from a new installation to the first call. The in-app guide
[First setup](../../web/src/docs/getting-started/first-setup.md) covers the same steps with links
to every detail page.

### 1. Network (recommended first)

Open **Network**. On a fresh host it shows **EasyIMS doesn't manage this host's network yet**, with
the settings it read from netplan. Review and apply them: EasyIMS writes equivalent
systemd-networkd files and moves the netplan files aside. Every network change runs with a
confirmation deadline: if you don't confirm, the previous configuration comes back.

Then, still on the Network page:

- **Interfaces**: make sure the UE-facing address (the future P-CSCF address) is configured. The IMS
  setup wizard only offers addresses that exist on the host.
- **Firewall**: fill in **Management sources** (`@mgmt`) with your administrators' networks. Empty
  means anywhere.

See [Changes and rollback](../../web/src/docs/network/changes-and-rollback.md) and
[Firewall](../../web/src/docs/network/firewall.md).

### 2. IMS setup: the wizard

Open **IMS setup**. The wizard has six steps; the first four collect values, the last two review
and deploy. **Save draft** keeps your progress without checking it. Every field has a working
default for a lab on the test PLMN 001/01, except the **P-CSCF address**.

If the wizard shows **Software missing on this host**, rerun the installer before deploying.

**Step 1, Network identity**

| Field | Default | Notes |
|---|---|---|
| MCC, MNC | `001`, `01` | Your PLMN. 001/01 is the test PLMN. |
| IMS domain | `ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org` | Derived (three-digit MNC); can be overridden. |
| EPC realm | `epc.mnc<MNC>.mcc<MCC>.3gppnetwork.org` | The packet core's Diameter realm. |
| 5GC domain | `5gc.mnc<MNC>.mcc<MCC>.3gppnetwork.org` | |
| Name resolution: DNS mode | **DNS server (BIND)** | Or `/etc/hosts`. |
| Also answer on | None | Extra addresses where BIND answers for the IMS zones, for example for the packet core. It always answers on `127.0.0.1`. |
| Record TTL (s) | `3600` | |
| Database: Connection limit | `1000` | MariaDB's limit (200 to 100000). Each Kamailio process holds a connection. |

**Step 2, Addresses**

| Field | Default | Notes |
|---|---|---|
| P-CSCF address | None: you choose | An IPv4 address on this host, routable from the UPF. The packet core hands it to phones. |
| SIP port | `5060` | |
| Media address | The P-CSCF address | rtpengine's address towards phones. |
| RTP port range | `20000`–`30000` | |
| Media DSCP/TOS | `184` (DSCP EF) | |
| IPsec (3GPP TS 33.203) | On | Leave it on for real handsets. |
| Protected client port, Protected server port, Port pairs | `5100`, `6100`, `10` | The ports 5100–5109 and 6100–6109. |
| Internal addresses | I-CSCF `127.0.1.1`, S-CSCF `127.0.1.2`, HSS `127.0.1.3` | Loopback. Change them only to avoid a clash. |

**Step 3, Packet core**

| Card | Default | Notes |
|---|---|---|
| Rx to the PCRF (4G) | On | **Open5GS defaults** fills in identity `pcrf.localdomain`, realm `localdomain`, port `3868`. Set the **PCRF address**. |
| N5 to the PCF (5G) | Off | For VoNR: **SCP address**, **SCP port** `7777`, **P-CSCF HTTP/2 port** `7777`, optional **PCF address** and QoS references, **Signalling session at registration** on. |
| Wi-Fi calling | | Points to the Wi-Fi Calling page. |
| Charging (OCS) | Empty | **OCS address** only publishes the DNS name `ocs.<EPC realm>`; online charging is set on the Charging page. |
| What the packet core needs | | The `smf.yaml` and `pcrf.conf` snippets for your values. |

The [Open5GS integration guide](open5gs-integration.md) explains every value in this step.

**Step 4, Services**

| Card | Field | Default |
|---|---|---|
| Registration | Authentication | `HSS-Selected` (or `AKAv1-MD5`) |
| | Accept AKAv2-MD5 phones | On |
| | Maximum registration time (s) | `7200` |
| | P-CSCF TCP workers, S-CSCF TCP workers | `8`, `3` |
| | Keepalive pings (OPTIONS to registered phones: Off, Auto or All phones) | Auto |
| Application server | AS address, AS port | Empty, `5060` |
| SMS over IMS | Built-in SMSC or External SMSC | Built-in SMSC |
| Monitoring | Monitoring, Keep metrics for (days), Scrape interval (s) | On, `15`, `15` |

**Step 5, Review.** EasyIMS renders every configuration file, checks the Kamailio configurations with
`kamailio -c` (and BIND and Prometheus with their own checkers), and lists each file as new, changed
or unchanged, with a diff. The **Services** table shows which services start or restart.

**Step 6, Deploy.** Tick the **No emergency calling** box first: EasyIMS does not support emergency
calls, and the first deployment needs an administrator to acknowledge that (recorded with your name
and the time, and as an `ims.emergency_ack` audit record). **Deploy** runs a job that checks the
installed software, renders and validates the configuration, creates the databases, writes the
files (keeping the previous versions), starts the services in order (DNS, rtpengine, the HSS, then
the S-CSCF, I-CSCF and P-CSCF, then the PSTN gateway and monitoring), checks that every service stays
up for 15 seconds, and refreshes the firewall. If a step fails, the previous files are put back.

When the job ends, **Health** should show every function green.

### 3. The packet core

Open **Packet core**, choose your core type and release, and turn on VoLTE, VoNR or both. The
**Core requirements** card lists, with copyable snippets, every change the core needs. Make them on
the core (EasyIMS never changes it), then **Run checks**. Follow the
[Open5GS integration guide](open5gs-integration.md).

### 4. Route the UE pool

Under **Network → Routes → UE pool routing**, **Add UE pool**: the core's IMS pool (for example
`203.0.113.0/24`) with the **Packet core host** that owns it. Then, under **Network → Firewall →
UE pools**, use **Use the UE pool routes** so the phones can reach the P-CSCF and media ports.
This is a static route, the simplest choice. To learn the pool over OSPF or BGP instead, for
example from the core alone over BGP, see
[Routing the UE pool](open5gs-integration.md#routing-the-ue-pool).

### 5. Subscribers

Open **Subscribers** and either **Add subscriber** (IMSI, MSISDN, K, OPc or OP, AMF) or **Import from
Open5GS**, which copies subscribers and their keys from the Open5GS database. Subscriber operations
need the IMS deployed first. See
[Subscribers and the HSS](../../web/src/docs/ims/subscribers-and-hss.md).

### 6. The first call

Turn VoLTE (or VoNR) on in a phone, toggle airplane mode, and watch **SIP trace**: a REGISTER
answered with `401`, then a second REGISTER answered with `200 OK`. Call a second registered phone
by its MSISDN.

### 7. Optional features

| Page | What it adds | Guide |
|---|---|---|
| PSTN Breakout | SIP carriers, DIDs, routes, short codes | [PSTN integration](pstn-integration.md) |
| SMS | The built-in SMSC: SMS over IMS | [SMS over IMS](../../web/src/docs/ims/sms-over-ims.md) |
| MMTel services | The TAS: forwarding, barring, caller ID, Ut/XCAP, star codes, conferences | [MMTel](../../web/src/docs/ims/mmtel.md) |
| Wi-Fi Calling | IMS side of VoWiFi through an external ePDG | [Wi-Fi calling](wifi-calling.md) |
| Charging | Online charging to an external OCS or CHF | [Online charging](charging.md) |
| MMS | Picture and group messages: the MMSC and its MMS phone gateway (MM1) | [MMS](mms.md) |

## Upgrading

The way to upgrade is by API: push the release to the node and start the install
([Upgrade by API](upgrade.md); EasyManager does it standby first). Running the installer again from
the extracted release is the break-glass way, for a node whose API is down: download the new release
(see [Get the release tarball](#get-the-release-tarball)), check it against `SHA256SUMS`, extract it
and run the installer again (`sudo ./install.sh --yes --upgrade`). See
[Upgrade and roll back](upgrading.md) for the short version.

```sh
tar -xzf easyims-<new-version>-linux-amd64.tar.gz
cd easyims-<new-version>-linux-amd64
sudo ./install.sh
```

What a rerun keeps and what it changes:

| | On a rerun |
|---|---|
| `/etc/easyims/easyims.yaml` | Kept. Only the `listen:` line changes, and only when you pass `--listen` (pass `--port` with it to change the port). |
| The encryption key (`easyims-kek.cred`) | Kept. |
| The databases | Kept. The API applies new migrations when it starts. |
| The deployed IMS | Kept: the installer doesn't redeploy. If the new version renders different configuration, IMS setup's **Review** step shows the differences; deploy to apply them. |
| Ubuntu packages | The installer runs `apt-get install` on the same package lists again. |
| Kamailio modules | Rebuilt only if the installed kamailio version or EasyIMS's module sources or patches changed. |
| pyHSS | Reinstalled only if its version or patch set changed; running pyHSS services are restarted onto the new code. |
| SMSC | Replaced; a running SMSC is restarted. |
| Monitoring | Missing pieces installed; the monitoring services restarted. Files a deployment wrote are kept. |
| EasyIMS binaries and units | Replaced; `easyims-agent` and `easyims-api` restarted. |

Upgrade in a quiet period: while pyHSS or the SMSC restarts, HSS queries and SMS are briefly
unavailable.

> [!WARNING]
> The kamailio packages are held after the module build. Don't release the hold to upgrade Kamailio
> by hand: a different core refuses EasyIMS's modules. EasyIMS owns the components it installs.

## Ports and firewall

### Inbound

| Port | Protocol | Address | Who connects | When |
|---|---|---|---|---|
| 8443 (`--port`) | TCP (HTTPS) | Management address | Administrators | Always |
| 22 (Firewall setting) | TCP | Any host address | Administrators | Always |
| 5060 | UDP, TCP | P-CSCF (UE-facing) | Phones, from the UE pools | Always |
| 5100–5109, 6100–6109 | UDP, TCP, plus ESP (IP protocol 50) | P-CSCF | Phones | IPsec on |
| 20000–30000 | UDP | Media address | Phones | Always |
| 3871 | TCP, SCTP | P-CSCF core-facing address | PCRF (Rx) | Rx on |
| 7777 | TCP (HTTP/2, no TLS) | P-CSCF core-facing address | PCF (N5 notifications) | N5 on |
| 53 | UDP, TCP | `127.0.0.1` plus **Also answer on** | Anyone you list | Always |
| 80 (443 optional) | TCP | P-CSCF address | Phones (Ut/XCAP) | MMTel services on |
| 8002 | TCP (HTTP) | MM1 address (the P-CSCF's by default) | Phones, from the UE pools | MMS on |
| 5080 (5081 for TLS) | UDP, TCP or TLS | Each carrier's local address | That carrier only | PSTN carriers |
| 32000–35999 | UDP | Each trunk's local address | Carriers' media servers | PSTN gateway |
| IP protocol 89, TCP 179, UDP 3784/3785/4784 | OSPF, BGP, BFD | Transit interfaces | Configured neighbours | Dynamic routing on |

Everything else (I-CSCF, S-CSCF, HSS, the PSTN gateway's IMS side, the SMSC, the MMSC, the trace collector,
Prometheus and the exporters) listens on loopback only.

### Outbound

EasyIMS connects out to the PCRF (Diameter, port 3868 by default), the SCP (HTTP/2, 7777 by
default), the OCS or CHF when charging is on, the SIP carriers, its upstream DNS and NTP servers,
and the package mirrors, GitHub, `go.dev` and `proxy.golang.org` during installs and upgrades.

### The firewall

EasyIMS generates the host firewall from the services it runs, in its own nftables table
(`inet easyims`), loaded by `easyims-firewall.service` from `/etc/easyims/firewall.nft`. That file
is written by the Network page's changes and refreshed by IMS deployments; until one exists, no
EasyIMS rules are loaded. Configure it under **Network → Firewall**:

- **Mode**: **Appliance** (default; everything not allowed is dropped), **Scoped** or **Off**.
- **Address sets**: **Management sources** (`@mgmt`), **UE pools** (`@ue`), **Core peers**
  (`@core`; the Rx and N5 peers from IMS setup are added automatically), and **Carriers**
  (`@carriers`, filled from the PSTN carriers; empty means nobody).

Every firewall change goes through the same review and confirm-or-revert flow as other network
changes, so a rule that locks out your browser is undone at the deadline. See
[Firewall](../../web/src/docs/network/firewall.md) and
[Service addresses](../../web/src/docs/network/service-addresses.md).

## Where things live on disk

| Path | What |
|---|---|
| `/etc/easyims/easyims.yaml` | Bootstrap configuration (listen address, TLS paths, database and agent sockets, logging) |
| `/etc/easyims/credentials/easyims-kek.cred` | The sealed key-encryption key |
| `/etc/easyims/firewall.nft` | The generated firewall ruleset |
| `/var/lib/easyims/` | The API's state: `setup-token` (until the first user exists), `tls/cert.pem` and `tls/key.pem`, pending network changes |
| `/var/lib/easyims-backups/` | Full and subscriber backups, encrypted; root only (see [Backup and restore](backup-and-restore.md)) |
| `/var/log/easyims-install.log` | The installer's log (root only) |
| `/usr/bin/easyims-*`, `/usr/bin/easyimsctl` | EasyIMS binaries |
| `/etc/systemd/system/easyims-*.service` | EasyIMS's units |
| `/usr/lib/easyims/kamailio/` | EasyIMS's Kamailio modules, `BUILD_INFO`, and the `pcscf-location-reset` and `scscf-profile-reset` helpers |
| `/etc/kamailio_pcscf/`, `/etc/kamailio_icscf/`, `/etc/kamailio_scscf/` | One Kamailio configuration per CSCF (units `kamailio-pcscf`, `kamailio-icscf`, `kamailio-scscf`); `/etc/kamailio_tas/` with MMTel services on |
| `/opt/pyhss/`, `/etc/pyhss/` | pyHSS and its virtualenv; its configuration (units `pyhss-hss`, `pyhss-diameter`, `pyhss-api`, `pyhss-metric`) |
| `/usr/lib/easyims/bin/vectorcore-smsc`, `/etc/vectorcore-smsc/` | The SMSC and its configuration |
| `/usr/lib/easyims/bin/vectorcore-mmsc`, `/etc/vectorcore-mmsc/`, `/var/lib/vectorcore-mmsc/` | The MMSC, its configuration, its database and its content store (MMS on) |
| `/etc/easyims-mm1/` | The MMS phone gateway's configuration (MMS on) |
| `/var/lib/easyims-chfgw/` | The Ro→Nchf gateway's saved sessions and charging records (CHF mode) |
| `/var/log/asterisk/cdr-csv/` | The PSTN gateway's call records (when on) |
| `/etc/systemd/network/05-easyims-*` | The host network, once EasyIMS manages it |
| `/etc/prometheus/`, `/etc/grafana/` | Monitoring configuration |
| `/etc/systemd/coredump.conf.d/easyims.conf` | The crash-dump caps |

Every file EasyIMS manages is versioned in its database: each component page shows the history and
can roll back. Use the GUI rather than editing these files; edits made over SSH are detected and
recorded, never silently reverted.

## Backups

EasyIMS makes encrypted full backups (every database, its configuration and state, and the key that
encrypts its secrets) and subscriber-only backups, in the web UI (System, **Backup & restore**;
Subscribers, **Backups**) or with `easyimsctl backup`. A full backup restores onto the same host or
a new one. See the [backup and restore guide](backup-and-restore.md).

- Back up before an upgrade and download the backup; keep the passphrase apart from it.
- Moving to a new host: install EasyIMS there, then `sudo easyimsctl backup restore FILE` (no
  administrator needed yet), or create an administrator and restore in the web UI.
- A VM snapshot is still a good extra before larger changes. A snapshot of the packet core's VM
  taken at the same time keeps the two sides consistent.

> [!CAUTION]
> The secrets in the database are encrypted with the key in
> `/etc/easyims/credentials/easyims-kek.cred`, which `systemd-creds` seals to **this host** (and its
> TPM, if it has one). A database copied by hand can't be decrypted on another host: use a full
> backup, which carries the key inside the encrypted archive.

## Removing EasyIMS

There is no uninstaller or factory reset. To start over, reinstall the operating system (or restore a
VM snapshot taken before the installation).

## Troubleshooting the installation

| Message or symptom | Cause and fix |
|---|---|
| `run as root (sudo ./install.sh)` | Run it with sudo. |
| `... is missing: run this from an extracted release (make dist builds one)` | You ran `packaging/install.sh` from the source tree. Build with `make dist` and run `install.sh` from the extracted tarball. |
| `EasyIMS supports Ubuntu 26.04; this is ...` | Use Ubuntu 26.04. `--force-os` skips the check, unsupported. |
| `EasyIMS supports amd64; this host is ...` | Use an amd64 host. |
| `at least 4 GB of memory is needed` / `at least 8 GB free on / is needed` | Add memory or disk. |
| `no default route to pick the web UI address from: pass --listen ADDRESS` | Give the management address with `--listen`. |
| `listening on all addresses is not allowed; give one address` | Use one explicit address. |
| `... is not an address of this host` | Configure the address on an interface first, or choose another. |
| `'<command>' failed. The end of /var/log/easyims-install.log:` | Read the log lines printed below it. Network problems (mirrors, GitHub, PyPI, `apt.grafana.com`) are the usual cause; rerun once fixed. |
| `P-CSCF modules: /etc/apt/sources.list.d/ubuntu.sources is missing` | The Kamailio build needs Ubuntu's deb822 sources file to fetch the source package. |
| `P-CSCF modules: downloading the kamailio ... source package failed` | The source package for the installed kamailio version isn't reachable on the mirror. |
| `P-CSCF modules: building <module> failed (see /var/lib/easyims/build/kamailio/build.log)` or `... differs from the core's` | Read the build log. A failed build changes nothing that is installed. |
| `install-pyhss: tag 2.0.2 resolves to ..., expected ...` | The upstream tag moved; the installer refuses it. |
| `install-pyhss: patch ... does not apply` / `the pyHSS virtualenv is incomplete` | Read the install log; usually a network failure during `pip install`. |
| `install-observability: Grafana signing key fingerprint is ...` | The key downloaded from `apt.grafana.com` doesn't match the pinned one. Check for a proxy rewriting HTTPS, or install with `--no-observability`. |
| `sealing the encryption key with systemd-creds failed` | Read the install log; `systemd-creds` must work on the host. |
| `the web UI did not come up: journalctl -u easyims-api -u easyims-agent` | Read those logs. Check that MariaDB is running and that nothing else holds the listen address and port. |
| The browser warns about the certificate | Expected with the self-signed certificate. Download and trust the CA under **System**. |
| **Software missing on this host** in IMS setup | Rerun the installer. |
| You lost the setup token | `sudo cat /var/lib/easyims/setup-token` (until the first administrator exists). |
| Every administrator is locked out | On the host: `easyimsctl user reset-password USER`, `easyimsctl user unlock USER` or `easyimsctl user disable-mfa USER`. |
| A dynamic routing change cut you off | On the host: `easyimsctl routing disable` stops FRR and turns routing off. |

## See also

- [Open5GS integration](open5gs-integration.md)
- [First setup](../../web/src/docs/getting-started/first-setup.md) and
  [Building a test lab](../../web/src/docs/getting-started/lab.md) (in-app guides)
- [Security best practices](../../web/src/docs/operations/security-best-practices.md)
- [Troubleshooting](../../web/src/docs/operations/troubleshooting.md)
