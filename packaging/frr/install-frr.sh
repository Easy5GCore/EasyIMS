#!/usr/bin/env bash
# Installs FRR (with frr-reload.py) and prometheus-frr-exporter from the
# Ubuntu archive for dynamic routing (ADR-0023), stopped and disabled: the
# Network page's Dynamic routing tab writes their configuration and starts
# them, inside a confirm-or-rollback network change, when routing is on.
# An FRR that was already installed is left as it is (the tab shows it as
# not managed by EasyIMS until routing is set up there).
# Usage (root): install-frr.sh
set -euo pipefail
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
apt-get -q -o DPkg::Lock::Timeout=900 update
"${APT[@]}" install "${newly[@]}"
for p in "${newly[@]}"; do
	case "$p" in
	frr) systemctl disable --now frr.service ;;
	prometheus-frr-exporter) systemctl disable --now prometheus-frr-exporter.service ;;
	esac
done
echo "installed ${newly[*]} (stopped until dynamic routing is turned on)"
