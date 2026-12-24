#!/usr/bin/env bash
# Installs FRR (with frr-reload.py) and prometheus-frr-exporter from the
# Ubuntu archive for dynamic routing (ADR-0023), stopped and disabled: the
# Network page's Dynamic routing tab writes their configuration and starts
# them, inside a confirm-or-rollback network change, when routing is on.
# An FRR that was already installed is left as it is (the tab shows it as
# not managed by EasyIMS until routing is set up there).
# Usage (root): install-frr.sh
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
export DEBIAN_FRONTEND=noninteractive
APT=(apt-get -y -q -o DPkg::Lock::Timeout=900 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold --no-install-recommends)
pkgs=(frr frr-pythontools prometheus-frr-exporter)

# Prometheus's frr job reads its targets from this file; the network change
# that turns routing on or off rewrites it.
targets=/etc/prometheus/easyims-frr-targets.json
if [ ! -e "$targets" ]; then
	install -d -m 0755 /etc/prometheus
	printf '[]\n' >"$targets" && chmod 0644 "$targets"
fi

installed() { dpkg-query -W -f='${Status}' "$1" 2>/dev/null | grep -q '^install ok installed$'; }
newly=()
for p in "${pkgs[@]}"; do installed "$p" || newly+=("$p"); done
if [ ${#newly[@]} -eq 0 ]; then
	echo "FRR and its exporter are installed"
	exit 0
fi

# The services must not start with the stock configuration.
policy=/usr/sbin/policy-rc.d
if [ ! -e "$policy" ]; then
	printf '#!/bin/sh\nexit 101\n' >"$policy" && chmod 0755 "$policy"
	trap 'rm -f "$policy"' EXIT
fi
apt_update
"${APT[@]}" install "${newly[@]}"
for p in "${newly[@]}"; do
	case "$p" in
	frr) systemctl disable --now frr.service ;;
	prometheus-frr-exporter) systemctl disable --now prometheus-frr-exporter.service ;;
	esac
done
echo "installed ${newly[*]} (stopped until dynamic routing is turned on)"
