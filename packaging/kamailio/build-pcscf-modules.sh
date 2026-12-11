#!/usr/bin/env bash
# Builds the P-CSCF's Kamailio IMS modules (ims_ipsec_pcscf, ims_usrloc_pcscf,
# ims_registrar_pcscf, ims_qos) from upstream master sources, inside the
# Kamailio source package Ubuntu ships, so they load into Ubuntu's core:
# Kamailio refuses a module whose version string or compile flags differ.
# Why: see packaging/kamailio/README.md. Needs Docker on the build machine
# only; the appliance never does.
# patches/ adapts master's sources to the older core (applied in order).
# Output: build/kamailio-pcscf/{modules/*.so,mysql/*.sql,BUILD_INFO}
set -euo pipefail
KAM_DEB=${KAM_DEB:-6.0.5-1ubuntu1}
PIN=${PIN:-d19465636a210b99a6fdd19a6826d2105ec72255}
IMAGE=${IMAGE:-ubuntu:26.04}
MODS="ims_ipsec_pcscf ims_usrloc_pcscf ims_registrar_pcscf ims_qos"
cd "$(dirname "$0")/../.."
out=build/kamailio-pcscf
mkdir -p build
work=$(mktemp -d -p "$PWD/build" .kamailio-work.XXXXXX) # a full package build: GBs, keep it off tmpfs
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/up" "$work/out"
curl -fsSL "https://github.com/kamailio/kamailio/archive/$PIN.tar.gz" |
	tar -xz -C "$work/up" --strip-components=1 --wildcards '*/src/modules/ims_*' '*/utils/kamctl/mysql/ims_usrloc_pcscf-create.sql'
docker run --rm -v "$work/up:/up:ro" -v "$PWD/packaging/kamailio/patches:/patches:ro" -v "$work/out:/out" -e KAM_DEB="$KAM_DEB" -e MODS="$MODS" "$IMAGE" bash -euo pipefail -c '
	export DEBIAN_FRONTEND=noninteractive
	sed -i "s/^Types: deb$/Types: deb deb-src/" /etc/apt/sources.list.d/ubuntu.sources
	apt-get update -qq
	apt-get install -y -qq dpkg-dev build-essential >/dev/null
	apt-get build-dep -y -qq "kamailio=$KAM_DEB" >/dev/null
	cd /tmp && apt-get source -qq "kamailio=$KAM_DEB" >/dev/null 2>&1
	src=$(ls -d /tmp/kamailio-*/ | head -1)
	for m in $MODS; do
		rm -f "$src"/src/modules/$m/*.c "$src"/src/modules/$m/*.h
		cp /up/src/modules/$m/*.c /up/src/modules/$m/*.h "$src"/src/modules/$m/
	done
	cd "$src"
	# Compatibility of master sources with the older core and cdp headers.
	for p in /patches/*.patch; do [ -e "$p" ] && patch -p1 --forward < "$p" >/dev/null; done
	DEB_BUILD_OPTIONS="nocheck parallel=$(nproc)" dpkg-buildpackage -b -uc -us >/tmp/build.log 2>&1 || { tail -60 /tmp/build.log; exit 1; }
	mkdir -p /out/modules /out/mysql
	for m in $MODS; do install -m 0644 debian/kamailio-ims-modules/usr/lib/*/kamailio/modules/$m.so /out/modules/; done
	install -m 0644 /up/utils/kamctl/mysql/ims_usrloc_pcscf-create.sql /out/mysql/
	debian/kamailio/usr/sbin/kamailio -v | head -2 > /out/core-version
'
{
	echo "kamailio_deb=$KAM_DEB"
	echo "upstream_pin=$PIN"
	echo "modules=$MODS"
	echo "patches=$(cd packaging/kamailio/patches 2>/dev/null && ls *.patch 2>/dev/null | tr '\n' ' ')"
	echo "built=$(date -u +%FT%TZ)"
	sed 's/^/core: /' "$work/out/core-version"
	(cd "$work/out" && sha256sum modules/*.so mysql/*.sql)
} > "$work/out/BUILD_INFO"
rm -f "$work/out/core-version"
rm -rf "$out" && mkdir -p "$(dirname "$out")" && cp -a "$work/out" "$out"
cat "$out/BUILD_INFO"
