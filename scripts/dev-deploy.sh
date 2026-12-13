#!/usr/bin/env bash
# Builds EasyIMS and installs it on a development host over SSH.
# Usage: scripts/dev-deploy.sh user@host [ssh-key]
# The remote user needs sudo. Development only: not the product installer.
set -euo pipefail
target=${1:?usage: dev-deploy.sh user@host [ssh-key]}
key=${2:-}
ssh_opts=(-o BatchMode=yes -o StrictHostKeyChecking=accept-new)
[ -n "$key" ] && ssh_opts+=(-i "$key")
cd "$(dirname "$0")/.."
make go smsc >/dev/null
stage=$(mktemp -d); out=$(mktemp -d)
trap 'rm -rf "$stage" "$out"' EXIT
cp bin/easyims-api bin/easyims-agent bin/easyimsctl bin/vectorcore-smsc bin/easyims-mmtel bin/easyims-chfgw packaging/vectorcore-smsc/install-smsc.sh packaging/frr/install-frr.sh packaging/coredump/setup-coredump.sh "$stage/"
cp packaging/systemd/*.service packaging/etc/easyims.yaml packaging/sql/bootstrap.sql "$stage/"
mkdir -p "$stage/kamailio"
cp -r packaging/kamailio/build-pcscf-modules.sh packaging/kamailio/pcscf-location-reset packaging/kamailio/scscf-profile-reset packaging/kamailio/upstream packaging/kamailio/patches "$stage/kamailio/"
mkdir -p "$stage/pyhss"
cp -r packaging/pyhss/install-pyhss.sh packaging/pyhss/patches "$stage/pyhss/"
tar -C "$stage" -czf "$out/bundle.tgz" .
scp "${ssh_opts[@]}" -q "$out/bundle.tgz" "$target:/tmp/easyims-bundle.tgz"
ssh "${ssh_opts[@]}" "$target" 'bash -s' <<'REMOTE'
set -euo pipefail
d=$(mktemp -d); tar -C "$d" -xzf /tmp/easyims-bundle.tgz; rm -f /tmp/easyims-bundle.tgz
sudo install -m 0755 "$d"/easyims-api "$d"/easyims-agent "$d"/easyimsctl "$d"/easyims-mmtel "$d"/easyims-chfgw /usr/bin/
sudo install -m 0644 "$d"/easyims-api.service "$d"/easyims-agent.service "$d"/easyims-net-guard.service "$d"/easyims-firewall.service /etc/systemd/system/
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
sudo bash "$d"/install-smsc.sh "$d"/vectorcore-smsc
sudo bash "$d"/install-frr.sh
rm -rf "$d"
sudo systemctl daemon-reload
sudo systemctl enable easyims-net-guard.service easyims-firewall.service
sudo systemctl enable --now easyims-agent.service
sudo systemctl restart easyims-agent.service
sudo systemctl enable easyims-api.service
sudo systemctl restart easyims-api.service
sleep 2
systemctl --no-pager --lines=0 status easyims-agent.service easyims-api.service | grep -E 'Loaded|Active'
REMOTE
