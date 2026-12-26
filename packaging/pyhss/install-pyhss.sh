#!/usr/bin/env bash
# Install pyHSS for EasyIMS: a pinned upstream release in /opt/pyhss with
# its own virtualenv, the EasyIMS stability patches, and an unprivileged
# "pyhss" account. Configuration (/etc/pyhss/config.yaml, the iFC and Sh
# templates) and the systemd units are written later by the IMS setup
# wizard, not by this script.
#
# Usage: sudo packaging/pyhss/install-pyhss.sh [--reinstall] [--print-id] [--export DIR]
#   --print-id    print the offline bundle id (the pinned commit); changes nothing.
#   --export DIR  fetch the pinned source and build every Python dependency as a
#                 wheel (needs internet and the build tools; nothing is installed)
#                 and write DIR/<id>.tar.gz with .sha256, .python (the Python
#                 minor version the wheels are for) and .pkgs (the Ubuntu
#                 libraries they link): the pyHSS part of a release built with
#                 "make dist OFFLINE=1" (make pyhss-offline).
#
# A release pushed to a node (install.sh --upgrade --offline) carries that
# bundle in packaging/pyhss/offline (EASY_PREBUILT_DIR). It is used when its id
# matches the pin and its Python is this host's: no git, no PyPI (pip runs with
# --no-index). With EASY_OFFLINE=1 and no usable bundle the script stops
# rather than reaching for the network.
set -euo pipefail

PYHSS_VERSION="2.0.2"
PYHSS_COMMIT="c2ac03b66dd0d64c5fb69ddaed7c9e04c600218f"
# The Easy5GCore mirror of pyhss/pyhss (untouched; the pin is tagged easycore-pin-<sha12>).
PYHSS_REPO="https://github.com/Easy5GCore/pyhss.git"
PREFIX="/opt/pyhss"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

die() { echo "install-pyhss: $*" >&2; exit 1; }

reinstall=0
EXPORT=""
PRINT_ID=0
while [ $# -gt 0 ]; do
	case "$1" in
	--reinstall) reinstall=1 ;;
	--print-id) PRINT_ID=1 ;;
	--export) EXPORT="${2:?--export needs a directory}"; shift ;;
	*) die "unknown option $1 (--reinstall, --print-id, --export DIR)" ;;
	esac
	shift
done
bundle_id="pyhss-${PYHSS_COMMIT:0:12}"
if [ "$PRINT_ID" -eq 1 ]; then
	echo "$bundle_id"
	exit 0
fi
[ "$(id -u)" -eq 0 ] || die "run as root"

# The installed version records the patch set too, so new patches reinstall.
patches_sum="$(cat "$HERE"/patches/*.patch | sha256sum | cut -c1-12)"
stamp="$PYHSS_VERSION@$PYHSS_COMMIT+$patches_sum"

if [ -z "$EXPORT" ] && [ -f "$PREFIX/.easyims-version" ] && [ "$reinstall" -eq 0 ]; then
	if [ "$(cat "$PREFIX/.easyims-version")" = "$stamp" ]; then
		echo "pyHSS $PYHSS_VERSION is already installed in $PREFIX"
		exit 0
	fi
fi

export DEBIAN_FRONTEND=noninteractive
APTI=(apt-get -o DPkg::Lock::Timeout=900 install -y --no-install-recommends)
have_pkgs() { local p; for p in "$@"; do dpkg-query -W -f='${Status}' "$p" 2>/dev/null | grep -q '^install ok installed$' || return 1; done; }

# The offline bundle of this release, if it has a usable one.
offline_dir=${EASY_PREBUILT_DIR:-}
bundle=""
bundle_why="this release has no pyHSS bundle $bundle_id"
if [ -z "$EXPORT" ] && [ -n "$offline_dir" ] && [ -f "$offline_dir/$bundle_id.tar.gz" ]; then
	if [ -f "$offline_dir/$bundle_id.tar.gz.sha256" ] &&
		! (cd "$offline_dir" && sha256sum -c --quiet "$bundle_id.tar.gz.sha256") >/dev/null 2>&1; then
		die "the pyHSS bundle $bundle_id.tar.gz does not match its sha256"
	fi
	have_py=$(python3 -c 'import sys; print("%d.%d" % sys.version_info[:2])')
	want_py=$(cat "$offline_dir/$bundle_id.python" 2>/dev/null || echo unknown)
	if [ "$have_py" = "$want_py" ]; then
		bundle=$offline_dir/$bundle_id.tar.gz
	else
		bundle_why="the pyHSS bundle holds wheels for Python $want_py, this host has $have_py"
	fi
fi
if [ -z "$EXPORT" ] && [ -z "$bundle" ] && [ "${EASY_OFFLINE:-0}" = 1 ]; then
	die "offline: $bundle_why; build the release with OFFLINE=1 (docs/guides/upgrade.md, Offline releases)"
fi
if [ -n "$bundle" ]; then
	# Only what the wheels link at run time and the venv needs; Ubuntu's archive, only if missing.
	pkgs_run=(python3-venv)
	if [ -s "$offline_dir/$bundle_id.pkgs" ]; then mapfile -t -O "${#pkgs_run[@]}" pkgs_run <"$offline_dir/$bundle_id.pkgs"; fi
	have_pkgs "${pkgs_run[@]}" || "${APTI[@]}" "${pkgs_run[@]}" >/dev/null
else
	pkgs_build=(git ca-certificates python3-venv python3-dev build-essential pkg-config default-libmysqlclient-dev libsctp-dev)
	if [ "${EASY_OFFLINE:-0}" = 1 ] && have_pkgs "${pkgs_build[@]}"; then :; else "${APTI[@]}" "${pkgs_build[@]}" >/dev/null; fi
fi

if [ -z "$EXPORT" ]; then
	if ! getent group pyhss >/dev/null; then
		groupadd --system pyhss
	fi
	if ! id pyhss >/dev/null 2>&1; then
		useradd --system --gid pyhss --home-dir /var/lib/pyhss --no-create-home --shell /usr/sbin/nologin pyhss
	fi
fi

work="$(mktemp -d /var/tmp/pyhss-install.XXXXXX)"
trap 'rm -rf "$work"' EXIT
if [ -n "$bundle" ]; then
	# The release's own copy of the pinned source (no git).
	tar -C "$work" --no-same-owner -xzf "$bundle" || die "unpacking $bundle failed"
	[ -d "$work/$bundle_id/src" ] && [ -d "$work/$bundle_id/wheels" ] || die "$bundle does not hold the source and the wheels"
	mv "$work/$bundle_id/src" "$work/src"
else
	# Exactly the pinned commit (release $PYHSS_VERSION), fetched by its sha.
	git init --quiet "$work/src"
	git -C "$work/src" fetch --quiet --depth 1 "$PYHSS_REPO" "$PYHSS_COMMIT" || die "fetching $PYHSS_COMMIT from $PYHSS_REPO failed"
	git -C "$work/src" -c advice.detachedHead=false checkout --quiet FETCH_HEAD
	got="$(git -C "$work/src" rev-parse HEAD)"
	[ "$got" = "$PYHSS_COMMIT" ] || die "fetched $got, expected $PYHSS_COMMIT"
fi
if [ -n "$EXPORT" ]; then
	# The bundle: the unpatched pinned source and every dependency as a wheel
	# built here (so the node needs no compiler, no PyPI).
	rm -rf "$work/src/.git"
	python3 -m venv "$work/buildvenv"
	mkdir -p "$work/$bundle_id/wheels"
	"$work/buildvenv/bin/pip" install --quiet --disable-pip-version-check --no-cache-dir wheel
	"$work/buildvenv/bin/pip" wheel --quiet --disable-pip-version-check --no-cache-dir -w "$work/$bundle_id/wheels" \
		-r "$work/src/requirements.txt" mysqlclient waitress==3.0.2 || die "building the wheels failed"
	"$work/buildvenv/bin/pip" install --quiet --disable-pip-version-check --no-index --find-links "$work/$bundle_id/wheels" \
		-r "$work/src/requirements.txt" mysqlclient waitress==3.0.2 || die "the wheels do not install"
	mv "$work/src" "$work/$bundle_id/src"
	install -d -m 0755 "$EXPORT"
	tar -C "$work" -czf "$EXPORT/$bundle_id.tar.gz" "$bundle_id"
	(cd "$EXPORT" && sha256sum "$bundle_id.tar.gz" >"$bundle_id.tar.gz.sha256")
	python3 -c 'import sys; print("%d.%d" % sys.version_info[:2])' >"$EXPORT/$bundle_id.python"
	# The Ubuntu libraries the compiled wheels link (a node installs the missing ones).
	find "$work/buildvenv" -name '*.so*' -print0 | xargs -0 -r ldd 2>/dev/null | awk '/=>/ && $3 ~ /^\// {print $3}' | sort -u |
		xargs -r dpkg -S 2>/dev/null | cut -d: -f1 | sed 's/:amd64$//' | sort -u >"$EXPORT/$bundle_id.pkgs" || true
	echo "pyHSS bundle $bundle_id exported to $EXPORT ($(du -sh "$EXPORT/$bundle_id.tar.gz" | cut -f1))"
	exit 0
fi
for p in "$HERE"/patches/*.patch; do
	git -C "$work/src" apply -p1 "$p" || die "patch $(basename "$p") does not apply"
done
rm -rf "$work/src/.git"

# Keep the files the IMS setup writes into the tree.
for f in default_ifc.xml default_sh_user_data.xml; do
	if [ -f "$PREFIX/$f" ] && [ -f "$PREFIX/.easyims-version" ]; then
		cp -p "$PREFIX/$f" "$work/src/$f"
	fi
done

python3 -m venv "$work/src/.venv"
if [ -n "$bundle" ]; then
	"$work/src/.venv/bin/pip" install --quiet --disable-pip-version-check --no-cache-dir --no-index --find-links "$work/$bundle_id/wheels" \
		-r "$work/src/requirements.txt" mysqlclient waitress==3.0.2
else
	"$work/src/.venv/bin/pip" install --quiet --disable-pip-version-check --no-cache-dir \
		-r "$work/src/requirements.txt" mysqlclient waitress==3.0.2
fi
# The venv has absolute paths: rebuild its scripts' shebangs for the final location.
sed -i "1s|^#!$work/src/.venv/bin/|#!$PREFIX/.venv/bin/|" "$work/src/.venv/bin/"* 2>/dev/null || true
sed -i "s|$work/src/.venv|$PREFIX/.venv|g" "$work/src/.venv/bin/activate"* "$work/src/.venv/pyvenv.cfg" 2>/dev/null || true

echo "$stamp" > "$work/src/.easyims-version"
chown -R root:root "$work/src"
chmod -R u=rwX,go=rX "$work/src"

if [ -d "$PREFIX" ]; then
	rm -rf "$PREFIX.old"
	mv "$PREFIX" "$PREFIX.old"
fi
mv "$work/src" "$PREFIX"
rm -rf "$PREFIX.old"
install -d -m 0750 -o root -g pyhss /etc/pyhss

"$PREFIX/.venv/bin/python" -c 'import flask, sqlalchemy, MySQLdb, redis, jinja2, sctp, waitress' \
	|| die "the pyHSS virtualenv is incomplete"
echo "pyHSS $PYHSS_VERSION installed in $PREFIX"

# An upgrade (new patches): the pyHSS services that are running still run
# the previous code until they restart. A first install has none running.
# EASYIMS_PYHSS_RESTART names the units to restart (default: all four), for
# a patch that only touches one service, so a live Diameter link is not cut.
for u in ${EASYIMS_PYHSS_RESTART:-pyhss-hss.service pyhss-diameter.service pyhss-api.service pyhss-metric.service}; do
	if systemctl is-active --quiet "$u"; then
		echo "Restarting $u onto the new pyHSS code"
		systemctl restart "$u"
	fi
done
