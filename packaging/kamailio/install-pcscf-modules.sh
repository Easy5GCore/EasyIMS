#!/bin/sh
# Installs the P-CSCF table reset and, when they were built for the kamailio
# package installed here, EasyIMS's P-CSCF modules; then holds the kamailio
# packages so an upgrade cannot leave modules the core refuses.
# Usage: install-pcscf-modules.sh <dir holding pcscf-location-reset and,
#        optionally, the build output (modules/, mysql/, BUILD_INFO)>
set -eu
src=${1:?usage: install-pcscf-modules.sh <dir>}
dst=/usr/lib/easyims/kamailio
install -d -m 0755 "$dst"
install -m 0755 "$src/pcscf-location-reset" "$dst/pcscf-location-reset"
[ -f "$src/BUILD_INFO" ] || { echo "P-CSCF modules: not in this bundle, Ubuntu's stay in use"; exit 0; }
want=$(sed -n 's/^kamailio_deb=//p' "$src/BUILD_INFO")
have=$(dpkg-query -W -f='${Version}' kamailio 2>/dev/null || true)
if [ "$have" != "$want" ]; then
	echo "P-CSCF modules: built for kamailio $want, $have is installed: not installed, Ubuntu's stay in use" >&2
	exit 0
fi
(cd "$src" && sed -n 's/^\([0-9a-f]\{64\}  .*\)$/\1/p' BUILD_INFO | sha256sum -c --quiet) || { echo "P-CSCF modules: checksum mismatch" >&2; exit 1; }
# All four or none: they share structures, so mixing builds would crash.
tmp=$(mktemp -d "$dst/.new.XXXXXX")
install -d -m 0755 "$tmp/modules" "$tmp/mysql"
install -m 0644 "$src"/modules/*.so "$tmp/modules/"
install -m 0644 "$src"/mysql/*.sql "$tmp/mysql/"
install -m 0644 "$src/BUILD_INFO" "$tmp/BUILD_INFO"
rm -rf "$dst/old"
[ -d "$dst/modules" ] && mkdir -p "$dst/old" && mv "$dst/modules" "$dst/mysql" "$dst/BUILD_INFO" "$dst/old/" 2>/dev/null || true
mv "$tmp/modules" "$tmp/mysql" "$tmp/BUILD_INFO" "$dst/"
rm -rf "$tmp" "$dst/old"
# Status is "install ok installed", or "hold ok installed" once held.
pkgs=$(dpkg-query -W -f='${Package} ${Status}\n' 'kamailio*' | awk '/ ok installed$/ {print $1}')
[ -z "$pkgs" ] || apt-mark hold $pkgs >/dev/null
echo "P-CSCF modules: installed ($(sed -n 's/^upstream_pin=//p' "$dst/BUILD_INFO" | cut -c1-10)), kamailio packages held at $have"
