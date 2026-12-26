# Operating system settings API

Everything an operator could do in a shell on a node can be done through this API, so EasyManager (or any
client with a service-account token) can set a node up without SSH. The page is System, Operating system.

## How a change runs

The API process runs as an unprivileged user. A change that needs root is written as a request for the root
agent (a hostjob), run there, and reported back as a job. Every write returns 202 with the job:

| State | Meaning |
| --- | --- |
| queued | written, not picked up yet |
| running | the agent is working on it |
| awaiting_confirm | applied; reverts by itself at the deadline unless confirmed |
| succeeded, failed, reverted, canceled | final |

Follow a job with `GET /system/os-jobs/{id}` (list: `GET /system/os-jobs`). Jobs that can cut management
access (SSH access, and the network apply of the Network page) wait for `POST /system/os-jobs/{id}/confirm`
(120 s window). `POST /system/os-jobs/{id}/revert` reverts at once, `POST /system/os-jobs/{id}/cancel`
cancels a queued job. A job that is not confirmed in time, or whose node reboots first, is reverted from a
snapshot taken before the change. One root job runs at a time per node; a second request gets 409 `os.busy`.

## Endpoints

| Method and path | Permission | What it does |
| --- | --- | --- |
| GET `/system/storage` | system.read | file systems, free space, the grow plan (or why none is offered) |
| POST `/system/storage/grow` | system.write | grow the root partition, LVM volume and file system into a bigger disk |
| GET, PUT `/system/swap` | system.read, system.write | swap file `/easycore.swapfile` (`size_mb`, 0 = off) |
| GET, PUT `/system/sysctl` | system.read, system.write | operator overrides in `/etc/sysctl.d/95-<product>-operator.conf`; allow-list only |
| GET, PUT `/system/access` | system.read, system.write | SSH: on or off, listen address, password login, allowed sources, break-glass keys with expiry |
| GET, PUT `/system/os-updates/policy` | system.read, system.write | automatic security updates on or off |
| POST `/system/os-updates/apply` | system.write | install `security` or `all` updates now; never reboots; product packages stay held |
| POST `/system/shutdown` | system.power | power the host off |
| POST `/system/reboot` | system.power | reboot (existing) |
| GET, POST `/system/os-jobs...` | system.read, system.write | follow, confirm, revert or cancel a job |

Time (`/system/time`, `/system/time/set`, `/system/time/sync`) and versions (`/system/versions`) are as before.

## Reboot and shutdown of the active node

On the active node of a pair, `reboot` and `shutdown` are refused with 409 `power.active_node` unless the body
carries `switch_first: true` (switch over, wait until this node is standby, then act) or `force: true`.
`switch_first` on a node without a peer is 409 `power.no_peer`; if the switchover fails the node is left
running and the error says so. A standby or single node needs neither flag. Body: `acknowledge: true`
(required), `reason`, `switch_first`, `force`.

## Listen follows the management address

When a network apply moves the management address the UI listens on, the root agent rewrites `http.listen`
in the product YAML and writes `/var/lib/<product>/listen.json`. The API opens the new address (IP_FREEBIND,
so it can bind before the address exists) while keeping the old one for the window. The confirm must arrive on
the NEW address; confirming on the old one is 409 `network.confirm_wrong_address`. A revert drops the new
listener and the old stays. Once the change has settled the API restarts itself (exit code 75) so every reader
of the listen address agrees.

## Standby scope

A standby node serves, with its own token: time set and sync, os-updates (policy and apply), reboot and
shutdown, storage, swap, sysctl and access, and the job endpoints. Product configuration stays on the active.

## Audit

Every write is audited (`os.swap`, `os.sysctl`, `os.access`, `os.storage.grow`, `os.updates.apply`,
`os.updates.policy`, `os.shutdown`, `os.job.confirm`, `os.job.revert`, `os.job.cancel`), with the actor.

## Notes for maintainers

The swap, sysctl, SSH access, storage and update renderers live in `internal/osnode`, as pure functions with
golden files in `internal/osnode/testdata` (regenerate with `go test ./internal/osnode -update`). They
are the same in the three products apart from product constants and are meant to move into the shared
`oscfg` module.
