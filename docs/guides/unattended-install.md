# Unattended install: the answer file and claim at birth

`install.sh --answers FILE` installs EasyIMS with no questions and no shell, from cloud-init or any other seed. The
node comes up with its address, host name and time zone set, a first-administrator setup token whose hash it already
knows, and, when EasyManager made the seed, an owner preseed that lets EasyManager claim it the moment it is up. After
that, everything is by API.

```sh
sudo ./install.sh --yes --answers /etc/easycore/answers.json
```

`--answers` implies `--yes`. A flag on the command line wins over the same key in the file. The file is read and
checked first: a mistake in it stops the install before anything changes.

## The answer file

A JSON object. Every key is optional. A top-level key this installer does not know is ignored (the same file serves
every Easy product). A key the installer does not know inside the block named after the product,
`"easyims": {...}`, is refused, and a value in that block wins over the top-level one.

| Key | Meaning |
|---|---|
| `listen`, `port` | The web UI and API address and port, like `--listen` and `--port`. |
| `hostname`, `timezone` | Set with `hostnamectl` and `timedatectl`. cloud-init is told to keep the host name. |
| `setup_token_sha256` | The SHA-256 (64 hex digits) of the first-administrator setup token. `POST /api/v1/setup/admin` accepts the token whose hash this is. The node keeps only the hash (`/var/lib/easyims/setup-token.sha256`, mode 0600): there is no token to read, and the installer prints none. The manager that made the seed knows the token. |
| `owner_preseed` | Claim at birth, see below: `{verifier, manager: {name, url}, caller_addresses: [], not_after}`. |
| `release` | `{path, sha256}`: an offline release. If the file is there, its hash is checked. |
| `observability` | `false` is `--no-observability`: Prometheus and Grafana are not installed. |

```json
{
  "listen": "192.0.2.30",
  "hostname": "easyims-00101-a",
  "timezone": "UTC",
  "setup_token_sha256": "<sha256 of the setup token>",
  "owner_preseed": {
    "verifier": "<base64, 32 bytes>",
    "manager": {"name": "EasyManager", "url": "https://manager.example.com"},
    "caller_addresses": ["192.0.2.5"],
    "not_after": "2026-01-01T12:00:00Z"
  }
}
```

## Claim at birth

A node EasyManager is about to create has no certificate yet and nobody to read an owner code to. So:

1. EasyManager makes a one-time secret S and keeps it. It puts only a verifier of S (EasyCore-HA's `ownerclaim`
   preseed mode, `Spec.NewPreseed`) in the answer file as `owner_preseed`: with its name and URL, the addresses the
   claim must come from, and an expiry of at most two hours.
2. `install.sh` checks the file, copies the preseed to `/var/lib/easyims/owner-preseed.json` (mode 0600; the API
   runs unprivileged and cannot write `/etc`), and shreds the answer file and cloud-init's copies of it
   (`/var/lib/cloud/instance/user-data.txt*`, `cloud-config.txt`). `--keep-answers` keeps the answer file itself.
3. On its first start the API makes the certificate, turns the preseed into the owner offer bound to that
   certificate (`Spec.TakePreseed`), stores the verifier encrypted like an owner code's secret, and shreds the preseed
   file whatever the outcome. A preseed that is expired, malformed or for another product is shredded too, and the
   journal says so. An already owned node ignores it.
4. EasyManager claims with S (`Spec.NewPreseedClient`): the hello reply names the node's certificate fingerprint inside
   a MAC only the holder of S can check, so the pin is authenticated without being known in advance. The claim is the
   ordinary two-step claim of [Ownership by EasyManager](easymanager-ownership.md).

Safeguards: the claim endpoints refuse a caller outside `caller_addresses` (`403 owner.caller_not_allowed`, before any
proof, and it does not count toward burning the offer), the preseed lasts two hours at most, it works once, and the
seed holds the verifier, never S.

## Break-glass: an owner code from the console

When EasyManager cannot claim by preseed (an adopted node, or a preseed that expired), a root user, or a hypervisor
guest agent, makes an owner code locally:

```sh
sudo easyimsctl owner code --json
# {"code":"eims-owner1:...","address":"192.0.2.30:8443","fingerprint":"AB:CD:...","expires":"2026-01-01T12:00:00Z"}
```

Without `--json` it prints the code for pasting. `--address IP[:PORT]` names another management address. The code is
the one `POST /api/v1/owner/code` makes (one use, valid one hour), and it replaces any open code.
