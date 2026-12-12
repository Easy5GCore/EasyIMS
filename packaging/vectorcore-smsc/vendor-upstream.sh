#!/usr/bin/env bash
# Development tool: refreshes packaging/vectorcore-smsc/upstream from
# VectorCore SMSC's repository at PIN (ADR-0027). Only what the build needs
# is kept: the Go sources, go.mod/go.sum, the SQL migrations, the licence,
# the docs and the committed web/dist bundle that web/embed.go embeds. The
# prebuilt binary, node_modules, the UI sources and the test certificates
# are left out. After a refresh: check patches/ still apply (make smsc), run
# go test in the patched tree, then the SMS tests (docs/implementation/
# phase-6b-smsc.md).
set -euo pipefail
PIN=${1:?usage: vendor-upstream.sh <vectorcore-smsc commit>}
REPO=https://github.com/vectorcore-mobile/vectorcore-smsc
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
curl -fsSL "$REPO/archive/$PIN.tar.gz" | tar -xz -C "$tmp" --strip-components=1
new=upstream.new
rm -rf -- "$new" && mkdir -p "$new/web" "$new/config"
cp -r "$tmp/cmd" "$tmp/internal" "$tmp/migrations" "$tmp/docs" "$new/"
cp "$tmp/go.mod" "$tmp/go.sum" "$tmp/LICENSE" "$tmp/README.md" "$new/"
cp "$tmp/web/embed.go" "$new/web/"
cp -r "$tmp/web/dist" "$new/web/"
cp "$tmp/config/smsc.yaml" "$new/config/"
{
	echo "pin=$PIN"
	echo "source=$REPO/tree/$PIN"
	echo "licence=Apache-2.0 (LICENSE)"
	echo "vendored=$(date -u +%F)"
} >"$new/UPSTREAM"
rm -rf -- upstream && mv "$new" upstream
du -sh upstream
