#!/usr/bin/env bash
# Development tool: refreshes packaging/vectorcore-mmsc/upstream from
# VectorCore MMSC's repository at PIN (ADR-0030). Only what the build and
# upstream's tests need is kept: the Go sources, go.mod/go.sum, the SQL
# migrations, the licence, the Markdown docs, the sample configuration, the
# test PDUs and fixtures, and the committed web/dist bundle that
# web/embed.go embeds. The prebuilt binary, node_modules, the UI sources,
# the log file, the screenshots, the Word/PDF manual and upstream's unit
# file are left out. After a refresh: check patches/ still apply (make
# mmsc), run go test in the patched tree (make mmsc-test), then the MMS
# tests (docs/guides/mms.md).
set -euo pipefail
PIN=${1:?usage: vendor-upstream.sh <vectorcore-mmsc commit>}
REPO=https://github.com/vectorcore-mobile/vectorcore-mmsc
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
curl -fsSL "$REPO/archive/$PIN.tar.gz" | tar -xz -C "$tmp" --strip-components=1
new=upstream.new
rm -rf -- "$new" && mkdir -p "$new/web" "$new/config" "$new/docs" "$new/test"
cp -r "$tmp/cmd" "$tmp/internal" "$tmp/api" "$tmp/migrations" "$new/"
cp "$tmp"/docs/*.md "$new/docs/"
cp -r "$tmp/test/pdus" "$tmp/test/fixtures" "$new/test/"
cp "$tmp/go.mod" "$tmp/go.sum" "$tmp/LICENSE" "$tmp/README.md" "$new/"
cp "$tmp/web/embed.go" "$new/web/"
cp -r "$tmp/web/dist" "$new/web/"
cp "$tmp/config/mmsc.yaml" "$new/config/"
{
	echo "pin=$PIN"
	echo "source=$REPO/tree/$PIN"
	echo "licence=Apache-2.0 (LICENSE)"
	echo "vendored=$(date -u +%F)"
} >"$new/UPSTREAM"
rm -rf -- upstream && mv "$new" upstream
du -sh upstream
