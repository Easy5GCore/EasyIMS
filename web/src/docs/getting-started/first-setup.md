---
title: First setup
summary: Install the appliance, create the administrator, run the IMS setup wizard, add subscribers and make the first call.
order: 2
routes: [/ims]
tags: [install, installer, setup token, wizard, deploy, first call, quick start]
---

This page takes a new host to a working voice call. Each step links to the page that explains it in
depth; you can follow this one alone the first time.

![The eight steps from install to the first call](img/getting-started-first-setup.svg "Install, create the administrator, configure and deploy the IMS, prepare the packet core and routing, add subscribers, call.")

## Before you start

You need:

- **A host for EasyIMS**: Ubuntu 26.04 on amd64, with systemd, at least 4 GB of RAM and 8 GB free on
  `/`. A virtual machine is fine. Give it a fixed address on the network your packet core can reach.
- **A packet core** that you control, normally Open5GS. EasyIMS does not change it; you make the
  changes it lists. See [Packet core integration](/docs/ims/packet-core-integration).
- **Phones with SIMs whose keys you know** (IMSI, K, OPc), on the PLMN your packet core serves. A lab
  uses the test PLMN 001/01; see [Building a test lab](/docs/getting-started/lab).

## 1. Install

The installer comes as a release directory. Run it as root on the target host:

```sh
sudo ./install.sh
```

It checks the platform first and refuses to continue on another OS or architecture, with too little
memory or disk, or without systemd. `--force-os` skips only the OS version check.

| Option | Default | What it does |
|---|---|---|
| `--listen ADDRESS` | the address of the interface with the default route | The one address the web interface listens on. `0.0.0.0` and `::` are refused, and the address must exist on the host. |
| `--port PORT` | `8443` | The HTTPS port of the web interface. |
| `--no-observability` | off | Skips Prometheus, the exporters and Grafana. |
| `--yes` | off | Doesn't ask for confirmation. |

The installer:

- installs MariaDB, Redis, chrony, nftables, Kamailio with its IMS modules, rtpengine, BIND and
  Asterisk from the Ubuntu archive, and keeps their stock services from starting;
- builds the P-CSCF's IMS modules from upstream Kamailio source, and rebuilds some of Ubuntu's
  other IMS modules with EasyIMS's fixes (see
  [why](/docs/ims/registration-and-security#why-easyims-builds-its-own-p-cscf-modules));
- installs FRR for dynamic routing, stopped until you set routing up;
- installs pyHSS in `/opt/pyhss`, and the SMSC;
- sets up crash recording (systemd-coredump);
- creates the key that encrypts secrets in the database and seals it with `systemd-creds`
  (to the TPM when there is one);
- starts the EasyIMS API and agent and waits until the web interface answers.

It ends by printing the web address, the **setup token** and the path of its log
(`/var/log/easyims-install.log`). Later releases are installed by API (see [Upgrades](/docs/operations/upgrades)); running the
installer again from a release is the break-glass way. Either way EasyIMS is upgraded in place and
keeps the configuration, the database, the encryption key and a deployed IMS.

> [!NOTE]
> The IMS services are installed but not running yet. They start when you deploy from the IMS
> setup wizard in step 4.

## 2. Create the administrator

Open `https://<address>:8443/`. The certificate is self-signed on first start; you can download the
appliance's CA under **System** and trust it in your browser.

While no user exists, the address leads to **Welcome to EasyIMS**:

| Field | Rule |
|---|---|
| Setup token | The token the installer printed. It is also in `/var/lib/easyims/setup-token` until the first user exists. |
| Username | 2 to 64 characters; `admin` is proposed. |
| Display name | Optional. |
| Password | At least 12 characters. |
| Repeat password | Must match. |

**Create administrator** signs you in. The token file is deleted once the user exists.

```sh
sudo cat /var/lib/easyims/setup-token
```

> [!TIP]
> Turn on two-factor sign-in early: **Users & access → Sign-in policy → Require two-factor
> sign-in**. You need a passkey or an authenticator app on your own account first. With the policy
> on, users without a second factor are sent to enrol before they can do anything else.

## 3. Configure the IMS

Open **IMS setup** (`/ims`). The wizard has six steps; the first four collect values and the last
two review and deploy them. **Save draft** keeps your progress without checking it.

| Step | What you decide | Explained in |
|---|---|---|
| 1. Network identity | MCC and MNC, the IMS domain and realms, DNS mode, database connection limit | [DNS and naming](/docs/ims/dns-and-naming) |
| 2. Addresses | The P-CSCF address phones use, the media address and ports, IPsec, internal addresses | [Registration and security](/docs/ims/registration-and-security), [Calls and media](/docs/ims/calls-and-media) |
| 3. Packet core | Rx to the PCRF, N5 to the PCF, the OCS name | [QoS and policy](/docs/ims/qos-and-policy) |
| 4. Services | Authentication, registration time, workers, NAT pings, application server, SMS, monitoring | [Registration and security](/docs/ims/registration-and-security), [Architecture](/docs/ims/architecture) |

The only value without a default is the **P-CSCF address**: pick the host address on the network
that the UE pool is routed to, or let the **Addressing** card at the top of step 2 hand out every
service address from one subnet (see [Service addresses](/docs/network/service-addresses)). Everything else has a working default for a lab on PLMN 001/01.

If the wizard shows **Software missing on this host**, rerun the installer before deploying.

## 4. Review and deploy

**Review** renders every configuration file, checks the Kamailio configurations with `kamailio -c`
(and BIND and Prometheus with their own checkers), and lists each file as new, changed or
unchanged. If you edited a file by hand under Configuration, your edits are merged into the new
version; a conflict must be resolved before you can deploy. Click a file to see its diff.

Above the **Deploy** button, the **No emergency calling** box states that EasyIMS does not support
emergency calling. Tick it to acknowledge that before the wizard deploys: EasyIMS records your user
name and the time, and writes an `ims.emergency_ack` record to the audit log. The box is asked once;
afterwards it shows who acknowledged it and when, and so does the PSTN Breakout page's emergency
notice. See [Emergency calls](/docs/pstn/emergency).

**Deploy** runs a job that:

1. checks the installed software;
2. renders and validates the configuration;
3. creates the databases and their accounts;
4. writes the files, keeping the previous versions;
5. starts the services in order (DNS, the charging gateway when charging uses a CHF, rtpengine,
   the HSS, then the S-CSCF, I-CSCF and P-CSCF, then the PSTN gateway, the SMSC, the MMTel services
   and monitoring, each when it is on);
6. checks that every service stays up for 15 seconds;
7. saves the site as deployed and refreshes the firewall.

> [!WARNING]
> The first deployment starts every service. Later ones restart only the services whose files
> change (the review step's **Services** table lists them, and the confirmation says whether
> calls in progress are dropped). If any step fails, the previous files are put back and the
> services the deployment restarted are restarted with them.

The job page shows every step with its log. When it ends, **Health** should show every function
green. See [Configuration and deploy](/docs/operations/configuration-and-deploy) for how later
changes work.

## 5. Prepare the packet core

Open **Packet core** (`/packet-core`). Choose your core type and release, and whether you run VoLTE,
VoNR or both. The **Core requirements** card lists, with copyable snippets for your Open5GS release,
what the core needs:

- an `ims` APN/DNN with a QCI 5 default bearer and PCC rules for QCI 1 (voice) and QCI 2 (video);
- the EasyIMS P-CSCF address in the SMF's `p-cscf` list;
- a route for the UE pool toward EasyIMS, without NAT;
- the PCRF accepting the P-CSCF as a Diameter peer (VoLTE), or an SCP that reaches the PCF (VoNR);
- on Open5GS, freeDiameter's message-dump extension (`dbg_msg_dumps`) turned off: it can freeze the
  PCRF's or the HSS's Diameter when a peer drops.

Make the changes on the core, then **Run checks**. Some items, such as the radio supporting a QCI 1
bearer, can only be confirmed by you; confirm them once they are true. Details in
[Packet core integration](/docs/ims/packet-core-integration).

## 6. Route the UE pool

Phones get their addresses from the packet core, so EasyIMS needs a route back to them. Under
**Network → Routes → UE pool routing**, add the pool (for example `203.0.113.0/24`) with the address
of the Open5GS host that owns it. Without this route, replies to phones follow the default gateway
and registration fails. A static route is the default; the pool can also be learned over OSPF or
BGP, for example from a BGP session with the core. See [Routing](/docs/network/routing).

## 7. Add subscribers

Open **Subscribers**. Either **Add subscriber** (IMSI, MSISDN, then K and OPc or OP) or **Import from
Open5GS**, which copies subscribers and their keys straight from the Open5GS database. A subscriber
needs the same IMSI and keys in the packet core and in EasyIMS, and the `ims` APN/DNN in the core.
See [Subscribers and the HSS](/docs/ims/subscribers-and-hss).

## 8. Make the first call

1. On the phone, turn VoLTE (or VoNR) on and restart its connection, for example with airplane mode.
2. Watch **SIP trace**: a REGISTER answered with 401, then a second REGISTER answered with 200 OK.
   The subscriber's page then shows it as registered.
3. Call a second registered phone by its MSISDN. The trace shows the INVITE through the P-CSCF,
   S-CSCF and I-CSCF, and the 180 and 200 back.

If registration stalls, start with [Troubleshooting](/docs/operations/troubleshooting); the SIP
trace usually shows where. The [registration](/docs/ims/registration-and-security) and
[call](/docs/ims/calls-and-media) pages show the expected ladders.

## Common mistakes

- **Choosing a P-CSCF address the phones can't reach.** It must be on the path from the UPF, and the
  UPF must not NAT the UE pool toward it.
- **Different keys in Open5GS and EasyIMS.** The phone attaches (the core accepts it) but IMS
  registration fails at the 401. Import from Open5GS to avoid typing keys twice.
- **Forgetting the PCC rules in the core.** Registration works, but every call is released when the
  QoS request fails. See [QoS and policy](/docs/ims/qos-and-policy).
- **Testing with a phone that has VoLTE off or no IMS profile for your PLMN.** It never sends a
  REGISTER; the trace stays empty.

## See also

- [What EasyIMS is](/docs/getting-started/overview)
- [Building a test lab](/docs/getting-started/lab)
- [Packet core integration](/docs/ims/packet-core-integration)
- [Configuration and deploy](/docs/operations/configuration-and-deploy)
