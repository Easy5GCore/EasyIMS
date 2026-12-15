# L3 dynamic routing (OSPF and BGP): implementation plan

> **Owner decisions, 2026-12-11.**
> - **Import:** accept every learned route. The always-on guard still rejects routes that cover management sources, connected subnets or our own prefixes, and max-prefix still applies. This replaces the default-plus-UE-pools preset proposed below.
> - **Forwarding:** host-only routing with IP forwarding off. UE pools are learned and never advertised.
> - **Management link:** it may be the transit link, with a warning in the wizard.
> - **Lab:** reuse 172.16.0.0/24 (two reserved IPs, OSPF area 0.0.0.51, HMAC authentication).
> - **Defaults kept:** FRR from the Ubuntu 26.04 archive; IPv6 in phase R3.

- **Status:** Accepted (owner answers to §14, 2026-12-11). R0–R3 and the R4 tooling built 2026-12-12; §11.2 and most of §11.3 passed live on the dev VM the same day (§15 lists what is still unverified). The import reject list and "never learn the UE pools" (§4.3) were added on 2026-12-13.
- **Date:** 2026-12-11
- **Decision:** [ADR-0023](../decisions/0023-dynamic-routing-frr.md)
- **Research** (local notes, not published): `15-l3-routing-ospf-bgp.md`
- **Builds on:**
  - [ADR-0010](../decisions/0010-network-backend-networkd.md): networkd and the transaction engine;
  - [ADR-0011](../decisions/0011-loopback-first-bindings.md): bindings and exposure classes;
  - [ADR-0014](../decisions/0014-configuration-engine.md): GUI and Advanced mode;
  - [ADR-0015](../decisions/0015-secrets-and-encryption.md): secrets;
  - [ADR-0016](../decisions/0016-firewall-nftables.md): firewall;
  - [ADR-0019](../decisions/0019-observability.md): Prometheus and Grafana.

The owner's brief: "New module for the networking tab. Full L3 routing. OSPF and BGP … dead simple to set up. Pretty much create a L3 transit interface, set the OSPF/BGP parameters, and choose the networks to advertise."

Feature status: every item below is labelled **"built, unverified"** until phase R4 (the lab) passes, as the roadmap's ground rules require.

## 1. The flow in one paragraph

The operator opens **Network → Dynamic routing → Set up routing** and works through four steps:
1. **Transit link:** pick a NIC or bond, or create a VLAN on one, and give it an address/prefix and MTU.
2. **Protocols:** OSPF, BGP or both, with their few required fields pre-filled.
3. **Advertise:** tick networks from a list of known EasyIMS networks.
4. **Learn:** pick an import preset.

The **review** step shows, in plain words and as diffs:
- the networkd, nftables and frr.conf changes, with secrets masked;
- FRR's computed delta, with any line that resets a session called out.

**Apply** starts an ordinary network transaction. Its pending dialog shows neighbors coming up live. The operator presses **Keep**, or the change rolls back by itself.

## 2. Phases

| Phase | Scope | Effort | Exit |
|---|---|---|---|
| **R0: Groundwork** | <ul><li>Installer: `frr`, `frr-pythontools`, `prometheus-frr-exporter`, then `systemctl disable --now frr`. On 24.04, FRR's `frr-10.5` stream mirrored into the aptly repo.</li><li>Agent allow-lists: `/etc/frr/`, `/etc/default/prometheus-frr-exporter`, units `frr`, `prometheus-frr-exporter`.</li><li>networkd drop-in: add `ManageForeignNextHops=no`.</li><li>`easyims-net-guard.service`: `Before=frr.service`.</li><li>Logs catalog: "Routing" function → `frr.service`.</li><li>Agent RPC skeletons: `routing/check`, `routing/query`.</li></ul> | 0.5–1 wk | Packages present and FRR stopped on a fresh install; agent can run the allow-listed queries |
| **R1: Configure and apply (IPv4)** | <ul><li>`Routing` model, normalisation and validation (§5).</li><li>Canonical FRR renderer (§4) with golden fixtures.</li><li>Firewall rules (§4.4).</li><li>Secrets, versioned per transaction.</li><li>FRR as the third backend in the transaction: snapshot, apply, re-check, rollback, boot guard.</li><li>Preview with FRR delta and disruptive-line classification.</li><li>Lock-out risks (§6.2); routing applies recorded as jobs.</li><li>API (§7).</li><li>UI: wizard, Dynamic routing tab, neighbors table, edit dialogs, live neighbor panel in the pending dialog (§9).</li></ul> | 3–4 wk | An OSPF + BGP setup can be created, edited, confirmed, reverted and disabled from the GUI; every input has a control |
| **R2: Visibility and operations** | <ul><li>Route views per neighbor: advertised, received (with filtered marker), accepted. OSPF routes; RIB "why is / isn't this used".</li><li>Neighbor events, Prometheus scrape job and Grafana "Routing" dashboard.</li><li>Drift detection and "capture into Advanced".</li><li>Advanced FRR snippet (Monaco, `config.advanced`).</li><li>UE pool card: route source static / learned / floating.</li><li>Soft refresh per BGP neighbor; `easyimsctl routing disable` recovery command.</li></ul> | 2 wk | Operators can answer "is it up, what am I sending, what am I getting, is it used" without a shell |
| **R3: IPv6** | <ul><li>ospf6d (OSPFv3, key-chain auth, link-local neighbors).</li><li>MP-BGP `address-family ipv6 unicast` with v6 export, import and guard lists.</li><li>IPv6 firewall rules (next header 89 from `fe80::/10`, TCP 179, BFD).</li><li>Exporter `bgp6` collector; v6 in the wizard.</li></ul> | 1.5–2 wk | Dual-stack setup works through the same flow |
| **R4: Verify** | <ul><li>CI golden test in FRR containers.</li><li>VM integration tests for the transaction engine with FRR.</li><li>The lab plan in §11.3.</li><li>Playwright flow for the wizard.</li><li>Flip labels to "verified" with linked evidence.</li></ul> | 1–1.5 wk | All lab cases pass; evidence filed |

**Total:** about 8–10.5 engineer-weeks. R0–R1 can start now; they touch only the network module, the agent and the installer, not the IMS adapters. The CI golden test (§11.1) is a native-validator-style build step, so it runs from R1 on, not only in R4: a non-canonical renderer would reset BGP sessions on every apply.

## 3. Data model

Routing is part of the network model (`internal/network/model.go`), so the existing draft, preview, apply, confirm and history flow covers it. The model is stored as JSON in `app_settings` like the rest of the network model, so no new table is needed. Secrets are not stored in the model.

```go
// Model gains one optional block. nil: EasyIMS runs no routing daemon (FRR disabled).
Routing *Routing `json:"routing,omitempty"`

type Routing struct {
    RouterID  string       // IPv4 dotted quad; "" = auto (first advertised /32, else first transit address), resolved in preview
    Transits  []Transit    // links that speak a routing protocol
    OSPF      *OSPF        // nil = OSPF off (ospfd disabled)
    BGP       *BGP         // nil = BGP off (bgpd disabled)
    BFD       BFDProfile   // used by any neighbor or link with BFD on (bfdd enabled only then)
    Advertise []Advertised // what this host announces
    Import    ImportPolicy // what this host accepts
    Advanced  string       // raw FRR lines appended last; needs config.advanced; validated like the rest
}

type Transit struct {
    Interface string    // name of a model interface: ethernet, bond or vlan (created in the same change if new)
    OSPF      *OSPFLink // nil = no OSPF on this link (BGP-only transit)
}

type OSPFLink struct {
    Area      string // "0.0.0.0" or "0"; default 0.0.0.0
    Network   string // "point-to-point" (default when one router is expected) | "broadcast"
    Cost      int    // 0 = FRR default
    Hello     int    // 0 = 10 s
    Dead      int    // 0 = 40 s
    Auth      string // none | md5 | hmac-sha-1 | hmac-sha-256 (wizard default) | hmac-sha-384 | hmac-sha-512
    KeyID     int    // 1-255
    KeySet    bool   // read-only: a key exists in the secret store
    BFD       bool
    MTUIgnore bool   // advanced
}

type OSPF struct {
    GracefulRestart bool // restarting-side GR (helper is FRR's default)
    LogAdjacency    bool // default true (log-adjacency-changes)
    // max-metric router-lsa administrative is always rendered: this host is never a transit path.
}

type BGP struct {
    ASN             uint32     // 1-4294967295, not 23456
    GracefulRestart string     // "helper" (default) | "restart" | "disable"
    Neighbors       []Neighbor
}

type Neighbor struct {
    Address        string // peer IPv4 (IPv6 in R3)
    RemoteASN      uint32 // equal to ASN = iBGP
    Description    string
    PasswordSet    bool   // read-only: a TCP-MD5 password exists in the secret store
    Keepalive      int    // 0 = FRR default (60); wizard proposes 30
    Hold           int    // 0 = FRR default (180); wizard proposes 90
    BFD            bool
    BFDStrict      bool   // keep BGP down until BFD is up
    Multihop       int    // 0 = directly connected; 2-255 = ebgp-multihop TTL
    UpdateSource   string // local address; required when Multihop > 0
    MaxPrefix      int    // default 1000; counts all received routes (force)
    MaxPrefixMode  string // "restart" (default) | "warning-only"
    MaxPrefixRetry int    // minutes before retrying after a trip; default 15
    Shutdown       bool   // keep the config, drop the session
}

type BFDProfile struct{ Multiplier, RxMs, TxMs int } // default 3 / 300 / 300

type Advertised struct {
    Prefix      string   // CIDR
    Kind        string   // "service-address" (an address on an interface, usually a /32 on a dummy) | "interface-subnet" | "custom"
    Interface   string   // for service-address and interface-subnet
    Via         []string // "ospf", "bgp"
    Anchor      bool     // custom only: add a discard route (staticd blackhole) so the prefix exists in the RIB
    Description string
}

type ImportPolicy struct {
    Preset              string   // "default-and-ue-pools" (default) | "default-only" | "ue-pools" | "none" | "all" | "custom"
    Accept              []string // custom: CIDR, optional "le N"
    PreferLearnedDefault bool    // render the static default gateway as a floating route (distance 250) so a learned default wins
}
```

**Secrets.**
- `ApplyRequest` gains a write-only `Secrets map[string]string`, keyed `bgp:<address>` or `ospf:<interface>`. Values never come back from the API.
- They are stored in `secretstore` as `network.routing.bgp.<address>` and `network.routing.ospf.<interface>`, versioned per transaction: the previous value is kept until commit and restored on rollback.
- The renderer emits `«secret:…»` placeholders. The API substitutes them only in the payload it sends to the agent.
- Previews, revisions, audit records and job logs show placeholders. The agent redacts them from its own logs.

**UE pool routes** (`Route.Purpose == "ue_pool"`, R2) gain `Source`:
- `static` (today);
- `learned`: no static route; the import preset accepts the pool;
- `learned-with-fallback`: the static route is rendered with `Metric=4194304000`, which zebra reads as distance 250, so a learned route wins while it exists.

The UI shows which one is in use.

## 4. Rendering

### 4.1 Files

| File | Owner | Content |
|---|---|---|
| `/etc/frr/frr.conf` | EasyIMS, whole file | Canonical render (§4.2). Mode 0640 root:frr |
| `/etc/frr/daemons` | EasyIMS, whole file | Package defaults, plus `bgpd`, `ospfd` and `bfdd` (`ospf6d` in R3) set to yes only when used. VTY binds stay `-A 127.0.0.1` / `-A ::1` |
| `/etc/frr/vtysh.conf` | package | `service integrated-vtysh-config` (left as shipped; checked) |
| `/etc/default/prometheus-frr-exporter` | EasyIMS | `ARGS="--web.listen-address=127.0.0.1:<port> --collector.bgp.peer-descriptions"`, plus `--collector.bgp6` in R3. The port comes from the IMS site's `Metrics.Ports` |
| `/etc/systemd/network/05-easyims-<transit>.*` | existing renderer | The transit VLAN, address and MTU. Nothing routing-specific |
| `/etc/systemd/networkd.conf.d/50-easyims.conf` | existing renderer | Adds `ManageForeignNextHops=no` (R0) |
| `/etc/easyims/firewall.nft` | existing renderer | Plus the routing rules (§4.4) |
| `prometheus.yml` | IMS observability renderer | Plus job `frr` → `127.0.0.1:<port>` when routing is on |

### 4.2 Canonical frr.conf

**Rules.** The golden test in §11.1 enforces them:
- `frr defaults traditional`;
- no `hostname`;
- no line whose value equals the default: hello 10, dead 40, `ebgp-requires-policy` (on in traditional), GR grace-period 120;
- `neighbor X bfd` always paired with `neighbor X bfd profile easyims`;
- `exit` / `exit-address-family` markers;
- stable ordering, with contexts in `show running-config` order.

An abridged example for one transit, OSPF and BGP, and one advertised /32 (secrets as placeholders):

```
frr defaults traditional
log syslog informational
service integrated-vtysh-config
!
ip prefix-list EASYIMS-EXPORT-V4 seq 10 permit 10.250.0.1/32
ip prefix-list EASYIMS-IMPORT-V4 seq 10 permit 0.0.0.0/0
ip prefix-list EASYIMS-IMPORT-V4 seq 20 permit 10.45.0.0/16 le 32
ip prefix-list EASYIMS-GUARD-V4 seq 10 permit 172.16.0.0/24 le 32
ip prefix-list EASYIMS-GUARD-V4 seq 11 permit 172.16.0.0/23
!   (… covering supernets of each guarded prefix, own advertised prefixes, connected subnets, 127/8, 169.254/16, 224/4, 0/8)
!
route-map EASYIMS-OUT permit 10
 match ip address prefix-list EASYIMS-EXPORT-V4
exit
route-map EASYIMS-OUT deny 100
exit
route-map EASYIMS-IN deny 5
 match ip address prefix-list EASYIMS-GUARD-V4
exit
!   (route-map EASYIMS-IN deny 7 / match … EASYIMS-REJECT-V4, only when a reject list is set: §4.3)
route-map EASYIMS-IN permit 10
 match ip address prefix-list EASYIMS-IMPORT-V4
exit
route-map EASYIMS-IN deny 100
exit
!
ip protocol ospf route-map EASYIMS-IN
!
key chain EASYIMS-OSPF-vlan100
 key 1
  key-string «secret:network.routing.ospf.vlan100»
  cryptographic-algorithm hmac-sha-256
 exit
exit
!
interface vlan100
 ip ospf area 0.0.0.0
 ip ospf network point-to-point
 ip ospf authentication key-chain EASYIMS-OSPF-vlan100
exit
!
interface ims0
 ip ospf area 0.0.0.0 10.250.0.1
 ip ospf passive 10.250.0.1
exit
!
router ospf
 ospf router-id 10.250.0.1
 log-adjacency-changes
 max-metric router-lsa administrative
exit
!
router bgp 65010
 bgp router-id 10.250.0.1
 no bgp default ipv4-unicast
 neighbor 10.0.100.1 remote-as 65001
 neighbor 10.0.100.1 description core-router-a
 neighbor 10.0.100.1 password «secret:network.routing.bgp.10.0.100.1»
 neighbor 10.0.100.1 timers 30 90
 neighbor 10.0.100.1 bfd
 neighbor 10.0.100.1 bfd profile easyims
 !
 address-family ipv4 unicast
  network 10.250.0.1/32
  neighbor 10.0.100.1 activate
  neighbor 10.0.100.1 soft-reconfiguration inbound
  neighbor 10.0.100.1 maximum-prefix 1000 restart 15 force
  neighbor 10.0.100.1 route-map EASYIMS-IN in
  neighbor 10.0.100.1 route-map EASYIMS-OUT out
 exit-address-family
exit
!
bfd
 profile easyims
 exit
exit
```

The BFD profile above uses FRR's default timers (3 × 300 ms), so no interval lines appear. Interval lines appear only when they differ from FRR's defaults. The golden test settles the exact canonical form for each FRR version, including whether the area is written as `0` or `0.0.0.0`: the renderer keeps whichever form the operator entered.

**How each kind of advertised network is rendered:**

| Kind | OSPF | BGP |
|---|---|---|
| service-address (an address on any interface, typically a /32 on a dummy such as `ims0`) | `ip ospf area A ADDR` + `ip ospf passive ADDR` on that interface: an intra-area stub link, no Type-5 | `network P` (connected, so it is in the RIB) + an export prefix-list entry |
| interface-subnet (the connected subnet of a non-transit interface, such as an IMS access VLAN) | Same, with the interface address; the stub carries the subnet | `network P` + a prefix-list entry |
| custom (an aggregate or anything not connected) | staticd `ip route P blackhole` when Anchor is set, plus `redistribute static route-map EASYIMS-OSPF-EXPORT` (a Type-5 E2 LSA) | Anchor as above, plus `network P` + a prefix-list entry |

Never rendered: `redistribute connected` or `redistribute kernel` without a route-map, and `interface … ip address`.

### 4.3 Import presets → prefix-list `EASYIMS-IMPORT-V4`

| Preset | Entries |
|---|---|
| default-and-ue-pools (default) | `0.0.0.0/0`, and each UE pool from the UE pool routing card and the firewall `ue_pools` set as `P le 32` |
| default-only | `0.0.0.0/0` |
| ue-pools | the UE pools only |
| none | empty, so the final deny rejects everything |
| all | `0.0.0.0/0 le 32` (warning in review; max-prefix still applies) |
| custom | the operator's list |

The **guard** (`EASYIMS-GUARD-V4`, route-map sequence 5) is always rendered and can't be edited. It denies any prefix other than `0.0.0.0/0` that is inside or covers:
- the firewall `mgmt` sources, and the admin's address at apply time;
- every connected subnet and every prefix this host advertises;
- 127/8, 169.254/16, 224/4 and 0/8.

Covering supernets are generated as exact entries.

The **reject list** (`EASYIMS-REJECT-V4` / `-V6`, route-map sequence 7, between the guard and the import list) is optional. A route it matches is never accepted, whatever the preset. It is made from:
- `import.reject`: the operator's entries, written like the custom list (`CIDR [ge N] [le N]`; `10.46.0.0/24 le 32` is the prefix and everything inside it);
- `import.reject_ue_pools` ("Never learn the UE pools"): every UE pool as `P le 32`.

Use it when another router announces the UE pool subnets (for example a packet core that runs OSPF and redistributes its tunnels): with the preset "everything", this host would otherwise learn the pools from that router instead of using its own static routes to them. The prefix-list is left out when the list is empty.

Validation:
- each entry parses like a custom entry;
- "Never learn the UE pools" needs at least one declared UE pool, and can't be combined with the presets that accept them (`default-and-ue-pools`, `ue-pools`);
- a UE pool route with source `learned` or `learned-with-fallback` must still be accepted, so it can't be rejected;
- "Prefer a learned default" needs a default the reject list doesn't stop.

The neighbor route view names the reject list when it is why a received route was filtered.

*Update 2026-12-15:* a BGP neighbor can have its own import policy (its own lists and route-map `EASYIMS-IN-<address>`, behind the same guard), so a learned UE pool now needs only one policy that accepts it, the host's (OSPF) or a neighbor's own; the host can keep "Never learn the UE pools" on while the packet core's BGP session carries the pools.

### 4.4 Firewall additions (`RenderFirewall`)

Added to `table inet easyims`, chain `input`, after the service rules:

```
set bgp_peers_v4 { type ipv4_addr; elements = { 10.0.100.1 } }
iifname "vlan100" ip saddr 10.0.100.0/30 meta l4proto 89 accept comment "OSPF on vlan100"
ip saddr @bgp_peers_v4 tcp dport 179 accept comment "BGP from configured neighbors"
ip saddr @bgp_peers_v4 udp dport { 3784, 3785 } accept comment "BFD single-hop"
ip saddr @bgp_peers_v4 udp dport 4784 accept comment "BFD multihop"   (only for multihop neighbors)
```

- **Scoped mode** adds `tcp dport 179 drop`, `meta l4proto 89 drop` and the BFD port drops for everyone else.
- **Firewall off:** the review warns that 179 and 89 are open to all.
- If an ADR-0011 anti-leak drop exists for internal addresses, advertised addresses are excluded from it, and the bindings page shows their class as "private (routed)".
- In R3, the v6 equivalents: `ip6 saddr fe80::/10 meta l4proto 89` on the transit interface, and `bgp_peers_v6`.

## 5. Validation (`Model.Validate` and routing risks)

**Problems** block apply:
- **Router ID:** a valid IPv4 address, not 0.0.0.0, not multicast or loopback.
- **ASN:** 1–4294967295, and not 23456 (AS_TRANS). A remote ASN is required. Documentation ASNs (64496–64511, 65536–65551) give a warning.
- **Transit interfaces:**
  - must exist in the model and be enabled;
  - must be ethernet, bond or vlan, not a bond member or bridge port, and not a reserved name;
  - must have a static IPv4 address (DHCP is not allowed on a transit link);
  - MTU must be at most the parent's.
- **Neighbor address:**
  - valid, unique, not one of this host's addresses, not in 127/8;
  - with `Multihop == 0`, it must lie on a transit interface's connected subnet; otherwise the error is "set multihop and an update-source";
  - `UpdateSource` must be an address in the model.
- **Timers:**
  - BGP hold must be 0 or ≥ 3, and keepalive ≤ hold/3;
  - OSPF hello 1–65535, dead > hello (warn when dead isn't 4× hello), cost 1–65535.
- **Secrets:**
  - BGP password ≤ 80 bytes (`TCP_MD5SIG_MAXKEYLEN`);
  - OSPF MD5 key ≤ 16 characters; key ID 1–255;
  - a key must exist whenever auth isn't `none`.
- **Advertised networks:**
  - the prefix must be valid and the host bits zero;
  - host-local (127/8, `::1`) is rejected;
  - service-address and interface-subnet entries must exist in the model on the named interface;
  - OSPF advertisement of a custom prefix requires `Anchor`;
  - no duplicates.
- **Import:** custom entries must be valid (`le` ≥ prefix length, ≤ 32).
- **FRR itself:** the staged frr.conf (with the Advanced snippet) must pass `vtysh -C`; the agent's output is shown with line numbers.
- **Advanced snippet must not contain:**
  - `ip address`, `shutdown` or `link-detect` under an interface (networkd owns links);
  - `router bgp` with a different ASN, or `network … area` (mixing is unsupported in FRR);
  - `ip forwarding`;
  - `hostname`.

**Warnings** must be acknowledged:
- **Management on a transit:** the transit interface carries the admin's current address or the management sources' path. The suggestion: use a dedicated transit VLAN.
- **Internal address advertised:** advertising an `ims0` internal-class address. It becomes routed and its exposure changes.
- **Covering the admin:** a custom advertised prefix with Anchor covers the admin's client address.
- **Learned default:**
  - when the import accepts a default and a static default gateway exists: "static stays in use, the learned default is used only if that link goes down";
  - when `PreferLearnedDefault` is set: "your browser is reached through the default route; if the learned path can't reach you, the change reverts".
- **Preset `all`**, or a max-prefix above 10,000.
- **Firewall mode off.**
- **iBGP:** neighbors that share the local ASN. Next-hop and full-mesh caveats apply.
- **Disruptive delta lines** (§6.1), listed per neighbor or link.
- **Running config differs** from `frr.conf` (drift, §6.4): applying discards those changes.

## 6. Apply flow

### 6.1 Sequence (one network transaction)

1. **Preview** (`POST /network/preview`, no side effects).
   1. The API normalises and validates the model and renders networkd, nftables, frr.conf (with placeholders) and daemons.
   2. The agent runs `routing/check` on the staged files, with secrets substituted in memory:
      - `vtysh -C -f <stage>/frr.conf` gives syntax issues with line numbers;
      - if FRR is running, `frr-reload.py --test --stdout <stage>/frr.conf` gives the delta.
   3. The API classifies the delta lines:

      | Class | Lines |
      |---|---|
      | Hitless (lab-verified) | prefix-list, `network`, route-map, max-prefix, description, keepalive/hold, `bfd profile` |
      | Resets a BGP session (lab-verified) | `password`, `no neighbor X bfd` |
      | Resets a BGP session (expected) | `remote-as`, `update-source`, `ebgp-multihop`/`ttl-security`, (de)activate, neighbor removal, local ASN, `bgp router-id`, `ebgp-requires-policy` |
      | Drops an OSPF adjacency until both ends match | area, network type, authentication, key, hello/dead |
      | Needs `clear ip ospf process` | `ospf router-id` (expected) |

      The review shows each class in its own colour.
2. **Apply** (`POST /network/apply`, with `acknowledge` when there are warnings). The agent transaction, in order:
   1. Snapshot: networkd files, the nft ruleset, `/etc/frr/{frr.conf,daemons}`, the exporter defaults, and whether `frr.service` is enabled and active.
   2. Arm the rollback timer and the pending marker (unchanged).
   3. Apply networkd (the transit VLAN and addresses) and wait for links.
   4. Apply nftables.
   5. Apply FRR:

      | Situation | Action |
      |---|---|
      | Routing newly on | write files, `systemctl enable --now frr` |
      | Daemon set changed | write files, `systemctl reload frr` (restarts watchfrr only, starts or stops daemons, runs frr-reload) |
      | Otherwise | write `frr.conf`, `frr-reload.py --reload` |
      | Routing turned off | `systemctl disable --now frr`, restore package-default files. zebra flushes its routes on stop |

   6. Exporter: enable or restart `prometheus-frr-exporter` when routing is on, and stop it when off.
   7. Re-check: `frr-reload.py --test` must now be empty.
      - A non-empty residual **caused by EasyIMS's own lines** is a renderer bug. Roll back immediately and show the residual.
      - A residual **only in the Advanced snippet** becomes a warning on the pending transaction.
   8. Scan `journalctl -u frr` since the transaction started for daemon errors, and attach them.
3. **Pending:** the existing PendingTx dialog gains a **live routing panel** (polls `/network/routing/status` every 2 s):
   - OSPF neighbors on each transit and their state;
   - BGP neighbors with their state, received/accepted/sent counts and last-reset reason;
   - "route to your browser: via …".

   The admin presses **Keep** (confirm over a fresh connection, as today) or **Revert**.
4. **Commit or roll back:**
   - **Commit** promotes the secret versions, stores the model, and records the hash of the frr.conf it rendered (the drift baseline).
   - **Rollback:**
     1. restore networkd, nft and FRR files;
     2. run the same FRR action in reverse (reload, or disable);
     3. restore the secret versions.

     The boot guard (`easyims-net-guard.service`, now `Before=frr.service`) restores the files if the host reboots inside the window.
5. **Job log:** the transaction runs inside a `jobs` job of kind `network.apply`, with these steps:
   - validate (native checks with output);
   - FRR delta;
   - apply networkd, apply nftables, apply FRR;
   - re-check;
   - awaiting confirmation;
   - commit or rollback.

   While the job is pending, neighbor state changes are appended to its log, for example "BGP 10.0.100.1 Established 4.2 s after apply". `Tx` gains `job_id`.

### 6.2 Lock-out rails

- The confirm/rollback window covers every routing change, including routing-only changes.
- **The guard:** a learned route can never be more specific than, or cover, the path to a management source or the admin's address (§4.3). This blocks the hijack the lab demonstrated: an OSPF E2 for 172.16.0.0/25 was installed within 7 s without the filter, and never with it.
- **Static stays authoritative:** a learned default never displaces a static default gateway unless `PreferLearnedDefault` is set, and that setting raises a warning.
- **FRR failure is survivable:** if FRR crashes or is stopped, zebra flushes its routes and the networkd static paths (management included) remain.
- **Recovery:**
  - `easyimsctl network rollback --last` restores the FRR files too;
  - new: `easyimsctl routing disable` stops and disables FRR and removes the routing firewall rules through a committed transaction with no confirm.

### 6.3 Not a transit router

- IP forwarding stays off (no forward chain, ADR-0016).
- `max-metric router-lsa administrative` keeps OSPF neighbors from computing transit paths through the host, while its stub prefixes stay reachable.
- The BGP export list contains only the host's own prefixes, so learned routes are never re-advertised.

### 6.4 Drift (Cockpit model, never silent)

The status endpoint computes two things:
- `file_changed`: the SHA-256 of `/etc/frr/frr.conf` differs from the committed render (someone edited it, or ran `write`);
- `running_differs`: `frr-reload.py --test /etc/frr/frr.conf` is non-empty (someone changed the running config in vtysh without saving).

The tab shows a banner with the diff or delta and three actions:
- **Re-apply EasyIMS config:** a normal transaction; the review states what will be discarded.
- **Capture into Advanced:** builds a draft with the delta appended to the Advanced snippet, then goes through review.
- **Ignore for now.**

External changes are also recorded in the History tab as "external" entries, like other watched files.

## 7. API

All endpoints are under the existing `network` tag. `network.read` covers GETs; `network.write` covers changes; `config.advanced` is additionally needed when `Routing.Advanced` changes.

**Existing endpoints, extended:**

| Method and path | Change |
|---|---|
| `GET /network` | `State` gains `routing_service` (`active`, `enabled`, daemons) and `routing_drift` (booleans). Neighbor data stays on its own endpoint, so the 3-s poll stays cheap |
| `POST /network/preview` | `Preview` gains `routing: {syntax_ok, issues[{line,text}], delta:{add[],delete[]}, impact[{class,target,lines[]}], router_id}`. frr.conf, daemons and exporter files appear in `files` (masked) |
| `POST /network/apply` | Body gains `secrets` (write-only map) |
| `GET /network/transactions`, confirm, revert | `Tx` gains `job_id` |

**New endpoints:**

| Method and path | Returns |
|---|---|
| `GET /network/routing/status` | `{service, router_id, ospf:{neighbors[{router_id, interface, address, state, up_ms, dead_ms}]}, bgp:{asn, neighbors[{address, remote_as, description, state, peer_state, up_ms, received, accepted, sent, last_reset, max_prefix, bfd}]}, bfd:{peers[]}, drift:{file_changed, running_differs}}` |
| `GET /network/routing/bgp/neighbors/{address}/routes?view=advertised\|received\|accepted` | `[{prefix, next_hop, as_path, origin, filtered, filter_reason}]`. `filtered` and `filter_reason` (guard, not in import list, own AS in path) are computed by comparing received with accepted and the lists |
| `GET /network/routing/ospf/routes` | OSPF routes with type (intra, inter, E1, E2) and whether they are installed |
| `GET /network/routing/rib?protocol=bgp\|ospf\|all` | `[{prefix, protocol, distance, metric, selected, installed, next_hops[], explanation}]`. Explanations: "in use", "a static route wins (distance 0)", "filtered by import policy", "better route from …" |
| `GET /network/routing/events?limit=` | Recent neighbor transitions `{time, protocol, neighbor, from, to, reason}` from the in-memory watcher plus FRR journal lines |
| `POST /network/routing/bgp/neighbors/{address}/refresh` | `clear bgp <addr> soft in\|out` (audited). Hard resets are only available through Shutdown in the model |
| `GET /network/routing/config` | The committed render (masked), the live file (masked), and the drift diff/delta |
| `POST /network/routing/drift/capture` | A draft model with the delta appended to `Advanced`. No side effects |
| `GET /network/routing/suggest?interface=` | Wizard defaults: neighbor guess (the other address of a /30 or /31), router-id candidate, MTU from the parent, whether the interface carries management |

**Agent RPCs** (Unix socket, `internal/agentapi`):
- `NetApplyRequest.Routing {FRRConf, Daemons, ExporterDefaults, Mode: on|reload|off}`.
- `RoutingCheck{FRRConf}` → `{syntax_ok, output, delta}`.
- `RoutingQuery{Query, Args}`: a fixed, compiled-in set. Arguments are validated as an IP address or prefix; the agent builds the vtysh argv itself and never accepts free text.

  | Query | vtysh command |
  |---|---|
  | `bgp_summary` | `show bgp vrf default ipv4 unicast summary json` |
  | `bgp_neighbor` | `show bgp neighbors <ip> json` |
  | `bgp_routes` | `show bgp ipv4 unicast neighbors <ip> {advertised-routes\|received-routes\|routes} json` |
  | `ospf_neighbors` | `show ip ospf neighbor json` |
  | `ospf_routes` | `show ip ospf route json` |
  | `ospf_interfaces` | `show ip ospf interface json` |
  | `rib` | `show ip route json` |
  | `bfd_peers` | `show bfd peers json` |
  | `running_delta` | `frr-reload.py --test` |
  | `clear_soft` | `clear bgp <ip> soft {in\|out}` |

## 8. Code areas

| Area | Change |
|---|---|
| `internal/network/model.go` | `Routing` types, `Normalize`, `Validate` |
| `internal/network/routing_render.go` (new) | Canonical frr.conf, daemons and exporter renderers; guard/supernet generation; import presets |
| `internal/network/routing_risks.go` (new) | Routing warnings, delta classification |
| `internal/network/firewall.go` | `bgp_peers` sets, OSPF/BGP/BFD rules, scoped drops, anti-leak exemption |
| `internal/network/render.go` | `ManageForeignNextHops=no`; floating-static metric for `learned-with-fallback` UE pool routes (R2) |
| `internal/network/service.go` | Preview (`routing` block), apply (secrets, job wrapper), status, drift |
| `internal/network/routing_status.go` (new) | FRR JSON → API types; filtered-route reasons; RIB explanations |
| `internal/agent/network.go` | FRR backend in the transaction: snapshot, apply, re-check, rollback; `net-guard` restores FRR files |
| `internal/agent/routing.go` (new) | `RoutingCheck`, `RoutingQuery` allow-list |
| `internal/agent/allow.go`, `validate.go` | Paths and units; `frr` validator (`vtysh -C -f`) |
| `internal/agentapi/{types,client}.go` | New request and response types |
| `internal/api/network_handlers.go` | Endpoints in §7 |
| `internal/logs/catalog.go` | `{ID: "routing", Title: "Routing", Group: "host", Units: ["frr.service"]}` |
| `internal/ims` observability templates | `frr` scrape job; Grafana "Routing" dashboard (`scripts/gen-dashboards.py`) |
| `packaging/install.sh`, `packaging/systemd/` | Packages, `disable --now frr`, guard ordering |
| `cmd/easyimsctl` | `routing disable` |
| `web/src/routes/network.tsx` | New tab entry only. The tab itself lives in `web/src/routes/network/routing/*` (the page is already 2,500 lines) |

frr.conf is **not** registered as a `configengine` component: the network transaction is its only writer. The Dynamic routing tab provides its Advanced editor.

## 9. UI

### 9.1 Tab placement

**Network** tabs: Interfaces · Routes · **Dynamic routing** · DNS · Firewall · History.
- The Interfaces tab marks transit links with a "transit · OSPF/BGP" badge.
- In the Routes tab, the UE pool card shows each pool's source (static / learned / learned + fallback) and its live next hop.

### 9.2 Empty state

"This host doesn't run a routing protocol. Use OSPF or BGP to announce EasyIMS's service addresses and learn routes to the packet core." Below it, a **Set up dynamic routing** button.

### 9.3 Wizard (four steps and a review; the shared wizard component)

1. **Transit link.**
   - **Choose:** "Use an existing interface" (a list of ethernet, bond and VLAN interfaces with their state and addresses) or "New VLAN on …" (parent picker + VLAN ID).
   - **Fields:**
     - Address/prefix: pre-filled if the interface has one; /30 or /31 suggested.
     - MTU: pre-filled from the parent, with the note "OSPF needs the same MTU on both ends".
   - **Inline badges:** exposure class, "carries your management session" (warning), "DHCP not allowed on a transit".
   - A second transit can be added later from the tab.
2. **Routing.** Toggles: **OSPF** and **BGP**. Router ID is pre-filled.
   - **OSPF fields:**

     | Field | Default |
     |---|---|
     | Area | 0.0.0.0 |
     | Link type | Point-to-point (one router on the link); Broadcast (shared segment) |
     | Authentication | HMAC-SHA-256, recommended; or MD5, None |
     | Key ID, key | key is write-only, with a "generate" button |

     Advanced (collapsed): cost, hello/dead, BFD, MTU-ignore, graceful restart.
   - **BGP fields:**

     | Field | Notes |
     |---|---|
     | Local ASN | |
     | Neighbor IP | pre-filled from `/suggest` |
     | Remote ASN | shows an eBGP or iBGP badge |
     | Password | optional, write-only |

     Advanced (collapsed): keepalive/hold (30/90), BFD (+strict), eBGP multihop TTL + update source, graceful restart (helper/restart/disable), max prefixes (1000) and action, description. "Add another neighbor" is available.
3. **Advertise.** A checklist built from the model and the service bindings, grouped:
   - **Service addresses:** for example "10.250.0.1/32 on ims0 — P-CSCF access (Gm), Media". Shows the class badge; addresses used by bindings with external reachability are pre-ticked.
   - **Interface subnets:** for example "10.20.30.0/24 on vlan30".
   - **Custom prefix:** CIDR, with "Anchor with a discard route" on by default.

   Each row has OSPF/BGP chips, defaulting to whatever protocols are on.

   Shown but disabled, with a reason:
   - loopback 127/8 ("host-local, never leaves this host");
   - the management subnet ("advertise only if you mean to");
   - UE pools ("UE pools live on the packet core; learn them in the next step").
4. **Learn.** Preset radio buttons (default first, recommended), with a sentence each:
   - **Default route + UE pools:** the UE pools are listed;
   - **Default route only;**
   - **UE pools only;**
   - **Nothing:** "only announce";
   - **Everything:** advanced, with a warning;
   - **Custom list.**

   A "Never accepted" box lists the guard entries in plain words. Under it, "Never learn the UE pools" (off by default) and an optional reject list, one prefix per line (§4.3). "Prefer a learned default over the static gateway" is unticked by default, with a warning when ticked.
5. **Review & apply.** The standard Review dialog, extended with:
   - a plain-language summary ("OSPF on vlan100 area 0; BGP to 10.0.100.1 AS 65001; announce 10.250.0.1/32; learn default and 10.45.0.0/16");
   - the FRR delta, with impact classes coloured;
   - the file diffs (masked);
   - warnings to acknowledge.

### 9.4 After setup (the tab)

- **Status strip:** FRR running or stopped, router ID, ASN, OSPF areas, drift badge, Edit buttons.
- **Neighbors table** (OSPF, BGP and BFD in one table):

  | Column | Content |
  |---|---|
  | Protocol | OSPF, BGP or BFD |
  | Neighbor | address or router ID, and description |
  | Interface / AS | |
  | State | badge: Full / Established green; Init / 2-Way / Active / Connect amber; Idle / PfxCt red |
  | Uptime | |
  | Prefixes | received / accepted / sent |
  | BFD | |
  | Last problem | a hint, for example "Password config change: check the password on both ends", "Reached received prefix count: peer sent more than 1000 routes", "No hellos: check area, auth, MTU" |

  Clicking a row opens a drawer with **Advertised / Received / Accepted** tabs. Filtered routes are marked with their reason. Actions: soft refresh, and Edit.
- **Advertised networks card:** each prefix, per protocol, with "announced to N neighbors" from advertised-routes and self-originated LSAs.
- **Learned routes card:** routes from OSPF or BGP with "in use", "not used: static route wins" or "filtered".
- **Events card:** the last 50 neighbor transitions, linking to central logs filtered to "Routing".
- **FRR configuration card:** the rendered frr.conf (read-only, masked), the drift banner, and the **Advanced** toggle. Advanced opens Monaco on the extra-lines snippet (FRR highlighting), needs `config.advanced`, and goes through the same review.
- **Edit dialogs** reuse the wizard step components (transit, OSPF, BGP neighbor, advertise, learn). Edits change the network draft, and the page's existing "Review & apply" bar commits them.

## 10. Status, events and metrics

- **Watcher.** `easyims-api` polls `routing/status` every 10 s while routing is on, and every 2 s while a transaction is pending. It keeps the last state per neighbor and emits transition events:
  - to the in-memory ring that `/routing/events` serves;
  - to the pending job's log, during a transaction;
  - to the audit/Events feed for state changes to or from Established/Full.
- **FRR's own logging** (`log syslog informational`, `log-adjacency-changes`, BGP neighbor-change logging) reaches journald under `frr.service`. The central logs show it under "Routing", and log shipping covers it.
- **Metrics:**
  - `prometheus-frr-exporter` is bound to `127.0.0.1:<port>`, with collectors bgp, ospf, bfd, route and status (bgp6 from R3);
  - Prometheus job `frr`;
  - Grafana "Routing" dashboard: peer state and uptime, prefixes received/accepted/sent, OSPF neighbors per interface, BFD state, route counts per protocol. Metric names are taken from a live scrape in R2, because the README doesn't list them.

## 11. Tests

### 11.1 Unit and golden (CI)

- **Validator** table tests for every rule in §5.
- **Renderer golden files** per fixture: OSPF only, BGP only, both, multihop, MD5 vs key chain, custom anchor, every import preset, Advanced snippet.
- **Canonical check**, a CI build step that uses Docker for a test dependency only:
  1. `docker run quay.io/frrouting/frr:10.5.1`, and `10.5.5` for the 24.04 stream, with each fixture;
  2. `vtysh -C -f`;
  3. start the daemons;
  4. `frr-reload.py --test` must print an empty delta.
- **Guard generation:** supernet enumeration, overlap with mgmt and connected subnets, IPv6 in R3.
- **Firewall rendering:** routing rules in appliance and scoped modes; `nft -c` in the existing container step.
- **JSON parsers** against fixtures captured from FRR 10.5.1: `show bgp summary json`, `neighbors json`, `received-routes`/`routes`/`advertised-routes json`, `show ip ospf neighbor json`, `show ip route json`, including the `Idle (PfxCt)` and empty-neighbors shapes. Research note 15 §A5 lists the fields.
- **Delta classifier:** each line class in §6.1.

### 11.2 Integration (VM)

The agent transaction with FRR:
- enable;
- reload with and without a daemon-set change;
- disable;
- rollback after timeout;
- rollback after a failing re-check;
- boot guard (reboot inside the window restores frr.conf before `frr.service`);
- `networkctl reload` and `reconfigure` of the transit link with routes learned: zebra routes and nexthops survive with `ManageForeignNextHops=no`. Record what happens without it.

### 11.3 Lab test (Docker FRR on the dev host ↔ dev VM)

**Topology.**
- **Peers:** `EasyIMS-lab/routing/docker-compose.yml` on the dev host (172.16.0.45) runs **r1** (FRR 10.5.1, AS 65001) and **r2** (FRR 10.7.1, AS 65002, for interop) on a Docker **ipvlan L2** network. ipvlan L2 shares the host NIC's MAC, so no promiscuous mode is needed, and it delivers multicast, so OSPF hellos reach the VM.
- **Segment:** recommended is a dedicated VLAN (parent `ens33.<VID>` on the dev host, the same VID tagged toward the dev VM). This also exercises the wizard's "New VLAN" transit. Transit 10.199.1.0/29: VM .1, r1 .2, r2 .3, OSPF broadcast (DR/BDR election). The alternative is in §14 Q6.
  - *As built (owner answer to Q6):* the office LAN 172.16.0.0/24 itself, with r1 on 172.16.0.251 and r2 on 172.16.0.252 (both checked free by ARP on 2026-12-12), ipvlan L2 on `ens33`, OSPF broadcast in area 0.0.0.51 with HMAC-SHA-256, TCP-MD5 for BGP. The VM's transit is its management interface (the wizard's warning case). Case L11's third router needs a third address and is left manual.
- **System under test:** EasyIMS on the dev VM (172.16.0.220), configured through its API exactly as the wizard does: preview, apply, confirm.
- **Test prefixes**, chosen so they don't disturb the VoLTE lab:
  - lab routers announce a default route, test UE pool 10.199.45.0/24, junk 198.51.100.0/24, and 172.16.0.0/25 (a more-specific of the management LAN, the hijack attempt);
  - the VM announces service /32 10.199.250.1 on a dummy, plus custom aggregate 10.199.250.0/24 with an anchor.
- **Harness:** `routing/check.py`:
  - asserts on `docker exec rN vtysh -c '… json'` and on the EasyIMS API;
  - drives changes through `/network/preview|apply|confirm`;
  - writes results to `runs/routing-<date>/`.

**Cases and pass criteria.**

| ID | Case | Pass criteria |
|---|---|---|
| L1 | Set up: new VLAN transit + OSPF (HMAC-SHA-256) + BGP to r1 and r2 (MD5) | Transaction confirmed. OSPF `Full` with r1 and r2 within 60 s. Both BGP neighbors `Established`. The UI neighbors table matches the routers' view |
| L2 | Advertise | r1 and r2 have 10.199.250.1/32 (OSPF intra-area + BGP) and 10.199.250.0/24 (BGP + OSPF E2), and nothing else from the VM. `advertised-routes` count equals the ticked count. `docker exec r1 ping 10.199.250.1` succeeds |
| L3 | Withdraw (untick the /32) | Gone from both routers' BGP and OSPF tables within 5 s. BGP `connectionsEstablished` unchanged. OSPF neighbor uptime keeps increasing |
| L4 | Import preset default + UE pools | Per neighbor: received 4, accepted 2. Junk and hijack marked filtered with the right reason. 172.16.0.0/25 is not in the VM's kernel table (BGP or OSPF). `ip route get 10.199.45.1` on the VM goes via r1 or r2 |
| L5 | Static vs learned default | Static default stays in use; the UI says "learned, not used: static wins". With "prefer learned": learned default installed, static still present with metric 4194304000. Shutting both sessions makes the static take over. The UI stays reachable throughout |
| L6 | Hitless edits | Ten edits (prefix add/remove, max-prefix, description, timers, BFD profile): zero BGP resets, zero OSPF resets. The review labelled them hitless. A password change is labelled "resets session" and does reset |
| L7 | Max-prefix | r1 announces 1,500 prefixes. The session goes `Idle (PfxCt)`; the UI reason reads "Reached received prefix count"; it retries after the configured minutes; r2 is unaffected |
| L8 | Authentication mismatch | Wrong BGP password: `Connect`/`Active` with the password hint. Wrong OSPF key: no adjacency after the dead interval, with the OSPF hint |
| L9 | BFD | With BFD on, `tc netem loss 100%` in r2 takes BGP with r2 down in under 1 s (3 × 300 ms), against the hold time without BFD. It recovers when the loss is removed |
| L10 | Not a transit | r1's best path to r2's loopback never uses the VM (`max-metric`). With the r1–r2 adjacency broken, traffic is still not forwarded through the VM (forwarding off; its LSAs carry infinite transit cost) |
| L11 | Firewall | A third container (r3), not configured, can't open TCP 179 to the VM (nft counter increments; no session). OSPF from r3 without the key forms no adjacency. Ruleset reviewed in appliance and scoped modes |
| L12 | Lock-out rollback | A change that makes the learned default preferred while r1 and r2 announce a black-holed default (the admin's path breaks): no confirm, automatic rollback inside the window, old frr.conf back, sessions restored |
| L13 | Reboot inside the window | The VM comes back on the old frr.conf (guard before `frr.service`); sessions return |
| L14 | Drift | `vtysh` change on the VM brings up the drift banner with the delta. Apply requires acknowledgement. "Capture into Advanced" produces a reviewable draft |
| L15 | Disable routing | FRR stopped and disabled; learned routes gone from the kernel; routing firewall rules gone; static routes and management untouched |
| L16 | networkd interplay | `networkctl reload` / `reconfigure` on the transit while sessions are up: learned routes and their nexthops survive (`ManageForeignNextHops=no`) |
| L17 | Metrics | Prometheus target `frr` up; the dashboard shows both peers and the OSPF neighbors |
| L18 | IPv6 (after R3) | OSPFv3 and MP-BGP IPv6 equivalents of L1–L4 and L11 |

**Safety in the lab:**
- authentication is always on;
- test prefixes stay out of the Open5GS lab ranges;
- lab routers never announce anything that covers the VM's management path except in L4 and L12, which test exactly that;
- the compose file is brought down after each run.

### 11.4 UI e2e

A Playwright flow: wizard → review → apply → pending (live panel) → keep. Then edit a neighbor, withdraw a prefix and disable routing, with an axe check on the new screens.

## 12. Documentation deliverables (during the build)

- An admin-guide section: "Dynamic routing: announce service addresses, learn UE pools", with a worked example per protocol and a troubleshooting table built from the hints in §9.4.
- Update [09-network-management.md](../architecture/09-network-management.md) §3 (FRR as the third backend) and §5 (the new tab).
- Update [10-service-bindings.md](../architecture/10-service-bindings.md) §2 ("routed" private class for advertised `ims0` addresses).
- New risk rows in [risks-and-open-questions.md](risks-and-open-questions.md):
  - canonical-form drift across FRR versions;
  - networkd nexthop management;
  - secrets in the clear in frr.conf;
  - archive FRR lagging upstream fixes.

## 13. Risks specific to this module

| Risk | Mitigation |
|---|---|
| A renderer that isn't canonical resets BGP sessions on every apply (lab-proven) | CI golden test per FRR version; post-apply residual check with automatic rollback |
| An FRR update changes normalisation | Pin FRR in the APT snapshot; run the golden test before promoting a new FRR |
| networkd removes zebra nexthops | `ManageForeignNextHops=no` (R0); lab case L16 |
| `vtysh -C` misses semantic errors | EasyIMS's own validator for the known traps; apply-time errors roll back |
| Secrets readable by `frrvty` members | `frrvty` limited to `frr`; file mode 0640 root:frr; hardening checklist |
| The operator puts the management interface on the transit | Warning, guard and confirm window; the wizard suggests a dedicated VLAN |
| A peer floods routes and inflates the Adj-RIB-In (soft-reconfiguration stores everything received) | `maximum-prefix … force restart` default 1000 |

## 14. Open questions for the owner

| # | Question | Recommended default |
|---|---|---|
| Q1 | What should the host accept from routing peers by default? **Answered 2026-12-11: everything**, behind the always-on guard and max-prefix (preset `all`, the wizard's default) | **Default route + the UE pools configured in EasyIMS. Reject everything else.** The guard is always on. A static default gateway stays primary: the learned default is used only if that link goes down, unless the operator ticks "prefer learned default". `maximum-prefix 1000`, counting everything received, retry after 15 min |
| Q2 | Where does FRR come from? **Default taken: the 26.04 archive (10.5.1)** | **Ubuntu archive FRR 10.5.1 on 26.04** (main, Canonical security updates). FRR's `frr-10.5` stream, mirrored into EasyIMS's repo, on 24.04, whose archive 8.4.4 lacks HMAC-SHA OSPF and BFD strict |
| Q3 | May the appliance ever forward traffic (act as a transit router), for example re-advertising UE pools with itself as next hop? **Answered 2026-12-11: no** | **No.** Host-only routing: IP forwarding stays off, OSPF announces max-metric for transit links, and UE pools are learned, never advertised |
| Q4 | When does IPv6 (OSPFv3, MP-BGP IPv6) ship? **Default taken: phase R3** (built) | **As phase R3, right after IPv4 and before the module is marked verified.** The model and renderer are IPv6-ready from R1 |
| Q5 | May the management interface double as a routing transit? **Answered 2026-12-11: yes, with a warning** | **Allowed with a warning.** The wizard recommends a dedicated transit VLAN; learned routes can never override the path to the management sources |
| Q6 | Which segment should the routing lab use between the dev host (172.16.0.45) and the dev VM (172.16.0.220)? **Answered 2026-12-11: reuse 172.16.0.0/24** with two reserved addresses, area 0.0.0.51 and HMAC; no new VLAN | **A dedicated VLAN** carried to both. It keeps OSPF multicast off the office LAN and tests VLAN transits. Fallback: two reserved addresses on 172.16.0.0/24 with OSPF in area 0.0.0.51, HMAC authentication mandatory |

## 15. Build status and deviations (2026-12-12)

**Built.** Items the live runs below don't cover stay "built, unverified".
- **R0:** `packaging/frr/install-frr.sh` (FRR, `frr-pythontools` and `prometheus-frr-exporter` installed and left stopped); agent allow-lists and the routing RPCs (`routing/check`, `routing/query`, `routing/disable`); `ManageForeignNextHops=no`; the boot guard ordered before `frr.service`; the logs catalog entry "Dynamic routing".
- **R1:** the `Routing` model, normalisation and validation; the canonical renderer with golden fixtures; the guard and import prefix-lists; the firewall additions; FRR in the network transaction (check, delta classification, apply, re-check, rollback); write-only secrets with pending names promoted on Keep; routing risks and lock-out rails; the API; the UI tab, setup wizard, edit dialogs, review panel and pending panel.
- **R2:** per-neighbor route views (advertised, received with the filter reason, accepted), OSPF routes and the RIB with "why (not) used"; the status watcher and events; the Prometheus `frr` job (file_sd) and the "IMS: Dynamic routing" Grafana dashboard (metric names from a live exporter 1.10.0 scrape); drift detection with Capture into Advanced; the Advanced snippet; UE pool route sources with floating statics; soft refresh; `easyimsctl routing disable`.
- **R3:** OSPFv3 and MP-BGP IPv6 in the model, renderer, guard and firewall.
- **R4 tooling:** `TestFRRCanonical` (Docker FRR golden test), the lab under `EasyIMS-lab/routing` (§11.3) with its self-test, and the admin guide page `web/src/docs/network/dynamic-routing.md`.

**Checked so far:** unit and golden tests; `TestFRRCanonical` (all nine fixtures, dual-stack included) against FRR 10.5.1 and 10.7.1; the secret lifecycle and the recovery model change against MariaDB; the status, route and RIB parsers against a live FRR 10.5.1; zebra reading the floating static's metric as distance 250 and a BGP default winning over it (live, in containers); the UI layout through a GET-only proxy to the dev VM with the routing endpoints served from the real parsers over a live FRR container; the lab self-test (OSPF Full with HMAC-SHA-256, BGP with MD5, BFD up, the routers keep the LAN out of their tables).

**Live on the dev VM (2026-12-12, FRR 10.5.1, against lab routers r1 and r2 on FRR 10.7.1).** Every case ran through the API with confirm-or-rollback; results are in `EasyIMS-lab/routing/runs/`.

| Case | Result |
|---|---|
| L1 | Pass: OSPF Full with HMAC-SHA-256 on the management link, BGP with TCP-MD5 Established to both routers, BFD up; `frr.conf` 0640 root:frr; no secret in FRR's journal; IP forwarding off; `ManageForeignNextHops=no` written |
| L2 | Pass: both announced prefixes reach r1 and r2, and the host sends nothing else over BGP |
| L3 | Pass: an announcement removed in the GUI is gone from r1 in about 5.5 s, API time included, with no session reset |
| L4 | Pass: a more-specific of the management LAN (the hijack) is filtered by the guard, never in the RIB or the kernel |
| L5 | Pass: learned defaults are in the RIB but not used; the static default gateway stays |
| L6 | Pass: four neighbor edits (description, max-prefix, timers, back) with no session reset |
| L7 | Pass: max-prefix trips on r1 only, r2 unaffected, the session comes back |
| L8 | Pass: a wrong BGP password stays in Connect; a wrong OSPF key drops the adjacency |
| L9 | Pass after a fix: BFD takes the session down in about a second (see below) |
| L12 | Pass, by preview: the rails warn or refuse as designed (the automatic revert itself is I2 and I3) |
| L14 | Pass: an out-of-band `vtysh` change shows as drift, Capture copies it into the Advanced snippet, and re-applying EasyIMS's configuration removes it |
| L15 | Pass: turning routing off stops FRR, leaves no learned route and no routing firewall rule, and the routers see the sessions go down; the dummy interface, forwarding and FRR's daemons file were checked on the host afterwards |
| L17 | Pass: the exporter runs, listening on 127.0.0.1 |
| I1 | Pass: turning OSPF off and on is a daemon-set change (`ospfd=no`, labelled as an FRR restart) |
| I2 | Pass: an unconfirmed change reverts by itself after its window |
| I3 | Pass, simulated: with a change pending, FRR stopped, `easyims-agent net-guard` run as at boot, FRR started: the old `frr.conf` is back and the change is `rolled_back` |
| I4 | Pass: `networkctl reload` and `networkctl reconfigure` on the transit keep or restore the learned routes |

With routing on, the IMS regression passed: a two-way VoLTE call between two IPsec-registered UEs, an inbound PSTN call to a DID, a call to the 999 test number, and an SMS.

**Fixed because of the live runs:**
- The transit check refused router advertisements and DHCPv6 on any link; it now refuses only DHCPv4, and RA/DHCPv6 only when the link carries IPv6 routing (L1).
- `frr-reload.py` tries `no interface X` to drop a whole interface stanza, which FRR refuses for an existing interface; the agent now reloads in two stages, first with an empty stanza (L3).
- The first stage ran `frr-reload.py` on a file other than `/etc/frr/frr.conf`, after which it runs `write`: FRR's running configuration overwrote the rendered `frr.conf` and a `frr.conf.sav` copy (secrets included) was left behind. The stage file is now `frr.conf` in a private directory passed as `--confdir` (found by checking the host after L15).
- An empty router ID followed the host's addresses, so adding a service address changed it and reset every session; it is now chosen on the first apply and kept (L3).
- An apply that didn't change `frr.conf` skipped the reload, so a removed out-of-band line stayed; every apply now reloads (L14).
- Capture took the wrong side of the delta; it now takes the running-only lines (L14).
- FRR 10.5's bgpd ignores BFD Down for a neighbor without its own timers (it starts the 180 s strict hold timer; fixed upstream in 10.7). The timers are now always written for a BFD neighbor (L9).
- The Advanced snippet could have bypassed the guard (an `EASYIMS-IN` entry or a neighbor route-map); such lines are now refused, and announcing the management network warns (L12).

**Not verified live:** L10 (not-a-transit), L11 (an unconfigured third router: the owner's rule allows two lab addresses), L13 and a real reboot inside the confirm window (I3 simulates it), L16, L18 (IPv6 and OSPFv3: their status parsing is written from FRR's documentation), and L12 as the plan wrote it (a black-holed learned default cutting the admin's path; the lab's admin is on the LAN, which the guard protects).

**Deviations from this plan:**
- **Daemon-set change: restart, not `systemctl reload frr`.** The reload path runs `frr-reload.py`, which logs the whole file, secrets included. A daemon-set change restarts FRR (every session drops); the review says so.
- **`/etc/frr` is not in the generic file allow-list.** FRR's files are read through `GET /network/routing/config` (secrets masked) and written only by the network transaction.
- **Secrets as write-only model fields** (`key`, `password`), with `key_set`/`password_set` read back, instead of separate secret endpoints. Rotate in the GUI puts a new value in the draft. Secrets are not deleted when routing is turned off, so turning it back on keeps them.
- **The neighbor "drawer" is a dialog** (Advertised, Received, Accepted, soft refresh).
- **`easyimsctl network rollback --last` doesn't exist** (§6.2). Recovery is the History tab's previewed rollback, the boot guard, and `easyimsctl routing disable`, which acts through the agent under the network lock (refused while a change is pending) rather than as a transaction: it stops FRR, removes the routing firewall rules, restores FRR's package files, then turns routing off in the saved model, with history and audit entries.
- **Import default `all`** (owner, Q1) instead of default-plus-UE-pools.
- **OSPFv3 status parsing** (`show ipv6 ospf6 neighbor json`) is written from FRR's documentation and not yet checked against a live OSPFv3 adjacency.
- **The router ID is pinned.** When it is left empty, the first apply picks one (an announced /32 service address first) and later applies keep it while the host still has it.
- **The Advanced snippet is narrower than §7 suggests.** Besides secrets and file-level commands it refuses EasyIMS's own names (`EASYIMS-...`), neighbor route-maps, `default-originate`, `maximum-prefix`, `ip protocol` route-maps, `redistribute`, `default-information`, `aggregate-address`, BGP `network` and `max-metric`, so it can add policy but never weaken the guard or the host-only rules.
- **No owner sub-choices were left open.** Where the plan offered options, the recommended one was taken: point-to-point for /30 and /31 transits, HMAC-SHA-256 key ID 1, max-prefix 1000 with restart after 15 minutes, BFD 3 × 300 ms.
