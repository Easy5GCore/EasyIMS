#!/usr/bin/env bash
# Installs EasyIMS's MMSC (VectorCore MMSC, ADR-0030) built by build.sh:
# the binary, its system account and its configuration directory. Run as
# root by install.sh and scripts/dev-deploy.sh. EasyIMS writes the
# configuration and the unit, and starts the MMSC, when MMS is deployed.
#
# usage: install-mmsc.sh <binary>
set -euo pipefail
bin=${1:?usage: install-mmsc.sh <binary>}
[ "$(id -u)" -eq 0 ] || { echo "MMSC: run as root" >&2; exit 1; }
"$bin" -v >/dev/null || { echo "MMSC: $bin does not run" >&2; exit 1; }
getent group vectorcore-mmsc >/dev/null || groupadd --system vectorcore-mmsc
getent passwd vectorcore-mmsc >/dev/null ||
	useradd --system --gid vectorcore-mmsc --home-dir /var/lib/vectorcore-mmsc --shell /usr/sbin/nologin vectorcore-mmsc
install -d -m 0755 /usr/lib/easyims/bin
install -d -m 0750 -o root -g vectorcore-mmsc /etc/vectorcore-mmsc
# An unchanged binary is left alone, so an upgrade that doesn't change the
# MMSC doesn't restart it. A running MMSC keeps the old binary until it
# restarts, so a changed one is restarted.
if cmp -s "$bin" /usr/lib/easyims/bin/vectorcore-mmsc; then
	echo "MMSC: unchanged, not restarted"
else
	install -m 0755 "$bin" /usr/lib/easyims/bin/vectorcore-mmsc.new
	mv -f /usr/lib/easyims/bin/vectorcore-mmsc.new /usr/lib/easyims/bin/vectorcore-mmsc
	if systemctl is-active --quiet vectorcore-mmsc.service; then
		systemctl restart vectorcore-mmsc.service
	fi
fi
echo "MMSC: installed VectorCore MMSC $(/usr/lib/easyims/bin/vectorcore-mmsc -v)"
