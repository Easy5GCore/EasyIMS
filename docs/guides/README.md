# EasyIMS guides

Step-by-step guides for installing EasyIMS and connecting it to the networks around it. For a whole
cluster, start with EasyManager's
[deployment workflows](https://github.com/Easy5GCore/EasyManager/blob/main/docs/guides/deployment-workflows.md);
for this product, the installation guide, then the Open5GS guide; the others are optional features. Every setting
these guides mention is also documented inside the GUI.

| Guide | What it covers |
|---|---|
| [Installation](installation.md) | Requirements, building the release, `install.sh` and its options, what gets installed and built, first login, the setup wizard, upgrades, ports, file locations, backups and install troubleshooting. |
| [Unattended install](unattended-install.md) | `install.sh --answers FILE` from cloud-init: the answer file, the preseeded setup token, claim at birth by EasyManager and `easyimsctl owner code --json`. |
| [Upgrade by API](upgrade.md) | Release push: build and sign a release, push it to a node (`/system/releases`, `/system/upgrade`), the pair order (standby first), the error codes and job kinds EasyManager's orchestrator relies on, offline releases (prebuilt Kamailio modules and pyHSS). |
| [Upgrade and roll back](upgrading.md) | Updating to a new release: backup first, verify the download, what restarts, and how to roll back. |
| [Open5GS integration](open5gs-integration.md) | Connecting EasyIMS to Open5GS for VoLTE and VoNR: the `ims` APN and its QoS, the P-CSCF in the SMF, UE pool routing (static, or learned over BGP from the core), Rx to the PCRF, N5 to the PCF through the SCP, subscriber import, end-to-end verification and troubleshooting. |
| [PSTN integration](pstn-integration.md) | SIP trunk carriers, numbering and routes, DIDs mapped to subscribers, caller ID, test short codes, how emergency numbers are refused, toll-fraud protection. |
| [PSTN routing rules, least cost and PBX links](pstn-routing-rules.md) | Ordered rules by caller, time and pattern, number and caller ID changes, blocking, carrier rates with cheapest-first order, failover on SIP codes, and linking a PBX with an extension range both ways. |
| [Wi-Fi calling](wifi-calling.md) | VoWiFi through the stack's ePDG, EasyCore-ePDG (the VectorCore fork), and Open5GS, on the same `ims` APN and pool as LTE. |
| [Online charging](charging.md) | Ro to an external OCS such as SigScale, or to a 5G CHF through EasyIMS's Ro→Nchf gateway; failure and out-of-credit policies; Gy and the IMS APN. |
| [Sending SMS](sending-sms.md) | Messaging subscribers from the SMS page or an API token: numbers, saved lists or everyone, senders, limits, part counter, per-recipient delivery results, cancel and audit. |
| [Backup and restore](backup-and-restore.md) | Encrypted full backups and subscriber backups, scheduled backups copied to SFTP, S3 or a mounted folder, restoring onto the same or a new host, `easyimsctl backup`, importing subscribers from an Open5GS dump. |
| [Call records](call-records.md) | The Call records page: every call with its result, access and carrier, filters, CSV export, retention and usage reports. |
| [Ownership by EasyManager](easymanager-ownership.md) | Let an EasyManager own this node: the owner code, what becomes read-only, single sign-on, both nodes of a pair, embedding, release. |
| [MMS](mms.md) | Picture and group messages: the VectorCore MMSC behind EasyIMS's MMS phone gateway (MM1), notifications over SMS over IMS, phones' settings, what the packet core must route. |
| [Test phone](test-phone.md) | The built-in synthetic phone pair that registers, calls, exchanges audio, hangs up and reports the failed step every few minutes; settings, results, what it does not prove. |
| [Voicemail](voicemail.md) | Built-in voicemail and message waiting: mailboxes and which calls they take, PINs, the voicemail number on Android, iPhone and the SIM (EF.MBDN/EF.MBI with pySim), MWI by SIP NOTIFY and by SMS, listening in the GUI. |
| [High availability](high-availability.md) | An active/standby pair of two hosts: what moves and what replicates, what a failover loses, requirements, pairing from the GUI and the command line, switchover, maintenance, re-seed, replace, dissolve, upgrades, backups and troubleshooting. |

More reading:

- The in-app guides, also readable here: [web/src/docs/](../../web/src/docs/getting-started/overview.md)
