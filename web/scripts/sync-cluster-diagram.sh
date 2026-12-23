#!/usr/bin/env bash
# Copies the EasyCore cluster diagram from EasyOpen5GS (its source) into this
# web app unchanged, so every product's HA page draws the very same diagram.
# The files and their SHA-256 are listed in src/lib/cluster.shared.json;
# src/lib/clustershared.test.ts fails when a copy drifts. Run it after the
# core's diagram changes:
#   web/scripts/sync-cluster-diagram.sh /path/to/EasyOpen5GS
set -euo pipefail
core="${1:?usage: sync-cluster-diagram.sh /path/to/EasyOpen5GS}"
web="$(cd "$(dirname "$0")/.." && pwd)"
for f in src/lib/cluster.ts src/lib/cluster.test.ts src/lib/clustershared.test.ts src/lib/cluster.shared.json src/components/ha/ClusterDiagram.tsx; do
  cp "$core/web/$f" "$web/$f"
done
echo "synced from $(git -C "$core" describe --tags --always 2>/dev/null || echo "$core")"
