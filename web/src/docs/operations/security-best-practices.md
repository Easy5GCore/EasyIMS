---
title: Security best practices
summary: What needs protecting on an IMS, how EasyIMS protects secrets, subscriber keys, logs and the GUI, and a checklist for management access, the firewall, TLS, carriers and component updates.
order: 7
routes: [/secrets, /system]
tags: [security, hardening, secrets, KEK, encryption, TPM, subscriber keys, Ki, K, OPc, redaction, TLS, certificate, CA, management network, firewall, toll fraud, updates, upgrades, two-factor]
---

An IMS holds the keys that authenticate every SIM, credentials that let anyone make paid calls through your carriers, and the controls of a phone network. This page explains how EasyIMS protects each of them, and what you should do on top.

## What needs protecting

| Asset | If it leaks or is misused |
|---|---|
| **Subscriber keys** (K, OPc) | Anyone with them can clone the SIM's identity and register as that subscriber |
| **Carrier credentials and trunks** | Toll fraud: thousands of premium or international calls billed to you, typically overnight |
| **Management access** (GUI, API tokens, SSH) | Full control of the network, its subscribers and its configuration |
| **Signalling and logs** | Subscriber identities, numbers, locations (cell IDs) and who called whom |
| **Diameter and internal interfaces** | Forged registrations, QoS or charging requests |

## How EasyIMS protects them

### Secrets

Passwords and keys found in configuration files (database passwords, carrier passwords, the log-shipping TLS client keys…) are moved into an encrypted secret store:

- A 256-bit key-encryption key is sealed with `systemd-creds`, bound to the host's TPM when it has one, in `/etc/easyims/credentials/`. Each secret is encrypted with its own data key (AES-256-GCM).
- Files show `«secret:name»` placeholders, on screen and in every stored revision. The real value is written only into the file on disk.
- The **Secrets** page lists each secret, the files it is found in and when it changed. Values are never displayed or logged; **Change secret** (needs `config.advanced`) replaces one, and is audited as `secret.set`.
- Secrets EasyIMS generates (database passwords, pyHSS's provisioning key, the conference ARI password, the SMPP test account) can be **rotated** from the Secrets page: a new random value is deployed everywhere it is used, restarting only the services concerned. Secrets stored in the configuration history under older masking rules are re-masked automatically. See [Secret rotation and history masking](/docs/operations/secret-rotation).

### Subscriber keys

K and OPc are **write-only**: they can be set when creating or importing a subscriber, or replaced, but no page or API returns them. They go only to the HSS, and every change is audited (`subscriber.keys`) without the values. The HSS (pyHSS) stores them in its MariaDB database, which listens on loopback only; protect the host's disk accordingly. Full and subscriber backups contain them too, encrypted with the backup's passphrase: only admins can make or download one, and every download is audited. See [Backup and restore](/docs/operations/backup-and-restore).

### Logs and traces

Before any log line leaves the agent, and before any SIP or Diameter message is stored by the trace, secrets are masked: K and OPc, nonces, responses, AUTS, CK and IK, passwords in database URLs, Authorization headers, PEM private keys, and any long run of hex digits that isn't a Call-ID. Traces and logs still contain identities and numbers.

### The GUI

- **HTTPS only.** The installer creates a self-signed certificate. On the **System** page, the card **Certificate the GUI is served with** shows its subject, issuer, validity and SHA-256 fingerprint, and offers **Issue from the appliance CA** (certificates valid 397 days, renewed automatically within 30 days of expiry; the **Appliance CA** is valid 10 years and can be downloaded) or **Upload your own** (PEM certificate, intermediates and key; the key is never shown again). List the names and addresses you reach the GUI by, so the issued certificate matches.
- **One address.** The GUI listens on one explicit address (by default the one holding the default route) on port 8443, never on all addresses.
- **Sign-in protection**: argon2id passwords of at least 12 characters, two-factor sign-in with passkeys or TOTP, 12-hour sessions with a 30-minute idle timeout, lockout after 10 failures. See [Users, roles and tokens](/docs/operations/users-roles-and-tokens).
- **Grafana** has no port of its own; it is reached only through the GUI with your session.

### Internal interfaces

The I-CSCF, S-CSCF, HSS, PSTN gateway's IMS side, SMSC, MMTel TAS, conference focus, charging gateway, databases, metrics and the trace collector listen on loopback addresses and are unreachable from the network. Only the P-CSCF, media, Rx/N5, Ut (XCAP, when on), DNS, carrier trunks and the GUI face the outside, and the built-in firewall decides who may reach each. See [Service addresses](/docs/network/service-addresses) and [Firewall](/docs/network/firewall).

### Accountability

Every change, sign-in and denied attempt is in the hash-chained [audit log](/docs/operations/audit).

## The appliance owns its components

EasyIMS installs, configures and tests a specific version of each component together: Kamailio (with its IMS modules built from source for this appliance, with EasyIMS's fixes), rtpengine, pyHSS, the SMSC (VectorCore SMSC, built with EasyIMS's patches), Asterisk, BIND, FRR, MariaDB, Redis, Prometheus and Grafana. Kamailio's packages are held and the monitoring packages pinned, so the operating system's updates don't replace them.

> [!IMPORTANT]
> Don't upgrade, rebuild or replace these components yourself (with `apt`, `pip` or a source build). A different version can change configuration syntax, module behaviour or database schemas that EasyIMS relies on. Component updates come with EasyIMS releases, tested together: running a new release's `install.sh` upgrades in place and keeps the configuration and data.
<!-- verify: no upgrade page in the GUI yet; the signed APT repository of ADR-0018 is still proposed, so a release is installed by rerunning its install.sh -->

Keep the rest of the operating system patched according to your policy.

## Checklist

### Management access

- **Put management on its own network**, separate from the UE-facing and carrier-facing networks, and never expose it to carriers or the internet.
- **Fill the firewall's `@mgmt` set** with your administrators' subnets; an empty set means anyone may reach the GUI and SSH.
- **Restrict or close SSH** (port 22 in the firewall settings, or 0 to block it) if you don't need it, and use keys rather than passwords.
- **Replace the self-signed certificate** with one from the appliance CA (and install the CA on admin workstations) or from your organisation's CA.
- **Keep backups off the host and their passphrases apart from them.** A full backup holds every secret, the encryption key included. See [Backup and restore](/docs/operations/backup-and-restore).
- **Require two-factor sign-in**, prefer passkeys, give people personal accounts with the least privilege they need, and scope and expire API tokens.

### Network and firewall

- Keep the firewall in **appliance** mode.
- **Allow-list carriers**: give every carrier its exact signalling addresses so the `@carriers` set contains only them. Nobody else can reach the trunk ports.
- **Limit `@ue` and `@core`** to the packet core's UE pools and core network, so the P-CSCF and Rx/N5 aren't reachable from elsewhere.
- **Only answer DNS where needed**; it is open to any source on the addresses it serves.
- **Watch firewall drops** (Logs, function Firewall) for scanning and misconfigured peers.

### PSTN and toll fraud

- Add an international route only if you need it, and restrict it by prefix.
- Set a **Channel limit** on each carrier, and a spending limit at the carrier.
- Use strong, unique passwords for registration-auth carriers.
- Watch the **IMS: PSTN breakout** dashboard for unusual call volumes, especially at night. See [Numbering and routes](/docs/pstn/numbering-and-routes#toll-fraud-prevention).

### Subscribers and data

- Transfer SIM key files (K, OPc) over a secure channel, import them, then delete the source files. Never email them.
- Treat log downloads, shipped logs, traces and pcaps as personal data: limit who has `logs.read`, and store shipped logs securely.
- Ship logs off the host and review the audit log regularly.

### Operations

- Make changes through EasyIMS, not by editing files over SSH, so they are validated, reviewed and recorded.
- Don't install unrelated software on the IMS host.
- Keep the host clock synchronised (System page, **Time sources**): authentication, TLS and logs depend on it.

## See also

- [Firewall](/docs/network/firewall)
- [Users, roles and tokens](/docs/operations/users-roles-and-tokens)
- [Audit](/docs/operations/audit)
- [Logs](/docs/operations/logs)
- [Subscribers and the HSS](/docs/ims/subscribers-and-hss)
