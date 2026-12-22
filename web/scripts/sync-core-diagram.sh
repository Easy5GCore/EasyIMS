#!/usr/bin/env bash
# Copies EasyOpen5GS's HA diagram into web/src/coreha unchanged (only the
# import paths are rewritten), so EasyIMS's HA page draws the very same
# diagram as the core's. Run it after the core's diagram changes:
#   web/scripts/sync-core-diagram.sh /path/to/EasyOpen5GS
set -euo pipefail
core="${1:?usage: sync-core-diagram.sh /path/to/EasyOpen5GS}"
here="$(cd "$(dirname "$0")/../src/coreha" && pwd)"
src="$core/web/src"
cp "$src/lib/ha.ts" "$here/ha.ts"
cp "$src/lib/hapage.ts" "$here/hapage.ts"
sed -e 's|from "@/lib/ha"|from "./ha"|' -e 's|from "@/lib/hapage"|from "./hapage"|' \
  "$src/components/ha/PairDiagram.tsx" > "$here/PairDiagram.tsx"
echo "synced from $(git -C "$core" describe --tags --always 2>/dev/null || echo "$core")" > "$here/SOURCE"
