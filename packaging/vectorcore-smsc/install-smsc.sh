#!/usr/bin/env bash
# Installs EasyIMS's SMSC (VectorCore SMSC, ADR-0027) built by build.sh:
# the binary, its system account and its configuration directory. Run as
# root by install.sh and scripts/dev-deploy.sh. EasyIMS writes the
# configuration and the unit, and starts the SMSC, when SMS is deployed.
#
# usage: install-smsc.sh <binary>
set -euo pipefail
bin=${1:?usage: install-smsc.sh <binary>}
[ "$(id -u)" -eq 0 ] || { echo "SMSC: run as root" >&2; exit 1; }
"$bin" -v >/dev/null || { echo "SMSC: $bin does not run" >&2; exit 1; }
getent group vectorcore-smsc >/dev/null || groupadd --system vectorcore-smsc
getent passwd vectorcore-smsc >/dev/null ||
	useradd --system --gid vectorcore-smsc --home-dir /var/lib/vectorcore-smsc --shell /usr/sbin/nologin vectorcore-smsc
install -d -m 0755 /usr/lib/easyims/bin
install -d -m 0750 -o root -g vectorcore-smsc /etc/vectorcore-smsc
# An unchanged binary is left alone, so an upgrade that doesn't change the
# SMSC doesn't restart it. A running SMSC keeps the old binary until it
# restarts, so a changed one is restarted.
if cmp -s "$bin" /usr/lib/easyims/bin/vectorcore-smsc; then
	echo "SMSC: unchanged, not restarted"
else
	install -m 0755 "$bin" /usr/lib/easyims/bin/vectorcore-smsc.new
	mv -f /usr/lib/easyims/bin/vectorcore-smsc.new /usr/lib/easyims/bin/vectorcore-smsc
	if systemctl is-active --quiet vectorcore-smsc.service; then
		systemctl restart vectorcore-smsc.service
	fi
fi
echo "SMSC: installed $(/usr/lib/easyims/bin/vectorcore-smsc -v)"
