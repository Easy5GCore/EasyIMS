#!/usr/bin/env bash
# Builds EasyIMS and installs it on a development host over SSH.
# Usage: scripts/dev-deploy.sh [--no-web-build [--allow-stale-web]] user@host [ssh-key]
#   The web GUI (web/dist, embedded in easyims-api) is built first
#   (npm run build; npm ci when web/node_modules is missing).
#   --no-web-build     use web/dist as it is; refused when it is missing or
#                      older than a web source file (a stale web/dist once
#                      shipped a blank GUI)
#   --allow-stale-web  with --no-web-build: ship web/dist even then
# The remote user needs sudo. Development only: not the product installer.
set -euo pipefail
usage="usage: dev-deploy.sh [--no-web-build [--allow-stale-web]] user@host [ssh-key]"
build_web=1 allow_stale=0
while [ $# -gt 0 ]; do
	case $1 in
	--no-web-build) build_web=0 ;;
	--allow-stale-web) allow_stale=1 ;;
	--help | -h) echo "$usage"; exit 0 ;;
	-*) echo "dev-deploy.sh: unknown option $1" >&2; echo "$usage" >&2; exit 2 ;;
	*) break ;;
	esac
	shift
done
target=${1:?$usage}
key=${2:-}
ssh_opts=(-o BatchMode=yes -o StrictHostKeyChecking=accept-new)
[ -n "$key" ] && ssh_opts+=(-i "$key")
cd "$(dirname "$0")/.."
if [ "$build_web" = 1 ]; then
	echo "building the web GUI (web/dist)" >&2
	(cd web && { [ -d node_modules ] || npm ci --no-audit --no-fund >/dev/null; } && npm run build >/dev/null)
else
	# The GUI's inputs: anything newer than the built index.html makes it stale.
	stale=""
	if [ ! -f web/dist/index.html ]; then
		stale="web/dist/index.html is missing"
	else
		newer=$(find web/src web/public web/index.html web/package.json web/package-lock.json web/vite.config.ts \
			web/tsconfig.json web/docs-meta-plugin.ts -type f -newer web/dist/index.html -print -quit 2>/dev/null || true)
		[ -n "$newer" ] && stale="web/dist is older than $newer"
	fi
	if [ -n "$stale" ]; then
		if [ "$allow_stale" = 1 ]; then
			echo "dev-deploy.sh: warning: $stale; shipping it anyway (--allow-stale-web)" >&2
		else
			echo "dev-deploy.sh: $stale. Run without --no-web-build (or npm run build in web/), or add --allow-stale-web" >&2
			exit 1
		fi
	fi
fi
make go mmtel-bundled smsc mmsc >/dev/null
stage=$(mktemp -d); out=$(mktemp -d)
trap 'rm -rf "$stage" "$out"' EXIT
cp bin/easyims-api bin/easyims-agent bin/easyimsctl bin/vectorcore-smsc bin/vectorcore-mmsc bin/easyims-chfgw bin/easyims-mm1 packaging/vectorcore-smsc/install-smsc.sh packaging/vectorcore-mmsc/install-mmsc.sh packaging/frr/install-frr.sh packaging/coredump/setup-coredump.sh "$stage/"
cp packaging/systemd/*.service packaging/etc/easyims.yaml packaging/sql/bootstrap.sql "$stage/"
mkdir -p "$stage/mmtel"
cp bin/easyims-mmtel packaging/mmtel/install-mmtel.sh packaging/mmtel/source.env "$stage/mmtel/"
mkdir -p "$stage/kamailio"
cp -r packaging/kamailio/build-pcscf-modules.sh packaging/kamailio/pcscf-location-reset packaging/kamailio/scscf-profile-reset packaging/kamailio/upstream packaging/kamailio/patches "$stage/kamailio/"
mkdir -p "$stage/pyhss"
cp -r packaging/pyhss/install-pyhss.sh packaging/pyhss/patches "$stage/pyhss/"
tar -C "$stage" -czf "$out/bundle.tgz" .
scp "${ssh_opts[@]}" -q "$out/bundle.tgz" "$target:/tmp/easyims-bundle.tgz"
ssh "${ssh_opts[@]}" "$target" 'bash -s' <<'REMOTE'
set -euo pipefail
d=$(mktemp -d); tar -C "$d" -xzf /tmp/easyims-bundle.tgz; rm -f /tmp/easyims-bundle.tgz
sudo install -m 0755 "$d"/easyims-api "$d"/easyims-agent "$d"/easyimsctl "$d"/easyims-chfgw "$d"/easyims-mm1 /usr/bin/
sudo install -m 0644 "$d"/easyims-api.service "$d"/easyims-agent.service "$d"/easyims-net-guard.service "$d"/easyims-firewall.service "$d"/easyims-host-guard.service /etc/systemd/system/
getent group easyims >/dev/null || sudo groupadd --system easyims
getent passwd easyims >/dev/null || sudo useradd --system --gid easyims --home-dir /var/lib/easyims --shell /usr/sbin/nologin easyims
sudo install -d -m 0750 -o root -g easyims /etc/easyims
sudo install -d -m 0700 /etc/easyims/credentials
sudo test -f /etc/easyims/easyims.yaml || sudo install -m 0640 -g easyims "$d"/easyims.yaml /etc/easyims/
if ! sudo test -f /etc/easyims/credentials/easyims-kek.cred; then
  printf %s "$(/usr/bin/easyimsctl kek generate)" | sudo systemd-creds encrypt --name=easyims-kek - /etc/easyims/credentials/easyims-kek.cred
fi
sudo chmod 600 /etc/easyims/credentials/easyims-kek.cred
sudo mariadb < "$d"/bootstrap.sql
sudo bash "$d"/setup-coredump.sh
sudo bash "$d"/kamailio/build-pcscf-modules.sh
sudo bash "$d"/pyhss/install-pyhss.sh
# The MMTel server: built from EasyCore-MMTel at the pin, or the bundled build when that cannot be reached.
sudo install -d -m 0755 /usr/lib/easyims/mmtel-installer
sudo install -m 0755 "$d"/mmtel/install-mmtel.sh "$d"/mmtel/easyims-mmtel /usr/lib/easyims/mmtel-installer/
sudo install -m 0644 "$d"/mmtel/source.env /usr/lib/easyims/mmtel-installer/
sudo /usr/lib/easyims/mmtel-installer/install-mmtel.sh
sudo bash "$d"/install-smsc.sh "$d"/vectorcore-smsc
sudo bash "$d"/install-mmsc.sh "$d"/vectorcore-mmsc
sudo bash "$d"/install-frr.sh
# AMR and AMR-WB encoding for rtpengine (ringback, tones): the installer's package.
command -v git >/dev/null || sudo DEBIAN_FRONTEND=noninteractive apt-get -y -q install git
dpkg-query -W -f='${Status}' libavcodec-extra 2>/dev/null | grep -q '^install ok installed$' || sudo DEBIAN_FRONTEND=noninteractive apt-get -y -q install libavcodec-extra
rm -rf "$d"
sudo systemctl daemon-reload
sudo systemctl enable easyims-net-guard.service easyims-firewall.service easyims-host-guard.service
sudo systemctl enable --now easyims-agent.service
sudo systemctl restart easyims-agent.service
sudo systemctl enable easyims-api.service
sudo systemctl restart easyims-api.service
sleep 2
systemctl --no-pager --lines=0 status easyims-agent.service easyims-api.service | grep -E 'Loaded|Active'
REMOTE
