#!/usr/bin/env bash
# Builds EasyIMS's Kamailio modules on this host and installs them to
# /usr/lib/easyims/kamailio. Run as root by the installer (install.sh) and by
# scripts/dev-deploy.sh; why: packaging/kamailio/README.md.
#
# The core refuses a module whose version string or compile flags differ from
# its own, so the modules are compiled inside Ubuntu's source package of the
# kamailio version installed here, configured the way Ubuntu's debian/rules
# configures it. The P-CSCF modules' sources are replaced by the vendored
# upstream ones (upstream/); the others are Ubuntu's. patches/ apply to both.
#
# Build dependencies are installed for the build and purged after it (only
# the packages this run added). Nothing is rebuilt when the installed result
# already matches the kamailio version and the inputs.
#
#   build-pcscf-modules.sh [--print-id] [--export DIR]
#     --print-id    print the build id these sources and patches make (what
#                   "make dist OFFLINE=1" looks for in the prebuilt directory);
#                   changes nothing, needs no root.
#     --export DIR  build (nothing is installed here, nothing restarted) and write
#                   DIR/<build id>.tar.gz with .sha256, .pkgs (the run-time
#                   packages the modules need) and .kamailio (the kamailio
#                   package version they were compiled against): the prebuilt
#                   modules a release carries. Run it on an Ubuntu 26.04 builder
#                   that has the same kamailio package as the nodes.
#
# A release pushed to a node (install.sh --upgrade --offline) carries that bundle
# in kamailio/prebuilt (EASY_PREBUILT_DIR). It is used when its build id matches
# these sources AND the kamailio package installed here is the one it was
# compiled against (a module built for another kamailio would be refused by the
# core). A mismatch builds from source (needs the Ubuntu source archive), except
# with EASY_OFFLINE=1: then the script stops with the reason instead.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
dst=/usr/lib/easyims/kamailio
work=/var/lib/easyims/build/kamailio
srclist=/etc/apt/sources.list.d/easyims-kamailio-src.sources
# From upstream/ (IPsec fixes) ...
VENDORED="ims_ipsec_pcscf ims_usrloc_pcscf ims_registrar_pcscf ims_qos"
# ... and Ubuntu's sources with patches/ only (no secrets in the log; cdp's
# peer socket race and nghttp2's cleartext HTTP/2, fixed upstream after
# 6.0.5; cdp handling RFC 4006 CCRs; the S-CSCF registrar's reg-event
# Contact and deactivate RPC, its usrloc keeping the AS include-register
# flags in stored profiles and writing through from RPCs; ims_dialog
# releasing dlg_get()'s reference and
# dlg_set_timeout(); ims_charging, the S-CSCF's online charging, with
# upstream fixes after 6.0.5 and EasyIMS's failure policy, warning hook and
# identities; the I-CSCF's and S-CSCF's Cx Destination-Realm for the
# additional home domains: ims_icscf, ims_auth, ims_registrar_scscf).
# Ubuntu does not package nghttp2: the P-CSCF's listener for the PCF's N5
# notifications.
MODS="$VENDORED ims_auth auth cdp nghttp2 ims_registrar_scscf ims_usrloc_scscf ims_dialog ims_charging ims_icscf"
BUILD_DEPS=(build-essential pkg-config dpkg-dev bison flex libmnl-dev libxml2-dev libssl-dev libnghttp2-dev libevent-dev)
# What nghttp2.so links at run time: installed before the build and kept.
RUNTIME_DEPS=(libnghttp2-14 libevent-2.1-7t64 libevent-openssl-2.1-7t64)
REF=/usr/lib/x86_64-linux-gnu/kamailio/modules/tm.so
export DEBIAN_FRONTEND=noninteractive
APT=(apt-get -y -q -o DPkg::Lock::Timeout=900 --no-install-recommends)

say() { echo "P-CSCF modules: $*"; }
die() { echo "P-CSCF modules: $*" >&2; exit 1; }

EXPORT=""
PRINT_ID=0
while [ $# -gt 0 ]; do
	case "$1" in
	--print-id) PRINT_ID=1 ;;
	--export) EXPORT="${2:?--export needs a directory}"; shift ;;
	*) die "unknown option $1 (--print-id, --export DIR)" ;;
	esac
	shift
done

pin=$(sed -n 's/^pin=//p' "$here/upstream/UPSTREAM")
inputs=$(cd "$here" && find upstream patches build-pcscf-modules.sh -type f | LC_ALL=C sort | xargs sha256sum | sha256sum | cut -c1-16)
build_id=${pin:0:10}-${inputs:0:8}
if [ "$PRINT_ID" -eq 1 ]; then
	echo "$build_id"
	exit 0
fi

[ "$(id -u)" -eq 0 ] || die "run as root"
kam=$(dpkg-query -W -f='${Version}' kamailio 2>/dev/null) || die "the kamailio package is not installed"
[ -f "$REF" ] || die "$REF is missing (kamailio package)"

if [ -z "$EXPORT" ]; then
	install -d -m 0755 "$dst"
	install -m 0755 "$here/pcscf-location-reset" "$dst/pcscf-location-reset"
	install -m 0755 "$here/scscf-profile-reset" "$dst/scscf-profile-reset"
fi

# The core's own checks of a module (also run on a prebuilt one): the version
# string and the compile flags must be the running core's. (awk reads to the
# end: an early exit would fail the pipeline with SIGPIPE under pipefail.)
version_of() { strings -n 8 "$1" | awk '/^kamailio [0-9]/ && !n++'; }
flags_of() { strings -n 40 "$1" | awk '/USE_TCP/ && !n++'; }
check_modules() { # DIR: the modules of DIR/modules against the installed core
	local ver flags m so
	ver=$(version_of "$REF")
	flags=$(flags_of "$REF")
	[ -n "$ver" ] && [ -n "$flags" ] || die "cannot read the version and flags of $REF"
	for m in $MODS; do
		so=$1/$m.so
		[ -f "$so" ] || die "$m.so is missing"
		[ "$(version_of "$so")" = "$ver" ] || die "$m: version string differs from the core's ($ver)"
		[ "$(flags_of "$so")" = "$flags" ] || die "$m: compile flags differ from the core's"
	done
}

# activate NEWDIR: all or none, the P-CSCF modules share structures, so builds
# must not be mixed. NEWDIR holds modules/, mysql/ and BUILD_INFO.
activate() {
	local new=$1 old f pkgs
	install -d -m 0755 "$dst"
	chmod 0755 "$new"
	old=$dst/.old
	rm -rf -- "$old" && mkdir -p "$old"
	for f in modules mysql BUILD_INFO; do [ ! -e "$dst/$f" ] || mv "$dst/$f" "$old/"; done
	mv "$new/modules" "$new/mysql" "$new/BUILD_INFO" "$dst/"
	rm -rf -- "$new" "$old"
	# The modules are built for this kamailio: keep it.
	pkgs=$(dpkg-query -W -f='${Package} ${Status}\n' 'kamailio*' | awk '/ ok installed$/ {print $1}')
	# shellcheck disable=SC2086
	[ -z "$pkgs" ] || apt-mark hold $pkgs >/dev/null
}

runtime_ok() {
	local p
	for p in "${RUNTIME_DEPS[@]}"; do
		dpkg-query -W -f='${Status}' "$p" 2>/dev/null | grep -q '^install ok installed$' || return 1
	done
}

if [ -z "$EXPORT" ] && runtime_ok && [ -f "$dst/BUILD_INFO" ] &&
	grep -qx "kamailio_deb=$kam" "$dst/BUILD_INFO" &&
	grep -qx "inputs=$inputs" "$dst/BUILD_INFO" &&
	(cd "$dst" && sed -n 's/^\([0-9a-f]\{64\}  .*\)$/\1/p' BUILD_INFO | sha256sum -c --quiet) 2>/dev/null; then
	say "up to date (Kamailio master ${pin:0:10} for kamailio $kam)"
	exit 0
fi

# use_prebuilt unpacks the release's prebuilt modules for this build id, checks
# them (checksums, the kamailio package they were built for, the core's own
# version and flag checks) and activates them. 0: done. 1: not used, why is in
# $prebuilt_why.
prebuilt_why=""
use_prebuilt() {
	local dir=${EASY_PREBUILT_DIR:-} tgz tmp built
	tgz=$dir/$build_id.tar.gz
	if [ -z "$dir" ] || [ ! -f "$tgz" ]; then
		prebuilt_why="this release has no prebuilt modules for build $build_id"
		return 1
	fi
	if [ -f "$tgz.sha256" ] && ! (cd "$dir" && sha256sum -c --quiet "$build_id.tar.gz.sha256") >/dev/null 2>&1; then
		die "the prebuilt modules $build_id.tar.gz do not match their sha256"
	fi
	tmp=$(mktemp -d /var/tmp/easyims-kamailio-prebuilt.XXXXXX)
	# shellcheck disable=SC2064
	trap "rm -rf -- '$tmp'; cleanup_src" EXIT
	tar -C "$tmp" --no-same-owner -xzf "$tgz" || die "unpacking $tgz failed"
	[ -f "$tmp/$build_id/BUILD_INFO" ] || die "$tgz does not hold $build_id"
	built=$(sed -n 's/^kamailio_deb=//p' "$tmp/$build_id/BUILD_INFO")
	if [ "$built" != "$kam" ]; then
		prebuilt_why="the prebuilt modules were compiled for the kamailio package $built, this host has $kam"
		return 1
	fi
	(cd "$tmp/$build_id" && sed -n 's/^\([0-9a-f]\{64\}  .*\)$/\1/p' BUILD_INFO | sha256sum -c --quiet) >/dev/null 2>&1 ||
		die "the prebuilt modules do not match the checksums in their BUILD_INFO"
	check_modules "$tmp/$build_id/modules"
	if ! runtime_ok; then
		"${APT[@]}" install "${RUNTIME_DEPS[@]}" >/dev/null 2>&1 ||
			{ "${APT[@]}" update >/dev/null && "${APT[@]}" install "${RUNTIME_DEPS[@]}" >/dev/null; } ||
			die "installing ${RUNTIME_DEPS[*]} failed"
	fi
	activate "$tmp/$build_id"
	rm -rf -- "$tmp"
	trap cleanup_src EXIT
	say "installed the prebuilt modules $build_id (Kamailio master ${pin:0:10}), kamailio packages held at $kam"
	return 0
}
cleanup_src() { rm -f "$srclist"; }

if [ -z "$EXPORT" ]; then
	if use_prebuilt; then exit 0; fi
	if [ "${EASY_OFFLINE:-0}" = 1 ]; then
		die "offline: $prebuilt_why; build the release with OFFLINE=1 (packaging/kamailio/README.md, Prebuilt modules)"
	fi
	say "$prebuilt_why: building from source"
fi

say "building Kamailio master ${pin:0:10} for kamailio $kam"
# Installed as wanted packages, before the snapshot of what is installed:
# the clean-up below must not purge them with the build dependencies.
if ! runtime_ok; then
	"${APT[@]}" install "${RUNTIME_DEPS[@]}" >/dev/null 2>&1 ||
		{ "${APT[@]}" update >/dev/null && "${APT[@]}" install "${RUNTIME_DEPS[@]}" >/dev/null; } ||
		die "installing ${RUNTIME_DEPS[*]} failed"
fi
before=$(dpkg-query -W -f='${Package}\n' | LC_ALL=C sort)
cleanup() {
	rm -f "$srclist"
	local added
	added=$(comm -13 <(echo "$before") <(dpkg-query -W -f='${Package}\n' | LC_ALL=C sort) | tr '\n' ' ')
	if [ -n "$added" ]; then
		# shellcheck disable=SC2086
		"${APT[@]}" purge $added >/dev/null 2>&1 || echo "P-CSCF modules: could not remove the build dependencies: $added" >&2
	fi
}
trap cleanup EXIT

# Ubuntu's source package, through a deb-src entry that exists for this run.
[ -f /etc/apt/sources.list.d/ubuntu.sources ] || die "/etc/apt/sources.list.d/ubuntu.sources is missing"
sed 's/^Types: deb$/Types: deb-src/' /etc/apt/sources.list.d/ubuntu.sources >"$srclist"
"${APT[@]}" update >/dev/null
"${APT[@]}" install "${BUILD_DEPS[@]}" >/dev/null
rm -rf -- "$work" && install -d -m 0700 "$work"
(cd "$work" && apt-get source -q --download-only "kamailio=$kam" >/dev/null 2>&1) || die "downloading the kamailio $kam source package failed"
dsc=$(ls "$work"/kamailio_*.dsc)
# apt checked it against the signed Sources index; the uploader's key is
# not installed, so dpkg-source cannot check the .dsc signature itself.
dpkg-source -q -x "$dsc" "$work/src" >"$work/build.log" 2>&1 || die "unpacking $(basename "$dsc") failed (see $work/build.log)"
cd "$work/src"

for m in $VENDORED; do
	rm -f "src/modules/$m"/*.c "src/modules/$m"/*.h
	cp "$here/upstream/src/modules/$m"/*.c "$here/upstream/src/modules/$m"/*.h "src/modules/$m/"
done
for p in "$here"/patches/*.patch; do
	[ -e "$p" ] || continue
	patch -s -p1 --forward <"$p" || die "patch $(basename "$p") does not apply"
done

# Configured as debian/rules configures it (configure-stamp).
export DEB_BUILD_MAINT_OPTIONS=hardening=+all
cc_opts="$(dpkg-buildflags --get CPPFLAGS) $(dpkg-buildflags --get CFLAGS) -DVERSION_NODATE"
ld_opts=$(dpkg-buildflags --get LDFLAGS)
LIBDIR=lib/$(dpkg-architecture -qDEB_HOST_MULTIARCH)
export LIBDIR
make cfg quiet=verbose prefix=/usr cfg_target=/etc/kamailio/ FLAVOUR=kamailio \
	CC_EXTRA_OPTS="$cc_opts" LD_EXTRA_OPTS="$ld_opts" group_include=kstandard >>"$work/build.log" 2>&1 ||
	die "configuring failed (see $work/build.log)"
for m in $MODS; do
	make -C "src/modules/$m" quiet=verbose -j"$(nproc)" >>"$work/build.log" 2>&1 ||
		die "building $m failed (see $work/build.log)"
done

# The core's own checks, before anything is installed.
mkdir -p "$work/modcheck"
for m in $MODS; do cp "src/modules/$m/$m.so" "$work/modcheck/"; done
check_modules "$work/modcheck"

# All or none: the P-CSCF modules share structures, so builds must not be mixed.
if [ -n "$EXPORT" ]; then new=$work/$build_id; install -d -m 0755 "$new"; else install -d -m 0755 "$dst"; new=$(mktemp -d "$dst/.new.XXXXXX"); fi
install -d -m 0755 "$new/modules" "$new/mysql"
for m in $MODS; do
	install -m 0644 "src/modules/$m/$m.so" "$new/modules/"
	strip --strip-unneeded "$new/modules/$m.so"
done
install -m 0644 "$here/upstream/utils/kamctl/mysql/ims_usrloc_pcscf-create.sql" "$new/mysql/"
{
	echo "kamailio_deb=$kam"
	echo "upstream_pin=$pin"
	echo "inputs=$inputs"
	echo "modules=$MODS"
	echo "patches=$(cd "$here/patches" && ls ./*.patch 2>/dev/null | sed 's#^\./##' | tr '\n' ' ')"
	echo "built=$(date -u +%FT%TZ)"
	(cd "$new" && sha256sum modules/*.so mysql/*.sql)
} >"$new/BUILD_INFO"
if [ -n "$EXPORT" ]; then
	# The build is the product: write it out; nothing is installed or held.
	install -d -m 0755 "$EXPORT"
	tar -C "$work" -czf "$EXPORT/$build_id.tar.gz" "$build_id"
	(cd "$EXPORT" && sha256sum "$build_id.tar.gz" >"$build_id.tar.gz.sha256")
	printf '%s\n' "${RUNTIME_DEPS[@]}" >"$EXPORT/$build_id.pkgs"
	printf '%s\n' "$kam" >"$EXPORT/$build_id.kamailio"
	say "exported $build_id to $EXPORT (kamailio $kam, $(du -sh "$EXPORT/$build_id.tar.gz" | cut -f1))"
	exit 0
fi
activate "$new"
cd / && rm -rf -- "$work"
say "installed (Kamailio master ${pin:0:10}), kamailio packages held at $kam"
