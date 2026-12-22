---
name: deploy-easycore-stack
description: Use when deploying, rebuilding or upgrading the whole EasyCore stack (EasyOpen5GS packet core + EasyIMS IMS + the VectorCore ePDG for VoWiFi), in L3 (routed, default) or L2 networking. Covers addressing plan, VMs, installs, core plan, OSPF/BGP, DNS, subscribers, SUCI keys, ePDG and verification, with the exact API calls.
---

# Deploy the EasyCore stack (EasyOpen5GS + EasyIMS + ePDG)

This file is identical in the EasyOpen5GS and EasyIMS repositories. Follow it step by step; do not skip a
"check before moving on".

**Read first**
- The EasyIMS <-> EasyOpen5GS "link" (pairing; `/api/v1/link/*` on the core) is **not built on the EasyIMS side yet**.
  Integration today is by **explicit settings on both sides**, as below. Do not call `/link/*`.
- The reference-lab values (section 11) are the worked example and the defaults. Every site-specific value is a named
  input (section 2): ask for it, never guess, never hardcode passwords.
- Lines marked **[UNVERIFIED]** are derived from code or notes but were not seen working in the lab. Say so to the owner.
- The stack is three components, always deployed together: **EasyOpen5GS** (4G/5G core), **EasyIMS** (IMS), **ePDG**
  (VectorCore ePDG + AAA, for VoWiFi). Each is its own host (VM).

## 0. Safety rules (apply to every step)

1. Never `systemctl reload frr`. On Ubuntu 26.04/FRR 10.5 it makes systemd kill FRR two minutes later. Use `restart`,
   and only after telling the owner when phones are attached.
2. On a live core with phones attached, do not restart NFs (`open5gs-*`), re-deploy the core plan, or change the
   network without asking. A core build change restarts every NF and phones need an airplane toggle.
3. Never print, log or commit: subscriber keys (K, OPc, OP), SUCI private keys, passwords, API tokens, setup tokens,
   TCP-MD5/OSPF keys. Read credential files (`*.local.txt`, `passwords.txt`) only by label with `sed -n 's/^LABEL=//p'`
   and pass values on stdin or in a header file; never `cat` them or echo them.
4. Confirm with the owner before destructive steps (deleting VMs/keys/subscribers, restoring dumps, `DELETE` calls).
5. Never claim something works without testing it. Report each check's real output (counts/states, not secrets).
6. Network changes use confirm-or-revert transactions (section 6.4). Confirm only after you verified you can still
   reach the host.
7. Lab data (IPs, VM ids) stays out of the repo except in this file's worked example. Docs/examples elsewhere use
   RFC 5737 addresses and PLMN 001/01.

## 1. What the stack is and the order

```
UE/radio --S1/N2/N3--> EasyOpen5GS core ---Rx/N5/DNS---> EasyIMS
Wi-Fi UE --SWu--> ePDG --S2b--> core SMF/UPF ; ePDG AAA <--SWx--> core HSS ; --S6b--> core SMF
core <==eBGP loopback-to-loopback (UE pools)==> EasyIMS ; every /32 and loopback is in OSPF area 0 on the transit VLAN
```

Order (each step depends on the one before):

1. Inputs and addressing plan (section 2).
2. Site router: OSPF neighbor config (section 3).
3. VMs and OS (section 4).
4. Install EasyOpen5GS and EasyIMS (section 5), first admin, API tokens.
5. Core: network plan + core plan + deploy (section 6). Core must be up first: EasyIMS reads its addresses.
6. BGP loopback and OSPF between core and EasyIMS (section 7), EasyIMS network (section 8).
7. EasyIMS IMS site, packet-core settings, DNS (section 9).
8. Subscribers and SUCI keys: core first, then IMS for MSISDN subscribers (section 10).
9. ePDG (section 11): needs the core's SMF/UPF/HSS addresses, its AAA peers declared in the core plan, its own /32s,
   the Wi-Fi route, and DNS names on the core's BIND.
10. Verification (section 12).
11. L2 alternative (section 13). Worked example (section 14). Troubleshooting (section 15).

## 2. Inputs to collect or decide (ask the owner; show the plan before applying)

| Input | Example / default | Notes |
|---|---|---|
| PLMN MCC / MNC, TAC(s) | 001 / 01, TAC 1 | MNC 2 or 3 digits, keep leading zeros |
| Slices | SST 1 SD 19cde1; SST 1 (no SD) | `sd` is 6 lower-case hex or empty |
| DNNs / UE pools | internet 10.45.0.0/24 (NAT), ims 10.46.0.0/24 (purpose ims), xcap 10.47.0.0/24 (purpose ut) | pools never go into OSPF |
| Domains | `ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org`, `epc.` and `5gc.` zones | derived by EasyIMS/core from the PLMN |
| MGMT address per VM, gateway, DNS | 172.16.0.229 / .220 / .223, gw 172.16.0.1 | static, one per VM |
| Transit VLAN id, subnet, router address, MTU | VLAN 253, 192.168.253.0/24, router 192.168.253.1, MTU 9000 | lab VMs use their MGMT last octet on transit |
| OSPF | area 0.0.0.0, broadcast, no auth, hello 10 / dead 40, host priority 0 | if the site uses md5 auth, ask for the key (never echo it) |
| /32 service range per product and **start address** | core 10.0.51.0/24 from .30; IMS 10.0.50.0/24 from .30; ePDG 10.0.52.0/24 from .30 | see the rule below |
| Radio addresses | eNB 10.0.2.47 -> MME; gNB 10.0.2.48 -> AMF | the radios must reach the core /32s |
| BGP ASNs | core 65030, EasyIMS 65010 | private ASNs; loopback addresses come from the /32 ranges |
| Wi-Fi client subnet(s) | 172.16.4.0/24 | DNS handed to Wi-Fi phones = the core's DNS /32 |
| Admin usernames and passwords | ask | UI enforces 12+ characters; never hardcode |
| Core build / UPF cores | native UPF, 4 workers, `cpu_affinity` | ask the VM's CPU count |

**Planner rule (owner):** service /32s never start at .1 (.1-.29 are the owner's). Ask the start address, then compute
the list yourself and **show every address consumed** (NF -> address) before applying. Do not rely on
`POST /core/allocate` or EasyIMS's `POST /ims/addressing/plan` with `assign:true`: both fill from the block's first
free address. Send explicit addresses instead (`nf_addresses`; `keep` in `/core/allocate`).

Address order used by the reference core (start .30): mme .30, sgwu .31, amf .32, upf .33, pcrf .34, scp .35, hss .36,
smf .37, sgwc .38, **DNS .39**, nrf .40, ausf .41, udm .42, udr .43, pcf .44, nssf .45, bsf .46, **BGP loopback .47**.
EasyIMS (start .30): P-CSCF .30, media .31, DNS .32, Ut/XCAP .33, core-facing (Rx/N5) .34, PSTN media .35, BGP
loopback .36. ePDG (start .30): ePDG .30, AAA .31, osmo-epdg .32 (only if switched to osmo).

## 3. What the site router needs (L3, the primary mode)

Only this, nothing else:

1. The transit VLAN (id, subnet, MTU) reaches the three hosts' second NIC.
2. **OSPF area 0 on that VLAN**, broadcast network, the router as DR (hosts run priority 0), hello 10 / dead 40, no
   authentication unless you decided otherwise (then the same key on the hosts' Network page).
3. The router's own address on the VLAN (lab: 192.168.253.1) and the hosts' transit addresses (lab: 192.168.253.229,
   .220, .223). The VLAN MTU must equal the hosts' (9000), else adjacency stays in ExStart (the ePDG runs 3000 with
   `mtu-ignore`; see section 11).
4. Nothing about BGP: the core <-> EasyIMS eBGP is loopback to loopback across OSPF-learned /32s. No BGP config, no
   UE-pool routes, no static routes on the site router. UE pools are never announced into OSPF.
5. Radio networks and Wi-Fi networks must be able to reach the /32 ranges (the router learns them over OSPF); Wi-Fi
   phones use the core's DNS /32 as their DNS.
6. Do not redistribute or filter the /32s out. The hosts import only /32s of the service subnets.

Check on the router (give the owner these, do not log in unless asked): `show ip ospf neighbor` shows three neighbors
Full/DROther (core, EasyIMS, ePDG); `show ip route 10.0.51.30` is OSPF-learned.

## 4. Build the VMs

Each VM: Ubuntu 26.04 LTS amd64, 8 vCPU / 16 GB / 64 GB (min 4 vCPU, 8 GB, 40 GB), qemu-guest-agent, NIC 1 = MGMT
(untagged, default route), NIC 2 = transit (VLAN id, MTU 9000 on the bridge). Static MGMT address; the second NIC is
named `ens19` on Proxmox/virtio (check `ip -br link`; the plan's `transit_interface` must match).

### 4.1 Proxmox (pattern from EasyIMS `test/lab/vms/pve-create.sh`; run on the Proxmox host as root)

```sh
IMG=/var/lib/vz/import/ubuntu-26.04-server-cloudimg-amd64.img   # download from cloud-images.ubuntu.com, verify sha256
qm create <VMID> --name <NAME> --ostype l26 --cpu host --cores 8 --memory 16384 \
  --scsihw virtio-scsi-single --net0 virtio,bridge=vmbr0 --net1 virtio,bridge=vmbr0,tag=<VLAN>,queues=8 \
  --serial0 socket --vga serial0 --agent 1 --onboot 1
qm set <VMID> --scsi0 <STORAGE>:0,import-from=$IMG,discard=on,iothread=1
qm disk resize <VMID> scsi0 64G
qm set <VMID> --ide2 <STORAGE>:cloudinit --boot order=scsi0 --ciuser <login> --sshkeys <pubkey-file> \
  --ipconfig0 ip=<MGMT>/24,gw=<GW> --nameserver <DNS> --ciupgrade 0
qm start <VMID>
```

Set the transit MTU on the bridge/VLAN to match the router (9000 in the lab). Set the login password with cloud-init
`--cipassword` (visible briefly in the Proxmox process list) or `chpasswd` over SSH stdin; ask the owner. Check:
`qm guest cmd <VMID> network-get-interfaces` or SSH works, `ip -br link` shows both NICs.

### 4.2 Any other hypervisor / bare metal

Same shape: two NICs (MGMT; transit on the VLAN trunked/tagged to the site router), static MGMT via netplan/cloud-init,
`apt install qemu-guest-agent` where virtualised. Do **not** configure the transit address, OSPF, dummies or FRR by hand
on the core and EasyIMS: their Network pages/plan own it. On a fresh host the transit NIC only has to exist and be up.
The ePDG VM is different: it has no appliance, so you configure its network yourself (section 11.2).

## 5. Install the appliances

Both: build on a build machine (Linux amd64, Go 1.27+, Node 22+, git, make, tar, internet), copy, run on the target.

### 5.1 EasyOpen5GS (core VM)

```sh
git clone https://github.com/Easy5GCore/EasyOpen5GS.git && cd EasyOpen5GS && make dist   # dist/easyopen5gs-<ver>-linux-amd64.tar.gz
scp dist/easyopen5gs-*.tar.gz <login>@<core-mgmt>:
ssh <login>@<core-mgmt> 'tar -xzf easyopen5gs-*.tar.gz && cd easyopen5gs-*-linux-amd64 && sudo ./install.sh --listen <core-mgmt> --yes'
```

`install.sh [--listen ADDR] [--port 8443] [--yes] [--force-os]`: builds Open5GS (Globex5GS fork at the pinned commit,
NFs stay stopped until the core is deployed), installs MongoDB, MariaDB, chrony, nftables, FRR, Prometheus/Grafana, the
API and agent. It ends by printing the web UI URL and a one-time setup token (also in
`/var/lib/easyopen5gs/setup-token`; do not paste it into logs). Log: `/var/log/easyopen5gs-install.log`.
**Upgrade** = rerun `sudo ./install.sh --yes` from a newer tarball: it keeps config, DB, key and the deployed core; it
restarts only the API + agent unless the pinned core build changed, in which case every NF restarts (ask first).

### 5.2 EasyIMS (IMS VM)

```sh
git clone https://github.com/Easy5GCore/EasyIMS.git && cd EasyIMS && make dist             # dist/easyims-<ver>-linux-amd64.tar.gz
scp dist/easyims-*.tar.gz <login>@<ims-mgmt>:
ssh <login>@<ims-mgmt> 'tar -xzf easyims-*.tar.gz && cd easyims-*-linux-amd64 && sudo ./install.sh --listen <ims-mgmt> --yes'
```

`install.sh [--listen ADDR] [--port 8443] [--no-observability] [--yes] [--force-os]`: Kamailio 6.0 (P-CSCF modules built
on the host, ~2 min), rtpengine, BIND, Asterisk 22, MariaDB, Redis, FRR (stopped), pyHSS, SMSC, MMSC, monitoring. IMS
services stay stopped until the IMS is deployed. Prints URL + setup token (`/var/lib/easyims/setup-token`). Log:
`/var/log/easyims-install.log`. Upgrade = rerun from the new tarball (keeps config/DB/key/deployed IMS; restarts
pyHSS/SMSC briefly: quiet period).

### 5.3 First sign-in, password, API access (both appliances; base `https://<mgmt>:8443/api/v1`)

```sh
curl -sk https://<mgmt>:8443/api/v1/setup/status                      # {"needs_setup":true,...}
curl -sk -X POST .../setup/admin -H 'Content-Type: application/json' \
  -d '{"setup_token":"<token>","username":"<admin>","password":"<12+ chars>"}'   # returns a session cookie
curl -sk -c jar -X POST .../auth/login -H 'Content-Type: application/json' -d '{"username":"..","password":".."}'
```

Login answers `{"status":"signed_in","me":{...,"csrf_token":"..."}}` (or an MFA step: `POST /auth/login/totp`) and sets a
session cookie: keep it with `-c/-b jar` and send `X-CSRF-Token: <csrf_token>` on every POST/PUT/DELETE (cookie
sessions only). Change a password: `POST /auth/password {"current_password","new_password"}`.
For automation make an API token (shown once): `POST /tokens {"name":"deploy","permissions":[...],"expires_at":".."}`
(omit `permissions` = all of yours; EasyOpen5GS also has `/service-accounts`). Use it as `Authorization: Bearer <token>`
(no CSRF header needed). Keep tokens in a mode-600 file and load the header with `curl -H @file`.
Trust the appliance CA (`GET /system/tls/ca.pem`) or use `-k` in a lab.
Check before moving on: `GET /auth/me` returns the admin; `GET /setup/status` says `needs_setup:false`.

## 6. Core (EasyOpen5GS), L3 primary path

All calls on the core's API. Job/transaction wording below is exact.

### 6.1 Inspect the host and build the plan

`GET /core/site` returns `{site, defaults, applied, deployed, problems}`. `GET /core/host` lists the host's interfaces
(use it to confirm the transit NIC name). Build the plan from the saved `site` (edit a copy, never invent fields), then:

```
PUT /core/site        body = the full site        -> saves the draft; response has "problems"
POST /core/preview    {}                          -> files/units/network risks, "problems", "expect"
```

Reference plan (this is `EasyOpen5GS/test/lab/vm124/site-20261217.py`; replace inputs from section 2):

- `core_type: "both"`; `identity`: mcc, mnc, `tacs:[1]`, network_full/short, mme_gid/code, amf_region/set/pointer, `slices`.
- `network`: `{"mode":"l3","nat_interface":"eth0","l3":{"transit_interface":"ens19","transit_address":"<core-transit>/24",
  "area":"0.0.0.0","block":"10.0.51.0/26","nf_addresses":{"mme":"10.0.51.30",...,"bsf":"10.0.51.46"},
  "dns_address":"10.0.51.39","ospf_priority":0,"hello":10,"dead":40,"mtu_ignore":false,"auth":"none","source_nf":"scp"}}`.
  `block` must contain every /32 and the DNS /32; `source_nf:"scp"` makes the host's routed traffic leave from the SCP /32.
- `dnns`: `[{"name","subnet","gateway","dns":["<dns /32>"],"mtu":1380,"nat":bool,"announce":true,"purpose":""|"ims"|"ut"}]`
  (`announce:true` = the pool is advertised to the BGP neighbor).
- `bgp`: `{"asn":65030,"neighbors":[]}`; the EasyIMS neighbor goes in `ims.bgp` (below). The BGP loopback itself is a
  Network-page interface (6.3).
- `ims`: `{"enabled":true,"dnn":"ims","pcscf":["<P-CSCF /32>"],"pcscf_identity":"pcscf.ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org",
  "pcscf_address":"<EasyIMS core-facing /32>","pcscf_port":3871,"n5":true,"xcap":true,
  "sms_over_ims":"sip:smsc.ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org:7090;transport=tcp",
  "aaa_peers":[{"identity":"aaa.epc.mnc<MNC>.mcc<MCC>.3gppnetwork.org","address":"<AAA /32>","port":3868}],
  "share_metrics":true,"sources":[every EasyIMS address that talks to the core + ePDG/AAA addresses],
  "networks":["<IMS /24>","<ePDG /24>"],"dns":"<EasyIMS DNS /32>","epdg":"<ePDG /32>",
  "bgp":{"address":"<EasyIMS BGP loopback>","remote_asn":65010,"bfd":true,"multihop":2,"update_source":"<core BGP loopback>"}}`.
  `ims.dns` makes the core's BIND forward the IMS zone to EasyIMS; `ims.epdg` makes BIND answer
  `epdg.epc.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org` with the ePDG /32; `aaa_peers` make the HSS (SWx) and SMF (S6b)
  connect to the ePDG's AAA.
- `dns`: `{"clients":[Wi-Fi/MGMT/transit CIDRs allowed to use BIND],"records":[{"name":"wo.vzwwo.com","address":"<ePDG /32>"}]}`
  (extra carrier Wi-Fi-calling names go here; the UE pools of DNNs handing out the core DNS are added automatically).
- `upf`: native backend if the VM has the CPUs: `{"backend":"native","workers":4,"cpu_affinity":[4,5,6,7],"n6_steering":"fixed","receive_batch":16,"transmit_batch":16}`; else `{"backend":"socket"}`.
- Keep `suci.keys` as returned (do not null it).

Validation rules worth knowing: multihop BGP needs `update_source` and it must be an address of the host **or one the
plan adds** (the lab's loopback `10.0.51.47` is added by 6.3 first, so it can fail on a fresh host: do 6.3 before
setting `update_source`, or leave `ims.bgp` off until section 7). `GET /core/site` `problems` must contain no
`severity:"error"` before you deploy.

### 6.2 Deploy (job + network transaction)

```sh
preview=$(curl .. -X POST $U/core/preview -d '{}')                       # must have no errors in "problems"
body = {"expect": preview.expect, "acknowledge_risks": [r.id for r in preview.network.risks]}   # show the risks to the owner first
POST /core/deploy  body                                  -> {"job_id": N}      (409 core.stale = the plan changed after the preview: re-preview)
GET  /jobs/N                                             -> poll every 2 s until status != "running"; print steps (status | name)
```

Applying the host network is a confirm-or-revert transaction. **The job waits only 180 s for it.** While the job runs,
poll `GET /network/transactions` and as soon as one has `"status":"pending"`: first check you can still reach the host
(new SSH/API call), then `POST /network/transactions/{id}/confirm` with `{}`. If it times out the network reverts and
the job fails: fix the cause and redeploy. `test/lab/vm124/deploy-site.sh [--dry-run]` implements exactly this loop.
Check before moving on: job `status` is success; `GET /core/status` shows `deployed:true`, NFs running; `ip -br a` has
the `dummy-*` /32s; `GET /network/routing/status` shows OSPF neighbor Full with the site router.

### 6.3 BGP loopback (core side)

On the core's **Network** model: `GET /network` -> add an interface `dummy-bgp` (kind dummy) with `<core BGP loopback>/32`
and advertise it into OSPF (`routing.advertise`: `{"kind":"service-address","interface":"dummy-bgp","prefix":"<ip>/32","via":["ospf"]}`),
then `POST /network/preview` (body = the model), `POST /network/apply {"model":..., "acknowledge":true,"timeout_sec":N}`,
confirm with `POST /network/transactions/{id}/confirm`. Admin-owned interfaces survive core deploys. Do this with the
core network model GET/edit/POST cycle; copy the exact field names from your `GET /network` answer (same model family as
EasyIMS's: `interfaces`, `routes`, `routing{ospf,bgp,advertise,import,transits}`, `firewall`).
Check: `ip -br a show dummy-bgp`; the router (or `GET /network/routing/ospf/routes`) shows the /32.

### 6.4 Network transaction reference (both appliances)

| Call | Meaning |
|---|---|
| `GET /network` | current model |
| `POST /network/preview` body = model | validate, show file changes, no side effects |
| `POST /network/apply` `{"model":..,"acknowledge":bool,"timeout_sec":N}` | apply; reverted unless confirmed before the deadline |
| `GET /network/transactions` | list; the open one has `status:"pending"` |
| `POST /network/transactions/{id}/confirm` | keep it |
| `POST /network/transactions/{id}/revert` | undo now |
| `GET /network/routing/status`, `/ospf/routes`, `/rib`, `/events` | live OSPF/BGP/BFD state |

## 7. Core <-> EasyIMS BGP and OSPF (internal; the site router is not involved)

Both sides: a dummy `dummy-bgp` loopback /32, advertised into OSPF; eBGP multihop 2 + BFD between the loopbacks, each
side's own loopback as `update_source`. The core announces only the DNN pools with `announce:true` and accepts nothing;
EasyIMS accepts only the UE pools from that neighbor. **The session cannot come up before both loopbacks are in OSPF**
(each needs the other's /32 route). Order:

1. Core loopback in OSPF (6.3) and EasyIMS loopback in OSPF (8.2).
2. Core: `ims.bgp` as in 6.1 (address = EasyIMS loopback, `remote_asn`, `multihop:2`, `update_source` = core loopback,
   `bfd:true`) and `bgp.asn`; preview; deploy (6.2).
3. EasyIMS: BGP neighbor = core loopback, remote_asn = core ASN, multihop 2, `update_source` = EasyIMS loopback, bfd,
   neighbor import preset `ue-pools` (8.3).
Check: core `GET /core/status` -> `bgp` Established; EasyIMS `GET /network/routing/status` -> `bgp` neighbor
`state:"Established"`, `accepted` = number of announced pools; `bfd` up.

## 8. EasyIMS network (L3)

### 8.1 Interface plan
`GET /network` on EasyIMS. The transit NIC gets `<ims-transit>/24` (MTU as the VLAN); a dummy (lab `svc0`) holds the
service /32s; a second dummy `dummy-bgp` holds the BGP loopback. `POST /ims/addressing/host-plan {"addresses":[...]}`
derives the dummy/addresses/announcements for an L3 plan (it saves and applies nothing). Use explicit addresses
(planner rule, section 2).

### 8.2 Routing
`routing.ospf` (area 0.0.0.0, `transits:[{interface:<transit>, ospf:{area:"0.0.0.0", network:"broadcast", priority:0, hello:10, dead:40, auth:"none"}}]`),
`routing.advertise` = every service /32 and the loopback (`via:["ospf"]`), `routing.import` = the lab imports all with the
guard on (`preset:"all"`, `reject_ue_pools:true` so OSPF never installs UE pools). Preview, apply, confirm (6.4).

### 8.3 BGP neighbor and UE pool routes
`routing.bgp`: `{"asn":65010,"neighbors":[{"address":"<core BGP loopback>","remote_asn":65030,"bfd":true,"multihop":2,"update_source":"<ims BGP loopback>","import":{"preset":"ue-pools"}}]}`
(EasyIMS import presets: all, default-and-ue-pools, default-only, ue-pools, none, custom). Add one UE pool route per pool
(`routes[]`: `purpose:"ue_pool"`, `destination:<pool>`, `gateway:<core transit address>`, `source:"learned-with-fallback"`)
so a static route via the core's transit address takes over while BGP is down. Firewall: `firewall.ue_pools` = the pools,
`firewall.core_peers` = the core's /32s. Apply and confirm.

## 9. EasyIMS IMS site and packet-core settings

1. `GET /ims/site` -> `{site, effective, prerequisites, problems, ...}`. Edit `site` (PLMN `mcc`,`mnc`, `domain`,
   `domain_5gc`, `epc_realm` derived from the PLMN; `pcscf.ip`=P-CSCF /32 and `pcscf.core_ip`=core-facing /32 (Rx/N5 source);
   `rx.peer_ip`/`rx.peer_fqdn`/`rx.realm`/`rx.port 3871` = the core's PCRF /32 (`pcrf.epc...`); `n5.scp_ip` = SCP /32
   (port 7777); `media.ip`, `mmtel.ip`/Ut, `pstn.ip`/`media_ip`; `dns.mode` BIND and `dns.serve_ips` including the IMS DNS /32
   so the core can forward the zone; `wifi.qos`). Use `POST /ims/site/names` / `POST /ims/addressing/plan {assign:false}` to check.
2. `PUT /ims/site` (save), `POST /ims/site/preview` (diff vs live files), then `POST /ims/deploy` with the same site body
   (creates DBs, writes configs, starts services, restores on failure; poll `GET /jobs/{id}`). Check `GET /ims/health`.
3. Packet core page: `PUT /packet-core/profile {"core":"open5gs","version":"2.8","volte":true,"vonr":true,"vowifi":true,"epdg":"vectorcore","acks":[<manual ids you confirmed>]}`.
   `GET /packet-core` returns the requirements sheet and the manual items to confirm (MME/AMF advertise IMS voice, RAN
   QCI 1 / 5QI 1, SIM keys match, UE VoLTE on with the ims APN). `acks` only after the owner confirms each.
4. Wi-Fi: `PUT /wifi {"qos":"cellular","epdg_probe":{"enabled":true,"address":"<ePDG /32>","resolver":"<core DNS /32>"}}`
   then `POST /wifi/deploy`. (`qos:"cellular"` suits VectorCore; keep `off` for osmo.)
5. DNS: EasyIMS BIND serves the IMS zone on its DNS /32; the core's BIND forwards the zone there (`ims.dns` in 6.1).
   EasyIMS resolves the core names from the core's BIND/`/etc/hosts` names it publishes. Check from the core:
   `dig @<core DNS /32> pcscf.ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org` answers.
6. `POST /packet-core/checks` -> `{status, items[]}`: expect `Ready` (see section 12).

## 10. Subscribers and SUCI keys

**SUCI keys first, on a fresh core** (the install makes keys id 1 and 2; the owner's SIMs are personalised against
specific keys; package sample keys are refused). `GET /core/suci` lists keys. To restore the owner's keys (read from the
owner's backup into a mode-700 temp dir; never print): for each key id: `POST /core/suci/keys/{id}/retire {"acknowledge":true}`,
`DELETE /core/suci/keys/{id}`, then `POST /core/suci/keys/import {"id":N,"scheme":1|2,"label":"..","private_key":"<PEM or hex>"}`
(scheme 1 = profile A curve25519, 2 = profile B secp256r1). Import refuses ids in use, and the last key the UDM loads
cannot be retired: order is retire+delete 1, import 1, retire+delete 2, import 2. Then preview + deploy (6.2) so the UDM
loads them. See `test/lab/vm124/suci-import.sh`. New installs without existing SIMs: `POST /core/suci/keys` generates keys.

**Core subscribers** (all test SIMs, source of truth = the owner's reference core; keys only on the core and the IMS HSS):
`POST /subscribers` (body: `imsi`, `k`, `opc` or `op`, `msisdn[]`, `slices[]` (required), sessions, `amf`, ...; get the
default session/slice shape from `GET /subscribers/session-defaults`), or bulk `POST /subscribers/import` from the owner's keyed dump. Subscribers with the ims APN need an `ims` session on the ims DNN. After APN changes
restart MME and AMF: `POST /core/restart-mobility {"reason":"..."}` (ask first if phones are attached).

**IMS subscribers: only those with an MSISDN.** `POST /subscribers` on EasyIMS: `{"imsi","msisdn","ki","opc"|"op","amf"?,"sqn"?,"enabled":true,"extra_msisdns":[],"iccid"?}`.
Keys go to the HSS only and are never returned. Check: `GET /subscribers/{imsi}` on both; no keys in responses you log.

## 11. ePDG (VoWiFi) - required, deployed with the stack

Components (both from the owner's forks, pinned):
- **ePDG**: `github.com/Easy5GCore/EasyCore-ePDG` (EasyCore's VectorCore ePDG fork; Go + BPF; main, `e9f5419` or later: the HA fixes). `make build`
  (needs `clang`, `llvm`, `libbpf-dev`) -> `bin/epdg`; config `epdg.yaml`; unit `systemd/vectorcore-epdg.service`.
- **AAA**: `vectorcore-aaa` (Erlang, `rebar3 compile && rebar3 escriptize`; lab commit `397507d`) with an `aaa.config`.
- The lab runs both as Docker containers with host networking (EasyIMS `test/lab/vowifi/epdg-vm/compose.yml`,
  Dockerfiles in `test/lab/vowifi/{epdg,aaa}`; private lab files), privileged for XFRM/TUN/BPF. A native install with
  the systemd unit is equivalent. osmo-epdg is a switchable alternative (lab only; one ePDG at a time, both need UDP 500/4500).

### 11.1 Dependencies
Core side must already hold: `ims.aaa_peers` (AAA identity + /32), `ims.epdg` (BIND answers the ePDG name),
`ims.sources` includes the ePDG and AAA /32s (firewall), and `dns.records` with any carrier name. The core's SMF/PGW-C
GTP-C /32 (S2b + S6b), UPF GTP-U /32 (S2b-U) and HSS Diameter /32 (SWx) are what the ePDG/AAA connect to
(lab: SMF .37, UPF .33, HSS .36 of the core range). The core's Diameter peers connect **to** the AAA (the AAA listens).

### 11.2 VM network (L3, primary; no appliance, so configure it yourself)
Same as the lab `vm/l3.sh` (EasyIMS `test/lab/vms/vm/l3.sh`, run as root on the VM):
`l3.sh <FRR-hostname> <transit-ip> "<ePDG /32> <AAA /32> [<osmo /32>]" --src <ePDG /32> --mtu 3000 --routes "<Wi-Fi CIDR>"`
which writes: networkd `10-svc0` dummy with the /32s; `20-ens19.network` (transit address, table 200 default via the
router, policy rules so traffic sourced from a /32 leaves on transit); `networkd.conf.d` keep-foreign; FRR OSPF area 0 on
the transit NIC (priority 0, `mtu-ignore` when `--mtu` is set) + `svc0` passive, import route-map accepting only /32s of the
service subnets (`set src` = `--src`). Key points:
- `--routes <Wi-Fi CIDR>` + `--src <ePDG /32>`: a route to the Wi-Fi network via the router with source = the ePDG /32.
  Without it the route to a phone is MGMT's default and the ePDG builds ESP SAs on the MGMT address: IKE works, no ESP matches.
- `--mtu 3000` + OSPF `mtu-ignore`: the VectorCore native XDP refuses larger MTUs on virtio-net (ePDG exits).
- Also on the VM: `net.ipv4.ip_forward=1`, `net.ipv4.conf.{all,default,<transit>}.rp_filter=0`.
- Never `systemctl reload frr`; `l3.sh` restarts FRR itself when its config changed.
Check: `vtysh -c 'show ip ospf neighbor'` Full to the router; `ip route get <phone-ip>` shows `src <ePDG /32>`.

### 11.3 Config values (epdg.yaml / aaa.config; PLMN-specific parts follow section 2)
- epdg.yaml: `epdg.name: epdg.epc.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org`, `realm: epc.mnc<MNC>.mcc<MCC>.3gppnetwork.org`;
  `ikev2.listen_addr: <ePDG /32>` with `cert_file/key_file/ca_file` (cert needs key usage digitalSignature; the lab uses
  a private CA, phones do not validate it for SWu EAP-AKA); `swm.local_addr: <ePDG /32>`, `peer_addr: <AAA /32>`,
  `peer_port: 3868`, `proto: tcp`, `origin_host: epdg.epc...`, `destination_realm: epc...`; `gtp.local_gtpc/local_gtpu: <ePDG /32>`,
  `pgw_gtpc: <core SMF /32>`, `mtu: 1400`; `pgw_discovery.dns_enabled: false`; `bpf.xdp_interface: <transit NIC>`,
  `xdp_attach_mode: native` (or `generic` if native fails); `apn.default: ims`; `pco.enabled/request_pcscf_v4/include_apco/request_dns_v4: true`;
  `api` enabled on `<ePDG /32>:8080` (read-only admin API, used in verification).
- aaa.config: `origin_host aaa.epc.mnc<MNC>.mcc<MCC>.3gppnetwork.org`, `origin_realm epc...`, `listen_ip <AAA /32>`, port 3868,
  `proto tcp`, `apps [swm,s6b,swx]`, `peers []` (passive: the ePDG, the core HSS and the core SMF connect to it),
  `eap_aka_prime_network_name wlan.mnc<MNC>.mcc<MCC>.3gppnetwork.org`.
- Core-side requirements for VoWiFi (Open5GS 2.7.7+ semantic, Globex5GS fork): HSS answers SWx for EAP-AKA only; the
  `ims` APN is IPv4-only; the lab SMF accepts an LTE->Wi-Fi handover when `ims` is the phone's only PDN (a patch in the
  EasyCore-gOpen5GS fork); the path ePDG<->UPF needs MTU >= 1536 (the lab's 3000 satisfies it).
- Wi-Fi network DHCP hands out DNS = the core's DNS /32, so phones resolve `epdg.epc.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org`
  (and carrier names like `wo.vzwwo.com`) to the ePDG /32.

### 11.4 Start and check
Native: `sudo systemctl enable --now vectorcore-epdg` (and run the AAA the same way). Docker (lab): compose with the pinned
images, host network, privileged. Check: listeners UDP 500/4500 on the ePDG /32 and TCP 3868 on the AAA /32
(`ss -lunp`, `ss -ltnp`); `curl http://<ePDG /32>:8080/api/v1/...` per the ePDG's `docs/API.md` (no sessions yet);
core `GET /core/status` -> `diameter` shows the AAA peers connected (S6b from the SMF, SWx from the HSS);
EasyIMS `GET /wifi` probe / Wi-Fi page ePDG check passes. If Diameter connected before OSPF converged it left from the MGMT
address: restart that NF (ask first).
L2 variant of the ePDG: section 13.4.

## 12. Verification checklist (do all; record real results)

| # | Call | Expected |
|---|---|---|
| 1 | Router: OSPF neighbors | 3 Full (core, EasyIMS, ePDG); /32s learned |
| 2 | Core `GET /network/routing/status` | OSPF neighbor Full; BGP neighbor Established (state), BFD up |
| 3 | EasyIMS `GET /network/routing/status` | OSPF Full; BGP Established, `accepted` = pools; routes to pools via BGP |
| 4 | Core `GET /core/status` | `deployed:true`, all NFs up, `diameter` peers (PCRF Rx from P-CSCF, SWx/S6b AAA) connected |
| 5 | Core `GET /core/ran` | `radios[]` has the eNB (S1) and gNB (NG) with the expected addresses; `ues[]` after attach with their DNN sessions and addresses from the right pools |
| 6 | EasyIMS `POST /packet-core/checks` | `status:"Ready"` (not "Ready, QoS degraded"); items: pools declared, routes to each pool, P-CSCF/media reachable, Rx to PCRF, N5 to PCF |
| 7 | EasyIMS `GET /packet-core/status` | radios/UEs/sessions from the core's metrics (needs `share_metrics`) |
| 8 | `GET /subscribers/{imsi}/registration` (EasyIMS), phone on VoLTE | `available:true`, `state` registered, contact present; `GET /ims/ue-access` counts lte/nr |
| 9 | Test call | Phone A -> phone B by MSISDN, two-way audio >10 s; `*998` echo test; EasyIMS call records/SIP trace show INVITE/200; on LTE the Rx AAR and a dedicated bearer (QCI 1); on NR N5 rows |
| 10 | **VoWiFi IKE/ESP**: phone on Wi-Fi with Wi-Fi calling on | ePDG log/API shows IKE_SA + CHILD_SA established (EAP-AKA), XFRM SAs on the ePDG /32 (`ip xfrm state`), counters on ESP both directions |
| 11 | **ims PDN through the ePDG** | core SMF shows an S2b session for APN `ims`; the phone gets an address from the ims pool (`GET /core/ran/ues/{imsi}` or `GET /core/ue-lookup`); P-CSCF address delivered in APCO |
| 12 | **IMS registration over Wi-Fi** | EasyIMS `GET /ims/ue-access`: the UE counted under `wifi` and `wrong_apn` empty; registration `200 OK` in SIP trace; a Wi-Fi call recorded as Wi-Fi in call records |
| 13 | DNS | from a Wi-Fi client or the core: `dig @<core DNS /32> epdg.epc.mnc<MNC>.mcc<MCC>.pub.3gppnetwork.org` = ePDG /32; the IMS zone resolves through the core |

If the owner has no radio/phone available, say which rows (5, 8-12) were not tested.

## 13. L2 alternative (use only when the site cannot route /32s)

Differences, derived from `internal/core` (model/validate/render and the L2 golden cases). **[UNVERIFIED]: L2 has not been
run on the lab since the L3 rebuild; the L3 path is the verified one.**

### 13.1 Core plan
`network.mode:"l2"`, `network.l2` = RAN-facing bindings on host NICs (CIDR, one per interface):
`s1mme` (4G S1AP), `s1u` (4G GTP-U), `n2` (5G NGAP), `n3` (5G GTP-U) as `{"interface":"ens18","address":"192.0.2.10/24"}`;
unused ones are cleared by core type. With 4G+5G, N3 cannot share S1-U's address (both GTP-U on UDP 2152). Every NF
otherwise listens on host-local 127.0.0.x. `l2.ims_facing` = one host address (may be the MGMT address) on which the PCRF
Rx (TCP/SCTP 3868), the SCP SBI (N5, 7777) and BIND DNS (53) also listen, firewalled to `ims.sources` only. Omit `network.l3`.
No OSPF; no dummies. BGP is still possible (`bgp`, `ims.bgp`) with a directly connected neighbor (`multihop:0`), or use
static UE pool routes on EasyIMS (`source:"static"`, gateway = the `ims_facing` address). Deploy as 6.2.

### 13.2 EasyIMS
Addressing: `POST /ims/addressing/plan {"site":..,"mode":"l2","interface":"<nic>","assign":false,"probe":true}` suggests
service addresses on one interface subnet and probes ARP; apply them as explicit addresses on the NIC through the network model flow (`GET /network`, edit, preview, apply, confirm; 6.4). No dynamic routing needed: UE pool routes `source:"static"` via the core's `ims_facing` address. Site/packet-core
steps as section 9 using the `ims_facing` address for Rx/N5/DNS.

### 13.3 DNS
Same: `ims.dns` forwards the IMS zone to EasyIMS; point the radios/UEs' DNS and the ePDG name records at the core's reachable
DNS (the `ims_facing` address).

### 13.4 ePDG in L2 **[UNVERIFIED / gap]**
The ePDG host sits on the same L2 segment (addresses on its NICs, no OSPF/FRR, Wi-Fi route via the segment router with
`src` = the ePDG address). In L2 the core plan only exposes the PCRF, SCP and BIND on `ims_facing`; the **SMF GTP-C (S2b/S6b),
UPF GTP-U (S2b-U) and HSS Diameter (SWx) are host-local**, so an off-host ePDG/AAA cannot reach them from the plan alone
(`HANDOVER.md` backlog: "Wi-Fi access (ePDG) core side"). Do not claim VoWiFi works in L2 until the owner provides the core-side
change; tell the owner. L3 is required for the ePDG as built.

## 14. Worked example: the reference lab ("pvedev", Proxmox)

| Item | Value |
|---|---|
| Proxmox host | pvedev 172.16.0.49; MGMT 172.16.0.0/24 gw .1; transit VLAN 253 on vmbr0, MTU 9000, 192.168.253.0/24 |
| Site router | Nexus pair: .1 (DR, router id 172.16.1.1), .2 (BDR); OSPF area 0.0.0.0 on VLAN 253, broadcast, no auth, hello 10 / dead 40 |
| VM 124 core (EasyOpen5GS) | MGMT 172.16.0.229, transit 192.168.253.229 (ens19), NF /32s 10.0.51.30-46 (+ BGP loopback .47), DNS .39 |
| VM 125 EasyIMS | MGMT 172.16.0.220, transit 192.168.253.220, 10.0.50.30-35 (P-CSCF .30, media .31, DNS .32, Ut .33, Rx/N5 .34, PSTN media .35), BGP loopback .36 |
| VM 126 ePDG | MGMT 172.16.0.223, transit 192.168.253.223 (MTU 3000, mtu-ignore), ePDG .30, AAA .31, osmo .32 (10.0.52.x) |
| PLMN / TAC / slices | 001/01, TAC 1, SST 1 SD 19cde1 and SST 1 |
| UE pools | internet 10.45.0.0/24 (NAT), ims 10.46.0.0/24, xcap 10.47.0.0/24 (ut); never in OSPF |
| BGP | core AS 65030 (10.0.51.47) <-> EasyIMS AS 65010 (10.0.50.36), multihop 2, BFD, update_source = own loopback; core announces the 3 pools, accepts nothing; EasyIMS neighbor import `ue-pools`, pool routes "learned, static fallback" via 192.168.253.229 |
| Radios | eNB 10.0.2.47 -> MME 10.0.51.30 (S1-U .31); gNB 10.0.2.48 -> AMF 10.0.51.32 (N3 .33) |
| Wi-Fi | clients 172.16.4.0/24, DNS 10.0.51.39; ePDG route 172.16.4.0/24 via 192.168.253.1 src 10.0.52.30 |
| ePDG peers | AAA aaa.epc.mnc001.mcc001.3gppnetwork.org 10.0.52.31:3868; osmo AAA aaa-osmo... 10.0.52.32:3868; names `wo.vzwwo.com` and `epdg.epc.mnc001.mcc001.pub.3gppnetwork.org` -> 10.0.52.30 on the core's BIND (10.0.51.39); IMS zone forwarded to 10.0.50.32 |
| Core -> IMS | pcscf 10.0.50.30, Rx 10.0.50.34:3871, N5 via SCP 10.0.51.35, SMSC `sip:smsc.ims.mnc001.mcc001.3gppnetwork.org:7090;transport=tcp` |
| Login / secrets | owner holds them; GUIs admin/admin on the lab only; tokens and VM password in gitignored `*.local.txt` |

Lab automation that follows this runbook: `EasyOpen5GS/test/lab/vm124/{site-20261217.py,deploy-site.sh,suci-import.sh}`,
`EasyIMS/test/lab/vms/{pve-create.sh,build.sh,vm/l3.sh}`, `EasyIMS/test/lab/vowifi/epdg-vm.sh` (private lab files, not in the public repos).

## 15. Common failures and recovery

| Symptom | Cause / fix |
|---|---|
| Preview error `update_source ... is not an address of this host` | The BGP loopback is not on the host yet. Create `dummy-bgp` + OSPF advert first (6.3), or deploy without `ims.bgp`, then add it |
| Multihop neighbor rejected: needs an update source | Set `update_source` to the local loopback (multihop 2-255 requires it) |
| BGP stays Active/Connect | The loopbacks are not in OSPF on both sides, or an OSPF import filter drops them, or update_source mismatch. Check `show ip route <peer loopback>` on both; fix OSPF first, then BGP comes up by itself |
| Deploy job fails at the network step / reverted | The network transaction was not confirmed within its window (job waits 180 s). Poll `/network/transactions`, confirm quickly (6.2); re-run the deploy |
| `409 core.stale` on deploy | Plan changed since the preview: re-preview and use the new `expect` |
| SUCI import refuses | Key id in use; follow retire+delete then import order (section 10); the last loaded key cannot be retired |
| OSPF stuck ExStart | MTU mismatch with the router; set the VLAN MTU equal or enable `mtu_ignore` on the host (ePDG) |
| Routes in `vtysh` missing in kernel | After network changes compare `vtysh -c 'show ip route ospf'` with `ip route show proto ospf`; an FRR **restart** (never reload) restores, ask first if phones are attached |
| S6b/SWx peer connected from MGMT address | Connected before OSPF converged; restart that NF (ask first) |
| Wi-Fi: IKE works, no ESP | Missing Wi-Fi route/src (11.2) |
| ePDG exits at start with "create link: invalid argument" | Transit MTU too high for native XDP on virtio-net: use 3000 or `xdp_attach_mode: generic` |
| S2b Create Session rejected cause 126 | SMF refuses LTE->Wi-Fi handover when `ims` is the only PDN: use the patched core or give phones a second APN |
| Phone registers over Wi-Fi but `wrong_apn` listed | ePDG put it on a different APN/pool; ensure `apn.default: ims` and that the pool is declared on EasyIMS |
| Phones keep old APN after subscriber change | Restart MME/AMF via `POST /core/restart-mobility` (ask first) |
