#!/usr/bin/env bash
# Builds EasyIMS's SMSC (VectorCore SMSC, ADR-0027): copies upstream/ to a
# work tree, applies patches/ in order and builds one static binary.
#
# usage: build.sh <output binary> [--test]
#   --test  also runs upstream's Go tests in the patched tree
#
# Run by `make smsc` (and so by `make dist`). Go modules are fetched by the
# Go toolchain and checked against upstream's go.sum, and vendored into the
# work tree before the patches apply: patches may fix a dependency too
# (vendor/..., e.g. sipgo's tel URIs). A patch that changes go.mod must
# vendor again itself.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:?usage: build.sh <output binary> [--test]}
case $out in /*) ;; *) out=$PWD/$out ;; esac
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
cp -r "$here/upstream/." "$work/"
(cd "$work" && go mod vendor) || { echo "SMSC: vendoring the Go modules failed" >&2; exit 1; }
for p in "$here"/patches/*.patch; do
	patch -s -p1 -d "$work" --no-backup-if-mismatch <"$p" || { echo "SMSC: $(basename "$p") does not apply" >&2; exit 1; }
done
pin=$(sed -n 's/^pin=//p' "$here/upstream/UPSTREAM")
cd "$work"
if [ "${2:-}" = "--test" ]; then
	# The two TLS tests read upstream's test CA, which is not vendored.
	CGO_ENABLED=0 go test -skip 'TestSessionClientTLSConfigLoadsCAAndServerName|TestBuildInboundSMPPTLSConfigLoadsClientVerification' ./... >&2
fi
mkdir -p "$(dirname "$out")"
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${pin:0:12}-easyims" -o "$out" ./cmd/smsc
echo "SMSC: built $out (VectorCore SMSC ${pin:0:12} + $(ls "$here"/patches/*.patch | wc -l) patches)"
