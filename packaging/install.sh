#!/usr/bin/env bash
# EasyIMS installer.
#
# Installs and bootstraps the whole appliance on a fresh Ubuntu 26.04 host:
#   - the IMS software: Kamailio (P/I/S-CSCF), rtpengine and pyHSS;
#   - the host services it relies on: MariaDB, Redis, BIND, chrony, nftables;
#   - EasyIMS itself: the API and web UI, the privileged agent, the network
#     guard and the firewall unit.
# Then it prints the web UI's address and the one-time setup token. Everything
# else (network, IMS identity, subscribers) is done in the web UI.
#
# Run it from the extracted release directory:
#   sudo ./install.sh [--listen ADDRESS] [--port PORT] [--yes]
#
# Running it again upgrades EasyIMS in place: configuration, the database,
# the encryption key and a deployed IMS are kept. Only the EasyIMS API and
# agent restart; running IMS services are not touched.
#
# OS updates: Ubuntu keeps installing security updates by itself, but the
# installer makes needrestart list instead of restart and stops unattended-
# upgrades from rebooting. The operator restarts services (System > Host).
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LOG=/var/log/easyims-install.log
PORT=8443
LISTEN=""
ASSUME_YES=0
FORCE_OS=0
OBSERVABILITY=1

usage() {
	cat <<'EOF'
Usage: sudo ./install.sh [options]

  --listen ADDRESS     Address the web UI listens on. Default: the address of
                       the interface that holds the default route. EasyIMS
                       never listens on all addresses by default.
  --port PORT          Web UI port (default 8443).
  --no-observability   Don't install Prometheus and Grafana.
  --yes                Don't ask for confirmation.
  --force-os           Install on a release other than Ubuntu 26.04 (unsupported).
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--listen) LISTEN="${2:?--listen needs an address}"; shift 2 ;;
	--port) PORT="${2:?--port needs a number}"; shift 2 ;;
	--no-observability) OBSERVABILITY=0; shift ;;
	--yes | -y) ASSUME_YES=1; shift ;;
	--force-os) FORCE_OS=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
	esac
done

bold=$(tput bold 2>/dev/null || true)
reset=$(tput sgr0 2>/dev/null || true)
step() { printf '%s==>%s %s\n' "$bold" "$reset" "$*"; echo "==> $*" >>"$LOG"; }
note() { printf '    %s\n' "$*"; echo "    $*" >>"$LOG"; }
die() {
	printf 'install: %s\n' "$*" >&2
	echo "install: $*" >>"$LOG" 2>/dev/null || true
	exit 1
}
# run executes a command with its output in the log; on failure it shows the
# end of the log and stops.
run() {
	echo "+ $*" >>"$LOG"
	if ! "$@" >>"$LOG" 2>&1; then
		echo "install: '$*' failed. The end of $LOG:" >&2
		tail -n 25 "$LOG" >&2
		exit 1
	fi
}

# ---------------------------------------------------------------- pre-flight

[ "$(id -u)" -eq 0 ] || die "run as root (sudo ./install.sh)"
: >>"$LOG" && chmod 0600 "$LOG"
echo "---- $(date -Is) easyims install $(cat "$HERE/VERSION" 2>/dev/null || echo unknown)" >>"$LOG"

for f in bin/easyims-api bin/easyims-agent bin/easyimsctl bin/easyims-mmtel bin/easyims-chfgw bin/easyims-mm1 packaging/sql/bootstrap.sql packaging/etc/easyims.yaml packaging/pyhss/install-pyhss.sh packaging/coredump/setup-coredump.sh kamailio/build-pcscf-modules.sh kamailio/pcscf-location-reset kamailio/scscf-profile-reset kamailio/upstream/UPSTREAM; do
	[ -e "$HERE/$f" ] || die "$f is missing: run this from an extracted release (make dist builds one)"
done

step "Checking the host"
[ -d /run/systemd/system ] || die "systemd is not running"
. /etc/os-release
if [ "${ID:-}" != ubuntu ] || [ "${VERSION_ID:-}" != "26.04" ]; then
	[ "$FORCE_OS" -eq 1 ] || die "EasyIMS supports Ubuntu 26.04; this is ${PRETTY_NAME:-unknown} (--force-os to try anyway)"
	note "unsupported release ${PRETTY_NAME:-unknown}: continuing because of --force-os"
fi
arch=$(dpkg --print-architecture)
[ "$arch" = amd64 ] || die "EasyIMS supports amd64; this host is $arch"
mem_mb=$(awk '/^MemTotal:/ {print int($2/1024)}' /proc/meminfo)
[ "$mem_mb" -ge 3500 ] || die "at least 4 GB of memory is needed; this host has ${mem_mb} MB"
free_gb=$(df -P -BG / | awk 'NR==2 {gsub("G","",$4); print $4}')
[ "$free_gb" -ge 8 ] || die "at least 8 GB free on / is needed; there are ${free_gb} GB"
case "$PORT" in '' | *[!0-9]*) die "--port must be a number" ;; esac
note "${PRETTY_NAME}, ${arch}, ${mem_mb} MB memory, ${free_gb} GB free"

# The web UI listens on one explicit address: the one given, the one already
# configured, or the address of the interface holding the default route.
CONF=/etc/easyims/easyims.yaml
configured=""
if [ -f "$CONF" ]; then
	configured=$(sed -n 's/^[[:space:]]*listen:[[:space:]]*\([^[:space:]#]*\).*/\1/p' "$CONF" | head -n1)
fi
default_addr() {
	local fam dev a
	for fam in -4 -6; do
		dev=$(ip "$fam" -o route show default 2>/dev/null | awk '{for (i = 1; i < NF; i++) if ($i == "dev") {print $(i + 1); exit}}')
		[ -n "$dev" ] || continue
		a=$(ip "$fam" -o addr show dev "$dev" scope global 2>/dev/null | awk '{split($4, p, "/"); print p[1]; exit}')
		[ -n "$a" ] && { echo "$a"; return; }
	done
}
if [ -n "$LISTEN" ]; then
	listen_addr="$LISTEN"
elif [ -n "$configured" ]; then
	listen_addr=""
else
	listen_addr=$(default_addr)
	[ -n "$listen_addr" ] || die "no default route to pick the web UI address from: pass --listen ADDRESS"
fi
if [ -n "$listen_addr" ]; then
	case "$listen_addr" in
	0.0.0.0 | :: | "[::]") die "listening on all addresses is not allowed; give one address" ;;
	esac
	ip -o addr show | awk '{split($4, p, "/"); print p[1]}' | grep -qxF "$listen_addr" ||
		die "$listen_addr is not an address of this host"
	case "$listen_addr" in
	*:*) listen="[$listen_addr]:$PORT" url="https://[$listen_addr]:$PORT/" ;;
	*) listen="$listen_addr:$PORT" url="https://$listen_addr:$PORT/" ;;
	esac
else
	listen="$configured"
	url="https://$configured/"
fi
note "web UI: $url"

if [ "$ASSUME_YES" -eq 0 ] && [ -t 0 ]; then
	echo
	echo "This installs Kamailio, rtpengine, pyHSS, the SMSC, the MMSC, MariaDB, Redis, BIND, chrony and nftables"
	[ "$OBSERVABILITY" -eq 1 ] && echo "plus Prometheus and Grafana,"
	echo "and EasyIMS, which then manages this host's network, firewall and services."
	read -r -p "Continue? [y/N] " ok
	case "$ok" in y | Y | yes | YES) ;; *) die "cancelled" ;; esac
fi

# ------------------------------------------------------------- OS update policy

# Ubuntu's automatic updates keep installing security fixes, but nothing may
# restart the IMS's services or reboot the host on its own (it ends calls and
# drops registrations): needrestart only lists, unattended-upgrades never
# reboots. Done before any package is installed, because apt runs needrestart
# after each install. Both files are rewritten on every run (idempotent) and
# sit next to the distribution's files without editing them.
step "Setting the OS update policy (updates install, nothing restarts or reboots by itself)"
for f in packaging/etc/needrestart-easyims.conf packaging/etc/apt-easyims-os-updates; do
	[ -e "$HERE/$f" ] || die "$f is missing: run this from an extracted release (make dist builds one)"
done
run install -d -m 0755 /etc/needrestart/conf.d /etc/apt/apt.conf.d
run install -m 0644 "$HERE/packaging/etc/needrestart-easyims.conf" /etc/needrestart/conf.d/50-easyims.conf
run install -m 0644 "$HERE/packaging/etc/apt-easyims-os-updates" /etc/apt/apt.conf.d/52easyims-os-updates

# ------------------------------------------------------------------ packages

export DEBIAN_FRONTEND=noninteractive
APT=(apt-get -y -q -o DPkg::Lock::Timeout=900 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold --no-install-recommends)

# sqlite3: full backups copy the SMSC's, Asterisk's and Grafana's SQLite
# databases with its online backup, consistent while they run.
HOST_PKGS=(mariadb-server redis-server chrony nftables iproute2 ca-certificates curl tcpdump sqlite3)
IMS_PKGS=(
	kamailio kamailio-ims-modules kamailio-mysql-modules kamailio-tls-modules
	kamailio-xml-modules kamailio-json-modules kamailio-presence-modules
	kamailio-utils-modules kamailio-extra-modules kamailio-sctp-modules
	rtpengine-daemon rtpengine-utils
	# Ubuntu's libavcodec decodes AMR and AMR-WB but cannot encode them; the
	# -extra build (the same soname, it replaces libavcodec62) has the
	# opencore-amrnb and vo-amrwbenc encoders. rtpengine needs them to play
	# the network ringback and the out-of-credit tone into an AMR call.
	libavcodec-extra
	bind9 bind9-utils
	# The PSTN gateway (research note 14): Asterisk 22 with AMR transcoding
	# and the English prompts its short codes use.
	asterisk asterisk-modules asterisk-core-sounds-en-wav
)

installed() { dpkg-query -W -f='${Status}' "$1" 2>/dev/null | grep -q '^install ok installed$'; }
newly=()
for p in "${IMS_PKGS[@]}"; do installed "$p" || newly+=("$p"); done

step "Installing host services (MariaDB, Redis, chrony, nftables)"
run apt-get -q -o DPkg::Lock::Timeout=900 update
run "${APT[@]}" install "${HOST_PKGS[@]}"
run systemctl enable --now mariadb.service redis-server.service chrony.service

# Crashes: systemd-coredump records each one in the journal (the Health page
# counts them) and keeps the cores compressed, within size caps.
step "Setting up crash recording (systemd-coredump, size caps)"
run bash "$HERE/packaging/coredump/setup-coredump.sh"

step "Installing the IMS software (Kamailio 6.0, rtpengine, BIND, Asterisk)"
# The packages' own services must not start with their stock configuration:
# a stock Kamailio or BIND listens on every address. EasyIMS writes their
# configuration and starts them when the IMS is deployed from the web UI.
policy=/usr/sbin/policy-rc.d
if [ ! -e "$policy" ]; then
	printf '#!/bin/sh\nexit 101\n' >"$policy" && chmod 0755 "$policy"
	trap 'rm -f "$policy"' EXIT
fi
run "${APT[@]}" install "${IMS_PKGS[@]}"
rm -f "$policy"
trap - EXIT
for p in "${newly[@]}"; do
	case "$p" in
	kamailio) units=(kamailio.service) ;;
	rtpengine-daemon) units=(rtpengine-daemon.service) ;;
	bind9) units=(named.service) ;;
	asterisk) units=(asterisk.service) ;;
	*) units=() ;;
	esac
	for u in "${units[@]}"; do
		run systemctl disable --now "$u"
	done
done
# Kamailio's stock single-instance service is never used: EasyIMS runs one
# instance per CSCF role.
if systemctl is-enabled --quiet kamailio.service 2>/dev/null; then
	run systemctl disable --now kamailio.service
fi
# The P-CSCF's IMS modules, compiled here from upstream master: Ubuntu's 6.0.5
# leaks IPsec SAs and SPIs. Also Ubuntu's ims_auth, auth and cdp with fixes
# (packaging/kamailio/README.md).
run bash "$HERE/kamailio/build-pcscf-modules.sh"

# Dynamic routing (OSPF/BGP, ADR-0023): FRR and its exporter, stopped until
# routing is turned on in Network, Dynamic routing.
step "Installing FRR (dynamic routing, off until set up)"
run bash "$HERE/packaging/frr/install-frr.sh"

step "Installing pyHSS"
run bash "$HERE/packaging/pyhss/install-pyhss.sh"

# The SMSC, built with EasyIMS (VectorCore SMSC with EasyIMS's patches,
# ADR-0027); EasyIMS configures and starts it when SMS is deployed.
step "Installing the SMSC"
run bash "$HERE/packaging/vectorcore-smsc/install-smsc.sh" "$HERE/bin/vectorcore-smsc"

# The MMSC, built with EasyIMS (VectorCore MMSC with EasyIMS's patches,
# ADR-0030); EasyIMS configures and starts it when MMS is deployed.
step "Installing the MMSC"
run bash "$HERE/packaging/vectorcore-mmsc/install-mmsc.sh" "$HERE/bin/vectorcore-mmsc"

# ------------------------------------------------------------------- EasyIMS

step "Installing EasyIMS $(cat "$HERE/VERSION" 2>/dev/null || true)"
getent group easyims >/dev/null || run groupadd --system easyims
getent passwd easyims >/dev/null ||
	run useradd --system --gid easyims --home-dir /var/lib/easyims --shell /usr/sbin/nologin easyims
run install -m 0755 "$HERE"/bin/easyims-api "$HERE"/bin/easyims-agent "$HERE"/bin/easyimsctl "$HERE"/bin/easyims-mmtel "$HERE"/bin/easyims-chfgw "$HERE"/bin/easyims-mm1 /usr/bin/
run install -m 0644 "$HERE"/packaging/systemd/*.service /etc/systemd/system/
run install -d -m 0750 -o root -g easyims /etc/easyims
run install -d -m 0700 /etc/easyims/credentials
# Full and subscriber backups (root only; see docs/guides/backup-and-restore.md).
run install -d -m 0700 /var/lib/easyims-backups
if [ ! -f "$CONF" ]; then
	sed "s|^\([[:space:]]*listen:\).*|\1 $listen|" "$HERE/packaging/etc/easyims.yaml" >"$CONF.new"
	chown root:easyims "$CONF.new" && chmod 0640 "$CONF.new" && mv "$CONF.new" "$CONF"
elif [ -n "$LISTEN" ]; then
	sed -i "s|^\([[:space:]]*listen:\).*|\1 $listen|" "$CONF"
fi
if [ ! -f /etc/easyims/credentials/easyims-kek.cred ]; then
	# The key that encrypts secrets in the database, sealed with
	# systemd-creds (to the TPM when there is one).
	kek=$(/usr/bin/easyimsctl kek generate)
	printf %s "$kek" | systemd-creds encrypt --name=easyims-kek - /etc/easyims/credentials/easyims-kek.cred >>"$LOG" 2>&1 ||
		die "sealing the encryption key with systemd-creds failed (see $LOG)"
	unset kek
fi
chmod 0600 /etc/easyims/credentials/easyims-kek.cred
run sh -c "mariadb < '$HERE/packaging/sql/bootstrap.sql'"

# Monitoring goes in before EasyIMS (re)starts: it adds the easyims account
# to the grafana group, which the API needs to reach Grafana's socket.
if [ "$OBSERVABILITY" -eq 1 ] && [ -f "$HERE/packaging/observability/install-observability.sh" ]; then
	step "Installing Prometheus and Grafana"
	run bash "$HERE/packaging/observability/install-observability.sh"
fi
run systemctl daemon-reload
run systemctl enable easyims-net-guard.service easyims-firewall.service easyims-host-guard.service easyims-agent.service easyims-api.service
run systemctl restart easyims-agent.service
run systemctl restart easyims-api.service

# ------------------------------------------------------------------- finish

step "Waiting for the web UI"
for _ in $(seq 1 60); do
	if curl -sk --max-time 2 -o /dev/null -w '%{http_code}' "https://$listen/api/v1/setup/status" 2>/dev/null | grep -q '^200$'; then
		ready=1
		break
	fi
	sleep 1
done
[ "${ready:-0}" -eq 1 ] || die "the web UI did not come up: journalctl -u easyims-api -u easyims-agent"

echo
echo "${bold}EasyIMS is installed.${reset}"
echo "  Web UI:  $url"
token=/var/lib/easyims/setup-token
if [ -s "$token" ]; then
	echo "  Setup token (enter it in the web UI to create the first administrator):"
	echo "           $(cat "$token")"
	echo "  It is also in $token and is removed once the administrator exists."
fi
echo "  The browser warns about the certificate until you trust the appliance CA:"
echo "  download it from System > Certificate after signing in."
echo "  Install log: $LOG"
echo "  Moving from another EasyIMS? Restore its full backup: easyimsctl backup restore FILE"
echo "  (or create an administrator and use System > Backup & restore)."
