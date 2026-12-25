#!/usr/bin/env bash
# Install pyHSS for EasyIMS: a pinned upstream release in /opt/pyhss with
# its own virtualenv, the EasyIMS stability patches, and an unprivileged
# "pyhss" account. Configuration (/etc/pyhss/config.yaml, the iFC and Sh
# templates) and the systemd units are written later by the IMS setup
# wizard, not by this script.
#
# Usage: sudo packaging/pyhss/install-pyhss.sh [--reinstall]
set -euo pipefail

PYHSS_VERSION="2.0.2"
PYHSS_COMMIT="c2ac03b66dd0d64c5fb69ddaed7c9e04c600218f"
# The Easy5GCore mirror of pyhss/pyhss (untouched; the pin is tagged easycore-pin-<sha12>).
PYHSS_REPO="https://github.com/Easy5GCore/pyhss.git"
PREFIX="/opt/pyhss"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

die() { echo "install-pyhss: $*" >&2; exit 1; }
[ "$(id -u)" -eq 0 ] || die "run as root"

reinstall=0
[ "${1:-}" = "--reinstall" ] && reinstall=1

# The installed version records the patch set too, so new patches reinstall.
patches_sum="$(cat "$HERE"/patches/*.patch | sha256sum | cut -c1-12)"
stamp="$PYHSS_VERSION@$PYHSS_COMMIT+$patches_sum"

if [ -f "$PREFIX/.easyims-version" ] && [ "$reinstall" -eq 0 ]; then
	if [ "$(cat "$PREFIX/.easyims-version")" = "$stamp" ]; then
		echo "pyHSS $PYHSS_VERSION is already installed in $PREFIX"
		exit 0
	fi
fi

export DEBIAN_FRONTEND=noninteractive
apt-get -o DPkg::Lock::Timeout=900 install -y --no-install-recommends \
	git ca-certificates python3-venv python3-dev build-essential pkg-config \
	default-libmysqlclient-dev libsctp-dev >/dev/null

if ! getent group pyhss >/dev/null; then
	groupadd --system pyhss
fi
if ! id pyhss >/dev/null 2>&1; then
	useradd --system --gid pyhss --home-dir /var/lib/pyhss --no-create-home --shell /usr/sbin/nologin pyhss
fi

work="$(mktemp -d /var/tmp/pyhss-install.XXXXXX)"
trap 'rm -rf "$work"' EXIT
# Exactly the pinned commit (release $PYHSS_VERSION), fetched by its sha.
git init --quiet "$work/src"
git -C "$work/src" fetch --quiet --depth 1 "$PYHSS_REPO" "$PYHSS_COMMIT" || die "fetching $PYHSS_COMMIT from $PYHSS_REPO failed"
git -C "$work/src" -c advice.detachedHead=false checkout --quiet FETCH_HEAD
got="$(git -C "$work/src" rev-parse HEAD)"
[ "$got" = "$PYHSS_COMMIT" ] || die "fetched $got, expected $PYHSS_COMMIT"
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
"$work/src/.venv/bin/pip" install --quiet --disable-pip-version-check --no-cache-dir \
	-r "$work/src/requirements.txt" mysqlclient waitress==3.0.2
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
