#!/usr/bin/env bash
# Install the EasyIMS monitoring stack (ADR-0019): Prometheus, promtool, the
# node, MariaDB and Redis exporters from Ubuntu, and Grafana OSS from Grafana
# Labs' APT repository (signing key checked against a pinned fingerprint,
# held at one major version).
#
# Everything listens on 127.0.0.1 or, for Grafana, on a Unix socket that
# only the grafana group can open; EasyIMS serves Grafana at /grafana/
# behind its own login. Packages start with their defaults (all interfaces,
# Grafana's login form), so no service is started during installation: the
# loopback-only options below are written first.
#
# The site's own settings (scrape targets, retention, ports, dashboards) are
# written by every IMS deployment from IMS setup → Services → Monitoring.
# This script writes the same files for the default settings, and keeps
# any file a deployment already wrote.
#
# Usage: sudo packaging/observability/install-observability.sh
# Safe to run again: it installs what is missing and restarts the services.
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

GRAFANA_MAJOR="13"
GRAFANA_REPO="https://apt.grafana.com"
GRAFANA_KEY_URL="https://apt.grafana.com/gpg.key"
# Grafana Labs' repository signing key (primary key fingerprint).
GRAFANA_KEY_FPR="B53AE77BADB630A683046005963FA27710458545"
KEYRING="/etc/apt/keyrings/grafana.gpg"
SOURCES="/etc/apt/sources.list.d/grafana.sources"
PREFS="/etc/apt/preferences.d/easyims-grafana"
# Versions the dashboards were checked against (major.minor); others work
# but are reported.
VERIFIED="prometheus=2.53 prometheus-node-exporter=1.10 prometheus-mysqld-exporter=0.18 prometheus-redis-exporter=1.81 grafana=13.4"

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BOOT="$HERE/bootstrap"
UNITS=(prometheus-node-exporter prometheus-mysqld-exporter prometheus-redis-exporter prometheus grafana-server)

die() { echo "install-observability: $*" >&2; exit 1; }
say() { echo "install-observability: $*"; }
[ "$(id -u)" -eq 0 ] || die "run as root"
[ -d "$BOOT" ] || die "missing $BOOT"

export DEBIAN_FRONTEND=noninteractive

# --- Keep packages from starting their daemons while installing ----------
# deb-systemd-invoke and invoke-rc.d honour policy-rc.d; exit 101 means
# "action not allowed".
POLICY="/usr/sbin/policy-rc.d"
policy_saved=""
restore_policy() {
	if [ -n "$policy_saved" ]; then
		mv -f "$policy_saved" "$POLICY"
	else
		rm -f "$POLICY"
	fi
}
if [ -e "$POLICY" ]; then
	policy_saved="$POLICY.easyims-saved.$$"
	cp -p "$POLICY" "$policy_saved"
fi
trap restore_policy EXIT
printf '#!/bin/sh\n# install-observability.sh: no service starts during installation.\nexit 101\n' > "$POLICY"
chmod 0755 "$POLICY"

# Offline (a release pushed to a node, install.sh --offline): the packages are
# there already; no key, no repository, no package index is fetched.
offline_pkgs=(prometheus promtool prometheus-node-exporter prometheus-mysqld-exporter prometheus-redis-exporter grafana)
offline_have=0
if [ "${EASY_OFFLINE:-0}" = 1 ]; then
	offline_have=1
	for p in "${offline_pkgs[@]}"; do
		dpkg-query -W -f='${Status}' "$p" 2>/dev/null | grep -q '^install ok installed$' || offline_have=0
	done
fi
if [ "$offline_have" -eq 1 ]; then
	say "offline: Prometheus, the exporters and Grafana are installed"
else
# --- Grafana Labs repository ------------------------------------------------
apt-get -o DPkg::Lock::Timeout=900 install -y --no-install-recommends ca-certificates curl gnupg >/dev/null

# primary_fprs FILE: the primary key fingerprints in a key file, one per line.
primary_fprs() {
	gpg --batch --quiet --no-default-keyring --show-keys --with-colons "$1" 2>/dev/null |
		awk -F: '$1 == "pub" { want = 1; next } $1 == "fpr" && want { print $10; want = 0 }'
}

if [ ! -s "$KEYRING" ] || [ "$(primary_fprs "$KEYRING")" != "$GRAFANA_KEY_FPR" ]; then
	work="$(mktemp -d)"
	curl -fsSL --proto '=https' --tlsv1.2 -o "$work/gpg.key" "$GRAFANA_KEY_URL" || die "cannot download $GRAFANA_KEY_URL"
	got="$(primary_fprs "$work/gpg.key")"
	[ "$got" = "$GRAFANA_KEY_FPR" ] || die "Grafana signing key fingerprint is '${got//$'\n'/ }', expected $GRAFANA_KEY_FPR"
	install -d -m 0755 /etc/apt/keyrings
	gpg --batch --yes --dearmor -o "$work/grafana.gpg" "$work/gpg.key"
	install -m 0644 -o root -g root "$work/grafana.gpg" "$KEYRING"
	rm -rf "$work"
	say "Grafana signing key $GRAFANA_KEY_FPR installed"
fi

cat > "$SOURCES" <<EOF
# Grafana OSS for EasyIMS (install-observability.sh).
Types: deb
URIs: $GRAFANA_REPO
Suites: stable
Components: main
Signed-By: $KEYRING
EOF
cat > "$PREFS" <<EOF
# EasyIMS (install-observability.sh): Grafana stays on major version
# $GRAFANA_MAJOR, which the dashboards and grafana.ini are made for, and no
# other package is taken from Grafana's repository unless asked for.
Package: grafana
Pin: version $GRAFANA_MAJOR.*
Pin-Priority: 1001

Package: *
Pin: origin apt.grafana.com
Pin-Priority: 100
EOF
chmod 0644 "$SOURCES" "$PREFS"

apt_update -qq

# --- Packages ------------------------------------------------------------------
pkgs=(prometheus promtool prometheus-node-exporter prometheus-mysqld-exporter prometheus-redis-exporter grafana)
for p in "${pkgs[@]}"; do
	cand="$(apt-cache policy "$p" | awk '/Candidate:/ { print $2 }')"
	[ -n "$cand" ] && [ "$cand" != "(none)" ] || die "package $p is not available from the configured APT sources"
done
case "$(apt-cache policy grafana | awk '/Candidate:/ { print $2 }')" in
"$GRAFANA_MAJOR".*) ;;
*) die "no Grafana $GRAFANA_MAJOR.x in $GRAFANA_REPO" ;;
esac
apt-get -o DPkg::Lock::Timeout=900 install -y --no-install-recommends "${pkgs[@]}" >/dev/null
say "installed: $(dpkg-query -W -f='${Package} ${Version}, ' "${pkgs[@]}" | sed 's/, $//')"

for v in $VERIFIED; do
	p="${v%%=*}"
	want="${v#*=}"
	have="$(dpkg-query -W -f='${Version}' "$p" 2>/dev/null || true)"
	case "$have" in
	"$want" | "$want".* | "$want"-* | "$want"+*) ;;
	*) say "note: $p $have is installed; the dashboards were checked with $want" ;;
	esac
done

fi

# --- Configuration until the first IMS deployment -------------------------------
# put FILE MODE GROUP: install the bootstrap copy of FILE unless a
# deployment already wrote it (it says "Generated by EasyIMS").
put() {
	local dst="$1" mode="$2" group="$3"
	local src="$BOOT$dst"
	[ -f "$src" ] || die "missing $src"
	if [ -f "$dst" ] && grep -q "Generated by EasyIMS" "$dst"; then
		chown "root:$group" "$dst"
		chmod "$mode" "$dst"
		return
	fi
	install -D -m "$mode" -o root -g "$group" "$src" "$dst"
	say "wrote $dst"
}
put /etc/default/prometheus 0644 root
put /etc/default/prometheus-node-exporter 0644 root
put /etc/default/prometheus-mysqld-exporter 0640 prometheus
put /etc/default/prometheus-redis-exporter 0644 root
put /etc/prometheus/mysqld-exporter.cnf 0640 prometheus
put /etc/prometheus/prometheus.yml 0644 root
put /etc/grafana/grafana.ini 0640 grafana
install -d -m 0755 -o root -g grafana /etc/grafana/provisioning/datasources /etc/grafana/provisioning/dashboards
# Grafana's package resets /etc/grafana to root:grafana, directories 0755 and
# files 0640 on every upgrade; EasyIMS uses the same.
install -d -m 0755 -o root -g grafana /etc/grafana/dashboards /etc/grafana/dashboards/easyims

# The MariaDB exporter signs in as "prometheus" over the socket, without a
# password (unix_socket authentication) and without privileges: it reads
# only SHOW GLOBAL STATUS and SHOW GLOBAL VARIABLES.
if command -v mariadb >/dev/null && systemctl is-active --quiet mariadb; then
	# Not binary-logged: each node of an HA pair creates its own account,
	# and a logged write on a standby is an errant transaction.
	mariadb --protocol=socket --init-command='SET SESSION sql_log_bin=0' -e "CREATE USER IF NOT EXISTS 'prometheus'@'localhost' IDENTIFIED VIA unix_socket;"
	say "MariaDB account prometheus@localhost (unix_socket, no privileges) is in place"
else
	say "note: MariaDB is not running; create the exporter account later with:"
	say "  mariadb -e \"CREATE USER IF NOT EXISTS 'prometheus'@'localhost' IDENTIFIED VIA unix_socket;\""
fi

# easyims-api reaches Grafana's socket through the grafana group.
if id easyims >/dev/null 2>&1; then
	if ! id -nG easyims | tr ' ' '\n' | grep -qx grafana; then
		usermod -aG grafana easyims
		say "added easyims to the grafana group; restart easyims-api.service to apply"
	fi
else
	say "note: no easyims user yet; run 'usermod -aG grafana easyims' after installing EasyIMS"
fi

# --- Start -------------------------------------------------------------------
restore_policy
policy_saved=""
trap - EXIT

systemctl daemon-reload
for u in "${UNITS[@]}"; do
	systemctl enable --quiet "$u.service"
	systemctl restart "$u.service"
done

prom_port="$(sed -n 's/.*--web.listen-address=127\.0\.0\.1:\([0-9]*\).*/\1/p' /etc/default/prometheus | head -n1)"
prom_port="${prom_port:-9090}"
ok=0
for _ in $(seq 1 30); do
	if curl -fsS -o /dev/null "http://127.0.0.1:$prom_port/-/ready"; then
		ok=1
		break
	fi
	sleep 1
done
[ "$ok" -eq 1 ] || die "Prometheus is not ready on 127.0.0.1:$prom_port (journalctl -u prometheus)"

sock="$(sed -n 's/^socket *= *//p' /etc/grafana/grafana.ini | head -n1)"
ok=0
for _ in $(seq 1 120); do
	if [ -S "$sock" ] && curl -fsS -o /dev/null --unix-socket "$sock" http://localhost/grafana/api/health; then
		ok=1
		break
	fi
	sleep 1
done
[ "$ok" -eq 1 ] || die "Grafana is not answering on $sock (journalctl -u grafana-server)"

# Nothing of the stack may listen beyond loopback.
open="$(ss -Hltnp 2>/dev/null | awk '$4 !~ /^(127\.|\[::1\]|\[::ffff:127\.)/' | grep -E '"(prometheus[^"]*|grafana)"' || true)"
[ -z "$open" ] || die "listening beyond loopback: $open"

say "Prometheus is ready on 127.0.0.1:$prom_port, Grafana on $sock"
say "next: deploy the IMS (IMS setup → Deploy) to write the scrape targets and dashboards"
