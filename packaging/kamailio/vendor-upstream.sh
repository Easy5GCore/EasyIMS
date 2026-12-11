#!/usr/bin/env bash
# Development tool: refreshes packaging/kamailio/upstream from Kamailio's
# repository at PIN (the .c/.h of the four P-CSCF modules and the
# pcscf_location schema). The installer builds the modules from these files
# on the target (build-pcscf-modules.sh); nothing is downloaded from GitHub
# at install time. After a refresh: check patches/ still apply, rebuild on
# the dev VM, run the VoLTE tests.
set -euo pipefail
PIN=${1:?usage: vendor-upstream.sh <kamailio commit>}
MODS="ims_ipsec_pcscf ims_usrloc_pcscf ims_registrar_pcscf ims_qos"
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
curl -fsSL "https://github.com/kamailio/kamailio/archive/$PIN.tar.gz" | tar -xz -C "$tmp" --strip-components=1 \
	--wildcards '*/src/modules/ims_*' '*/utils/kamctl/mysql/ims_usrloc_pcscf-create.sql'
new=upstream.new
rm -rf -- "$new" && mkdir -p "$new/utils/kamctl/mysql"
for m in $MODS; do
	mkdir -p "$new/src/modules/$m"
	cp "$tmp/src/modules/$m"/*.c "$tmp/src/modules/$m"/*.h "$new/src/modules/$m/"
done
cp "$tmp/utils/kamctl/mysql/ims_usrloc_pcscf-create.sql" "$new/utils/kamctl/mysql/"
{
	echo "pin=$PIN"
	echo "source=https://github.com/kamailio/kamailio/tree/$PIN"
	echo "vendored=$(date -u +%F)"
	echo "modules=$MODS"
} >"$new/UPSTREAM"
rm -rf -- upstream && mv "$new" upstream
du -sh upstream
