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
#   sudo ./install.sh [--listen ADDRESS] [--port PORT] [--yes] [--answers FILE]
#                     [--upgrade] [--offline] [--job ID]
#
# Unattended (cloud-init): --answers FILE reads a JSON answer file (the address,
# the host name, a preseeded setup token hash, the owner preseed for claim at
# birth; see packaging/answers.sh and docs/guides/unattended-install.md), so the
# node comes up with no shell and EasyManager finishes the setup by API.
#
# Upgrade from a pushed release (EasyManager, POST /system/upgrade; the node's
# root agent runs exactly this):
#   sudo ./install.sh --yes --upgrade --offline --job ID
# --upgrade refuses a host with no EasyIMS on it and never prompts;
# --offline uses only what is in the release directory (the prebuilt Kamailio
# modules, the pyHSS source and wheels, no GitHub, no PyPI, no third-party
# package repositories; Ubuntu's own archive may still be asked for a package
# that is missing); --job ID prints "EASYJOB progress=N step=..." lines the
# agent turns into the job's progress. Over SSH this is still the break-glass
# way: extract the tarball and run it by hand.
#
# Running it again upgrades EasyIMS in place: configuration, the database,
# the encryption key and a deployed IMS are kept. Only the EasyIMS API and
# agent restart; running IMS services are not touched. On a node of an HA
# pair the pair is in maintenance mode for the upgrade (roles frozen), and the
# HA controller restarts only when its binary or unit changed.
#
# OS updates: Ubuntu keeps installing security updates by itself, but the
# installer makes needrestart list instead of restart and stops unattended-
# upgrades from rebooting. The operator restarts services (System > Host).
set -euo pipefail

# apt_update [apt-get update args]: DPkg::Lock::Timeout covers only the dpkg
# lock, not the apt lists lock, so another apt (the apt-daily timer) updating
# at the same moment fails "apt-get update" at once. Wait for it (10 s steps,
# up to 15 minutes); any other failure fails at once.
# shellcheck disable=SC2120
apt_update() {
	local out rc=0 waited=0 step="${APT_LOCK_WAIT:-10}" pid
	while :; do
		rc=0
		out=$(apt-get -q -o DPkg::Lock::Timeout=900 update "$@" 2>&1) || rc=$?
		[ -z "$out" ] || printf '%s\n' "$out"
		[ "$rc" -ne 0 ] || return 0
		printf '%s' "$out" | grep -Eq 'Could not get lock|Unable to lock' || return "$rc"
		[ "$waited" -lt 900 ] || return "$rc"
		pid=$(printf '%s' "$out" | sed -n 's/.*held by process \([0-9][0-9]*\).*/\1/p' | head -n 1)
		echo "waiting for another apt process (${pid:+pid $pid: $(ps -o args= -p "$pid" 2>/dev/null || true)})" >&2
		sleep "$step"
		waited=$((waited + step))
	done
}

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LOG=/var/log/easyims-install.log
PORT=8443
LISTEN=""
ASSUME_YES=0
FORCE_OS=0
OBSERVABILITY=1
PORT_SET=0
ANSWERS=""
KEEP_ANSWERS=0
UPGRADE=0
OFFLINE="${EASY_OFFLINE:-0}"
JOB=""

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
  --answers FILE       Unattended: read the answers (JSON) from FILE (implies --yes).
                       Flags win over the file. A file with an owner preseed is
                       shredded once its contents are in place (--keep-answers: not).
  --keep-answers       Do not shred the answer file.
  --upgrade            Only upgrade an installed EasyIMS (refuse a first install); implies --yes.
  --offline            Use only this release directory: the prebuilt Kamailio modules in
                       kamailio/prebuilt, the pyHSS bundle in packaging/pyhss/offline, no GitHub,
                       no PyPI and no third-party package repositories.
  --job ID             Print "EASYJOB progress=N step=TEXT" lines for the node agent (job ID).
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--listen) LISTEN="${2:?--listen needs an address}"; shift 2 ;;
	--port) PORT="${2:?--port needs a number}"; PORT_SET=1; shift 2 ;;
	--answers) ANSWERS="${2:?--answers needs a file}"; ASSUME_YES=1; shift 2 ;;
	--keep-answers) KEEP_ANSWERS=1; shift ;;
	--no-observability) OBSERVABILITY=0; shift ;;
	--yes | -y) ASSUME_YES=1; shift ;;
	--force-os) FORCE_OS=1; shift ;;
	--upgrade) UPGRADE=1; ASSUME_YES=1; shift ;;
	--offline) OFFLINE=1; shift ;;
	--job) JOB="${2:?--job needs an id}"; shift 2 ;;
	-h | --help) usage; exit 0 ;;
	*) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
	esac
done

bold=$(tput bold 2>/dev/null || true)
reset=$(tput sgr0 2>/dev/null || true)
# step prints a heading; with --job it also prints the progress line the node
# agent parses (10 to 95 over the 16 steps of an install, never past 95: the
# agent adds the health gate and the final 100).
STEPS_DONE=0
step() {
	local pct
	printf '%s==>%s %s\n' "$bold" "$reset" "$*"
	echo "==> $*" >>"$LOG"
	STEPS_DONE=$((STEPS_DONE + 1))
	pct=$((10 + STEPS_DONE * 85 / 16))
	[ "$pct" -le 95 ] || pct=95
	[ -z "$JOB" ] || printf 'EASYJOB progress=%d step=%s\n' "$pct" "$*"
}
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
case "$JOB" in *[!A-Za-z0-9]*) die "--job: the id must be letters and digits" ;; esac
if [ "$UPGRADE" -eq 1 ]; then
	[ -x /usr/bin/easyims-api ] && [ -f /etc/easyims/easyims.yaml ] ||
		die "--upgrade: EasyIMS is not installed on this host (run ./install.sh without --upgrade for a first install)"
	exec </dev/null
fi
if [ "$OFFLINE" -eq 1 ]; then export EASY_OFFLINE=1; fi
: >>"$LOG" && chmod 0600 "$LOG"
echo "---- $(date -Is) easyims install $(cat "$HERE/VERSION" 2>/dev/null || echo unknown)" >>"$LOG"

for f in bin/easyims-api bin/easyims-agent bin/easyimsctl bin/easyims-chfgw bin/easyims-mm1 mmtel/easyims-mmtel packaging/mmtel/install-mmtel.sh packaging/mmtel/source.env packaging/answers.sh packaging/sql/bootstrap.sql packaging/etc/easyims.yaml packaging/pyhss/install-pyhss.sh packaging/coredump/setup-coredump.sh kamailio/build-pcscf-modules.sh kamailio/pcscf-location-reset kamailio/scscf-profile-reset kamailio/upstream/UPSTREAM; do
	[ -e "$HERE/$f" ] || die "$f is missing: run this from an extracted release (make dist builds one)"
done

# The answer file (unattended install): read and checked first, so a mistake in
# it stops the install before anything changes. Flags win over the file.
ANS_PRODUCT=easyims
ANS_SUPPORTED="listen port hostname timezone setup_token_sha256 owner_preseed release observability"
ANS_KEEP="$KEEP_ANSWERS"
# shellcheck source=packaging/answers.sh
. "$HERE/packaging/answers.sh"
if [ -n "$ANSWERS" ]; then
	step "Reading the answer file $ANSWERS"
	answers_load "$ANSWERS" || die "the answer file is not usable (nothing was changed)"
	[ -n "$LISTEN" ] || LISTEN="$A_LISTEN"
	if [ "$PORT_SET" -eq 0 ] && [ -n "$A_PORT" ]; then PORT="$A_PORT"; fi
	[ "$A_OBSERVABILITY" != 0 ] || OBSERVABILITY=0
	note "answers: listen=${A_LISTEN:--} port=${A_PORT:--} hostname=${A_HOSTNAME:--} timezone=${A_TIMEZONE:--} setup token hash=$([ -n "$A_TOKEN_SHA" ] && echo yes || echo no) owner preseed=$([ "$A_HAS_PRESEED" = 1 ] && echo yes || echo no)"
fi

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

if [ -n "$ANSWERS" ]; then
	step "Applying the answers (host name, time zone)"
	answers_apply_host || die "setting the host name or the time zone failed (see the messages above)"
fi

# ------------------------------------------------------------- HA pair

# A node of an HA pair (it has a node identity): freeze the pair's roles for
# the upgrade, through the HA controller's control socket. The mode reaches
# the peer with the next heartbeat and is lifted at the end. If the
# controller is not running there is nothing to freeze. A pair the operator
# had already put in maintenance mode stays in it: the upgrade lifts only
# the mode it set. The installer leaves a marker file when it sets the mode, so
# a rerun after an unfinished upgrade (the mode stays on, deliberately) knows
# the mode is its own and lifts it.
HA_NODE=/etc/easyims/node.yaml
HA_SOCK=/run/easyims/ha/control.sock
HA_MAINT=0
HA_MARK=/var/lib/easyims/ha-maintenance-by-install
ha_maintenance() {
	curl -sf --max-time 10 --unix-socket "$HA_SOCK" -X POST -H 'Content-Type: application/json' \
		-d "{\"on\": $1}" http://ha/maintenance >>"$LOG" 2>&1
}
# ha_in_maintenance: the pair is in maintenance mode already (the operator's).
ha_in_maintenance() {
	curl -sf --max-time 10 --unix-socket "$HA_SOCK" http://ha/status 2>>"$LOG" | grep -q '"maintenance": *true'
}
ha_note_on_exit() {
	local rc=$?
	if [ "$rc" -ne 0 ] && [ "$HA_MAINT" -eq 1 ]; then
		{
			echo "install: the HA pair is still in maintenance mode (no automatic failover)."
			echo "  Take it out when done: System > High availability, or just run the installer again."
			echo "  curl --unix-socket $HA_SOCK -X POST -d '{\"on\": false}' http://ha/maintenance"
		} | tee -a "$LOG" >&2 || true
	fi
}
if [ -f "$HA_NODE" ] && [ -S "$HA_SOCK" ]; then
	if ha_in_maintenance; then
		if [ -f "$HA_MARK" ]; then
			step "HA pair: in maintenance mode from an earlier unfinished upgrade (lifted at the end)"
			HA_MAINT=1
		else
			step "HA pair: already in maintenance mode (it stays on after the upgrade)"
		fi
	else
		# Not in maintenance: a leftover marker is stale (the operator lifted it).
		rm -f "$HA_MARK"
		step "HA pair: maintenance mode for the upgrade (roles frozen)"
		ha_maintenance true || die "the HA controller did not accept maintenance mode: fix it (journalctl -u easyims-ha) or stop easyims-ha.service first"
		HA_MAINT=1
		mkdir -p "${HA_MARK%/*}"
		echo "$(date -Is) $(cat "$HERE/VERSION" 2>/dev/null || echo unknown)" >"$HA_MARK"
	fi
fi
# The controller runs the agent binary: restart it only when that or its
# unit changes (a restart is harmless, but there is no reason for one).
ha_fingerprint() { { cat /usr/bin/easyims-agent /etc/systemd/system/easyims-ha.service 2>/dev/null || true; } | sha256sum | cut -d' ' -f1; }
HA_BEFORE=$(ha_fingerprint)
# The helper services EasyIMS renders (the charging gateway, MM1) run its own binaries. An upgrade that replaces
# one restarts it where it runs, so it does not keep the old code (and the host's "outdated libraries" alert).
# On the standby of a pair they do not run; a pair upgrade upgrades the node that serves after the switchover.
HELPERS="easyims-chfgw easyims-mm1"
helper_sum() { { sha256sum "/usr/bin/$1" 2>/dev/null || true; } | cut -d' ' -f1; }
declare -A HELPER_BEFORE=()
for h in $HELPERS; do HELPER_BEFORE[$h]=$(helper_sum "$h"); done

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
# wireguard-tools: wg(8) shows the HA pair link (systemd-networkd runs it).
HOST_PKGS=(mariadb-server redis-server chrony nftables iproute2 iputils-ping traceroute mtr-tiny bind9-dnsutils ca-certificates curl git tcpdump sqlite3 wireguard-tools)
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

# pkg_present PKG: PKG is installed, or an installed package Provides that name
# (on newer Ubuntu a name such as dnsutils is only a virtual/transitional name).
pkg_present() {
	dpkg-query -W -f='${Status}' "$1" 2>/dev/null | grep -Eq '^(install|hold) ok installed$' && return 0
	dpkg-query -W -f='${Status}\t${Provides}\n' 2>/dev/null | awk -F'\t' -v want="$1" '
		$1 ~ /^(install|hold) ok installed$/ {
			n = split($2, a, /, */)
			for (i = 1; i <= n; i++) { sub(/[ \t]*\(.*$/, "", a[i]); if (a[i] == want) { found = 1; exit } }
		}
		END { exit found ? 0 : 1 }'
}
installed() { pkg_present "$1"; }
# have_pkgs PKG...: every one is installed (offline, nothing then needs the archive).
have_pkgs() { local p; for p in "$@"; do installed "$p" || return 1; done; }
newly=()
for p in "${IMS_PKGS[@]}"; do installed "$p" || newly+=("$p"); done

step "Installing host services (MariaDB, Redis, chrony, nftables)"
host_pkgs_present=0
if [ "$OFFLINE" -eq 1 ] && have_pkgs "${HOST_PKGS[@]}"; then
	host_pkgs_present=1
	note "offline: the host packages are installed"
else
	run apt_update
fi
[ "$host_pkgs_present" -eq 1 ] || run "${APT[@]}" install "${HOST_PKGS[@]}"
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
if [ "$OFFLINE" -eq 1 ] && [ "${#newly[@]}" -eq 0 ]; then
	note "offline: the IMS packages are installed"
else
	# Offline, a package that is missing comes from Ubuntu's own archive only.
	[ "$host_pkgs_present" -eq 0 ] || run apt_update
	run "${APT[@]}" install "${IMS_PKGS[@]}"
fi
rm -f "$policy"
trap - EXIT
trap ha_note_on_exit EXIT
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
# A release pushed to a node carries them prebuilt (kamailio/prebuilt): used when
# they were compiled against the kamailio package installed here.
run env EASY_PREBUILT_DIR="$HERE/kamailio/prebuilt" bash "$HERE/kamailio/build-pcscf-modules.sh"

# Dynamic routing (OSPF/BGP, ADR-0023): FRR and its exporter, stopped until
# routing is turned on in Network, Dynamic routing.
step "Installing FRR (dynamic routing, off until set up)"
run bash "$HERE/packaging/frr/install-frr.sh"

step "Installing pyHSS"
run env EASY_PREBUILT_DIR="$HERE/packaging/pyhss/offline" bash "$HERE/packaging/pyhss/install-pyhss.sh"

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
run install -m 0755 "$HERE"/bin/easyims-api "$HERE"/bin/easyims-agent "$HERE"/bin/easyimsctl "$HERE"/bin/easyims-chfgw "$HERE"/bin/easyims-mm1 /usr/bin/
run install -m 0644 "$HERE"/packaging/systemd/*.service "$HERE"/packaging/systemd/*.timer /etc/systemd/system/
# The MMTel server (easyims-mmtel) is built from EasyCore-MMTel at the pinned tag (ADR-0047). The installer, the pin
# and the bundled build stay here, where EasyManager's upgrade of the component runs the installer from. The build
# is not redone for an unchanged pin, and a newer patch tag of the same schema is kept; a restart happens only when
# the binary changes and the service runs. With no route to the repository the bundled build is installed.
step "Installing the MMTel server"
run install -d -m 0755 /usr/lib/easyims/mmtel-installer
run install -m 0755 "$HERE"/packaging/mmtel/install-mmtel.sh "$HERE"/mmtel/easyims-mmtel /usr/lib/easyims/mmtel-installer/
run install -m 0644 "$HERE"/packaging/mmtel/source.env /usr/lib/easyims/mmtel-installer/
run /usr/lib/easyims/mmtel-installer/install-mmtel.sh
# What it did (built from the repository, unchanged, or the bundled build when offline), for the job's log.
grep '^mmtel: ' "$LOG" | grep -v '^mmtel: \[' | tail -n 1 | sed 's/^/    /' || true
run install -d -m 0750 -o root -g easyims /etc/easyims
run install -d -m 0700 /etc/easyims/credentials
# The release keys a pushed release is verified against (docs/guides/upgrade.md): empty until one is put there.
run install -d -m 0755 -o root -g easyims /etc/easyims/release-keys.d
# Full and subscriber backups (root only; see docs/guides/backup-and-restore.md).
run install -d -m 0700 /var/lib/easyims-backups
# Release jobs (root) once left state.json 0600; the API user must read it (EasyCore-HA v0.5.7 writes 0644).
if [ -f /var/lib/easyims/releases/state.json ]; then
	run chmod 0644 /var/lib/easyims/releases/state.json
fi
if [ -n "$ANSWERS" ]; then
	# The setup token hash and the owner preseed go where the (unprivileged) API
	# reads them; the answer file and cloud-init's copies are shredded.
	step "Leaving the preseeded setup token hash and owner preseed for the API"
	run install -d -m 0750 -o easyims -g easyims /var/lib/easyims
	answers_install_secrets "$ANSWERS" /var/lib/easyims easyims:easyims || die "could not leave the preseeded secrets for the API"
	if [ "$KEEP_ANSWERS" -eq 1 ] && [ "$A_HAS_PRESEED" = 1 ]; then note "--keep-answers: the answer file (with the verifier) is kept: delete it yourself"; fi
fi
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
# Without a binlog entry: the database and its local account are created on
# each node by its own install. On the standby of an HA pair a logged write
# (root is not held back by read_only) is an errant GTID under this node's
# server_id, and the next replicated event stops replication (strict GTID
# mode): every upgrade of the standby would end in an archive and a re-seed.
run sh -c "mariadb --init-command='SET SESSION sql_log_bin=0' < '$HERE/packaging/sql/bootstrap.sql'"

# Monitoring goes in before EasyIMS (re)starts: it adds the easyims account
# to the grafana group, which the API needs to reach Grafana's socket.
if [ "$OBSERVABILITY" -eq 1 ] && [ -f "$HERE/packaging/observability/install-observability.sh" ]; then
	step "Installing Prometheus and Grafana"
	run bash "$HERE/packaging/observability/install-observability.sh"
fi
run systemctl daemon-reload
run systemctl enable easyims-net-guard.service easyims-firewall.service easyims-host-guard.service easyims-agent.service easyims-api.service easyims-ha.service
run systemctl restart easyims-agent.service
run systemctl restart easyims-api.service
for h in $HELPERS; do
	if [ -n "${HELPER_BEFORE[$h]}" ] && [ "$(helper_sum "$h")" != "${HELPER_BEFORE[$h]}" ] && systemctl is-active --quiet "$h.service"; then
		run systemctl try-restart "$h.service"
	fi
done
# The HA controller (only on a node of a pair: the unit's condition) keeps
# running through an upgrade unless its binary or unit changed.
if [ -f "$HA_NODE" ]; then
	if ! systemctl is-active --quiet easyims-ha.service; then
		run systemctl start easyims-ha.service
	elif [ "$(ha_fingerprint)" != "$HA_BEFORE" ]; then
		run systemctl restart easyims-ha.service
	else
		note "HA controller unchanged: left running"
	fi
	# The standby keeps its files rendered from the replicated data (the
	# service skips itself on the active node).
	run systemctl enable --now easyims-ha-render.timer
fi

# ------------------------------------------------------------------- finish

# A node of an HA pair may be the standby, whose API runs in standby mode and
# answers 503 on everything but the standby page, /healthz and /api/v1/ha/*:
# there /api/v1/ha/role (served in both modes, no sign-in) says it is up.
ready_path=/api/v1/setup/status
[ -f "$HA_NODE" ] && ready_path=/api/v1/ha/role
step "Waiting for the web UI"
for _ in $(seq 1 60); do
	if curl -sk --max-time 2 -o /dev/null -w '%{http_code}' "https://$listen$ready_path" 2>/dev/null | grep -q '^200$'; then
		ready=1
		break
	fi
	sleep 1
done
[ "${ready:-0}" -eq 1 ] || die "the web UI did not come up: journalctl -u easyims-api -u easyims-agent"

# Lift the HA pair's maintenance mode (the controller may have restarted:
# wait for its socket).
if [ "$HA_MAINT" -eq 1 ]; then
	step "HA pair: leaving maintenance mode"
	for _ in $(seq 1 30); do
		[ -S "$HA_SOCK" ] && ha_maintenance false && { HA_MAINT=0; rm -f "$HA_MARK"; break; }
		sleep 1
	done
	[ "$HA_MAINT" -eq 0 ] || die "could not take the HA pair out of maintenance mode"
fi

echo
echo "${bold}EasyIMS is installed.${reset}"
echo "  Web UI:  $url"
token=/var/lib/easyims/setup-token
if [ -e "$HA_NODE" ]; then
	# A node of an HA pair: its users are the pair's (replicated from the
	# active node), and a standby's setup token is stale. Never print it.
	echo "  This node is part of an HA pair: sign in with the pair's users."
elif [ -s /var/lib/easyims/setup-token.sha256 ]; then
	echo "  Setup token: preseeded by the answer file (only its hash is on this node)."
elif [ -s "$token" ]; then
	echo "  Setup token (enter it in the web UI to create the first administrator):"
	echo "           $(cat "$token")"
	echo "  It is also in $token and is removed once the administrator exists."
fi
echo "  The browser warns about the certificate until you trust the appliance CA:"
echo "  download it from System > Certificate after signing in."
echo "  Install log: $LOG"
echo "  Moving from another EasyIMS? Restore its full backup: easyimsctl backup restore FILE"
echo "  (or create an administrator and use System > Backup & restore)."
