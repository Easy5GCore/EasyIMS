---
title: Components
summary: The component pages (Kamailio CSCFs and TAS, pyHSS, rtpengine, Asterisk, SMSC, MMSC, DNS, Redis, MariaDB and the rest) - the file list, the Settings, Advanced and Flow views, drafts, review and apply, history, and the documents menu.
order: 20
routes: [/config/$component]
tags: [components, configuration, settings catalog, Advanced, Monaco, editor, Flow, kamailio, P-CSCF, I-CSCF, S-CSCF, TAS, pyHSS, rtpengine, Asterisk, SMSC, MMSC, MM1, Redis, MariaDB, BIND, DNS, chrony, Prometheus, Grafana, documents menu, draft, review, apply, history, rollback, side-nav]
---

Each item under **Components** in the sidebar opens the page of one piece of software EasyIMS manages. The page shows every configuration file of that component, lets you change it setting by setting or as text, and applies the change safely. The life cycle every change goes through (draft, review, apply job, history, rollback) is explained in [Configuration and deploy](/docs/operations/configuration-and-deploy); this guide explains the page itself.

## Concepts

**A component** is one program, or a few that belong together, plus its configuration files and its systemd units (the services systemd runs). For the P-CSCF the component is `/etc/kamailio_pcscf` and `kamailio-pcscf.service`.

**The live files are the truth.** EasyIMS reads and edits the files on disk, so a change made over SSH shows up here, and a change made here is a normal edit you can read in the file.

**Views of one file.** **Settings** lists the file's settings as a form, with the explanation of each. **Advanced** is the file itself in a code editor. On the Kamailio components, **Flow** draws the routing logic as a flowchart. All views edit the same draft, so you can switch freely.

**The documents menu.** The book icon beside the page title opens a menu of the documentation that explains the component: the guides in this documentation (architecture, registration, PSTN and so on), then [Configuration and deploy](/docs/operations/configuration-and-deploy), and, for the components with a settings catalog (Kamailio, pyHSS, rtpengine, Redis, MariaDB), links to the upstream reference documents the catalog was generated from.

**The settings catalog.** To show settings that are not in the file yet, with their default and an explanation, EasyIMS ships a catalog generated from each project's own documentation and source. The catalog's version is shown at the top right of the Settings view.

## How EasyIMS does it

| Sidebar name | What it is | Applying |
|---|---|---|
| **P-CSCF, I-CSCF, S-CSCF** | The Kamailio SIP proxies of the IMS core | `kamailio-<role>.service`, restarted; the configuration is checked with Kamailio itself first |
| **MMTel TAS**, **MMTel services and Ut** | The telephony application server (Kamailio) and the service that holds supplementary services | restarted |
| **HSS (pyHSS)**, **Charging gateway** | Subscriber data over Diameter; the Ro charging link to an external OCS | restarted |
| **RTPengine** | The media relay | restarted; media of calls in progress drops |
| **PSTN gateway**, **Conference focus**, **Voicemail** | The Asterisk instances | reloaded (PSTN gateway) or restarted |
| **SMSC**, **MMSC**, **MMS phone gateway** | Messaging | restarted; queues are kept |
| **Redis**, **MariaDB** | The data stores | restarted |
| **DNS (BIND)**, **Hosts file**, **Host time** | Name service, the hosts file and chrony | BIND reloads; the hosts file applies at once |
| **Monitoring**, **Dashboards** | Prometheus with its exporters, and Grafana | restarted |

Review and apply always say what applying will do to the component's users before you confirm.
