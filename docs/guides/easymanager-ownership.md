# Ownership by EasyManager

An **EasyManager** can own this EasyIMS: it then changes the configuration for the whole stack from one console, and this node's own configuration pages are read-only. Ownership is a handshake with a one-time code, not a setting: nothing changes on the node until EasyManager claims it, and **Release** hands it back with every setting intact.

## Claim at birth and the break-glass code

A node EasyManager creates is claimed without a code: see [Unattended install](unattended-install.md) (the answer file's
`owner_preseed`, EasyCore-HA v0.5.0's preseed mode). The same endpoints serve it; a caller outside the preseed's
`caller_addresses` gets `403 owner.caller_not_allowed`. A root user (or a hypervisor guest agent) makes a code locally
with `easyimsctl owner code --json`.

## Adopting: the owner code

1. Sign in as a local administrator (permission `users.manage`) and open **Administration**, **Owner**.
2. Press **Make Owner Code**. The code names this node's management address and its certificate fingerprint, works once and expires after an hour. It is shown only now; losing it costs nothing, make another (it replaces the old one). Five wrong attempts burn a code.
3. Paste it into EasyManager's **Adopt and Own** page. EasyManager proves the code, checks the certificate fingerprint and claims the node.
4. The page now shows **Managed by EasyManager** with the owner's record: name, URL, nodes, the caller addresses its token works from, when and from where it claimed the node.

The claim creates the service account `easymanager-owner` (an administrator that cannot sign in with a password) and one API token for it. The token works only from the owner's caller addresses. EasyManager can rotate it (`POST /owner/rotate`, the old token stops at once or after a grace of up to 60 seconds).

## What is owned

While owned, any change to these areas by anyone but the owner answers **409** `managed_by_easymanager`, with `manager_url` and a plain-English `detail`:

| Area | Covers |
|---|---|
| Site | The IMS site, home domains, access (VoLTE, VoNR, VoWiFi), MMTel, SMS and MMS settings, the component configuration files and drafts |
| Network | Interfaces, addressing, routing (OSPF, BGP), DNS records and the host's services |
| HA | Pairing, leaving a pair, switchovers' configuration |
| Link | The pairing with the packet core |
| PSTN, Charging, Services, Backup, System, Upgrades, Secrets | Trunks and routing rules, the OCS settings, service control, backup settings and restores, system settings, OS updates and secret rotation |

Not owned, so they keep working on the node: **subscribers**, **local users and passwords**, **alert acknowledgement**, **maintenance on and off**, and the **diagnostics and tools** (test phone, call trace, sending a test SMS, health checks, logs). Every write operation of the API is classified in `internal/api/ownership_policy.go`, and a test fails when a new one is not.

The owner's own calls (its token) and the sessions it opens by single sign-on pass the check. In the web UI an owned page shows a **Managed by EasyManager** banner with an **Open EasyManager** button; its forms are switched off for people who did not come through EasyManager.

## Single sign-on

EasyManager asks `POST /owner/sso` for a one-time link `/sso?ticket=...` for a named person and role (`admin`, `operator` or `viewer`). The ticket is valid for 60 seconds and works once. Opening it starts a normal session marked **via EasyManager**:

- Its role is the built-in role of that name: an admin has the full administrator role (users, backups, power, Advanced raw editing); an operator or viewer has theirs.
- It passes the owned-write check.
- It is audited as `<user> via EasyManager`.
- It can never act on the `easymanager-owner` account (edit, disable, delete, role change, tokens) or create API tokens: **403** `owner.sso_session`. It cannot release the node either.
- A bad, used or expired link answers **401**; the redirect goes to the `return_to` path (a path on this node), with the proxy prefix when one is set.

## Both nodes of a pair

Each node writes its own row (letter, host name, API URL, SHA-256 of its API certificate) into the replicated database at startup and when its certificate changes. `GET /owner/nodes` (owner token or SSO session) returns both rows, so EasyManager pins the standby from the active node and asks it directly for its own `/owner/sso`.

## Releasing

**Release** (Administration, Owner, needs `users.manage`, from a local sign-in) ends the ownership: the owner record, the service account, its tokens and any code go, an audit entry is written, and every setting stays. EasyManager has to claim the node again to manage it. If the web UI can't be reached, run `easyimsctl owner release` on the node as root (it releases the same way, audited as the command line); `easyimsctl owner status` shows the state.

## Embedded in EasyManager

EasyManager shows this node's pages inside its own console through a reverse proxy. The server follows two request headers:

- `X-Forwarded-Prefix: /path`: the base path the app is served under (letters, digits, `/`, `_`, `-`). Pages, API calls, WebSockets, downloads and redirects all follow it.
- `X-Easy-Embed: 1`: no sidebar, top bar or sign-in page. A 401 is posted to the parent window as `{source:"easy-app", type:"auth"}`, and pages post `ready` and `route` messages; EasyManager can send `{source:"easymanager", type:"navigate", path}`. Framing by the same origin is allowed (`X-Frame-Options: SAMEORIGIN`, `frame-ancestors 'self'`) only on such requests; otherwise framing is refused.

`GET /api/v1/ui/nav` lists the sidebar (sections, pages, the component groups) for the caller's permissions, each entry with its icon and scope: `pair` (the same on both nodes) or `node` (about one node: Health, Services, Logs, System, SIP trace).

## API summary

| Call | Who | Does |
|---|---|---|
| `POST /api/v1/owner/claim/hello`, `POST /api/v1/owner/claim` | Anyone with the code (rate limited per address) | The handshake and the claim |
| `GET /api/v1/owner` | Any signed-in user | State, record, areas, code state |
| `POST /api/v1/owner/code`, `DELETE /api/v1/owner/code` | `users.manage` | Make or revoke the code |
| `PUT /api/v1/owner` | Owner token | Update the record (URL, nodes, caller addresses) |
| `POST /api/v1/owner/rotate` | Owner token | New token |
| `POST /api/v1/owner/sso` | Owner token | One-time sign-in link |
| `GET /api/v1/owner/nodes` | Owner token or SSO session | Both nodes of the pair |
| `POST /api/v1/owner/release` | `users.manage`, local sign-in | Release |

## TLS key changes

The API certificate renews itself 30 days before it ends and keeps its key, so a pin on the key (the `spki` in `GET /api/v1/owner/nodes`) survives every renewal. A deliberate key change is made in two steps: `POST /api/v1/system/tls/stage` (source `issue`, or `upload` with `certificate` and `key`) makes the next key and shows `next_spki`; the owner records it and acknowledges it with `POST /api/v1/owner/pins/ack {"spki"}`; `POST /api/v1/system/tls/activate {"spki"}` serves it, and answers `409 tls.not_acknowledged` before the acknowledgement unless `"force": true`. EasyManager does all three in one call (`POST /api/v1/cluster/pins/roll`).
