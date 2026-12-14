#!/usr/bin/env bash
# Builds EasyIMS's MMSC (VectorCore MMSC, ADR-0030): copies upstream/ to a
# work tree, applies patches/ in order and builds one static binary.
#
# usage: build.sh <output binary> [--test]
#   --test  also runs upstream's Go tests in the patched tree
#
# Run by `make mmsc` (and so by `make dist`). Go modules are fetched by the
# Go toolchain after the patches apply (patch 0009 changes go.mod: pure-Go
# SQLite) and checked against the patched go.sum.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:?usage: build.sh <output binary> [--test]}
case $out in /*) ;; *) out=$PWD/$out ;; esac
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
cp -r "$here/upstream/." "$work/"
for p in "$here"/patches/*.patch; do
	patch -s -p1 -d "$work" --no-backup-if-mismatch <"$p" || { echo "MMSC: $(basename "$p") does not apply" >&2; exit 1; }
done
(cd "$work" && go mod download) || { echo "MMSC: fetching the Go modules failed" >&2; exit 1; }
pin=$(sed -n 's/^pin=//p' "$here/upstream/UPSTREAM")
cd "$work"
if [ "${2:-}" = "--test" ]; then
	# TestWAPPushReferenceByteIsUnique expects two random one-byte
	# concatenation references to differ, which fails one run in 256.
	CGO_ENABLED=0 go test -skip 'TestWAPPushReferenceByteIsUnique' ./... >&2
fi
mkdir -p "$(dirname "$out")"
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.appVersion=${pin:0:12}-easyims" -o "$out" ./cmd/mmsc
echo "MMSC: built $out (VectorCore MMSC ${pin:0:12} + $(ls "$here"/patches/*.patch | wc -l) patches)"
