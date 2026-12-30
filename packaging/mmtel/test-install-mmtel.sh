#!/usr/bin/env bash
# Tests install-mmtel.sh with no network and no root: a local git repository
# with tags stands in for EasyCore-MMTel, a fake "go" for the toolchain and a
# fake "systemctl" for the unit. Run: packaging/mmtel/test-install-mmtel.sh
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
fails=0
n=0

ok() { n=$((n + 1)); echo "ok $n - $1"; }
bad() { n=$((n + 1)); fails=$((fails + 1)); echo "not ok $n - $1" >&2; }
check() { # description command...
	local d=$1
	shift
	if "$@"; then ok "$d"; else bad "$d"; fi
}
contains() { grep -qF -- "$2" <<<"$1"; }

# --- the fake repository: tags v0.1.0, v0.1.1, v0.2.0
repo=$t/repo
git init -q "$repo"
git -C "$repo" config user.name t
git -C "$repo" config user.email t@example.invalid
mkdir -p "$repo/cmd/easyims-mmtel"
c() { git -C "$repo" rev-parse "$1^{commit}"; }
for v in v0.1.0 v0.1.1 v0.2.0; do
	echo "$v" >"$repo/VERSION"
	git -C "$repo" add -A
	git -C "$repo" commit -q -m "$v"
	git -C "$repo" tag "$v"
done
c010=$(c v0.1.0)
c011=$(c v0.1.1)
c020=$(c v0.2.0)

# --- the fake toolchain: go build writes a script that answers -version
fakego=$t/go
cat >"$fakego" <<'G'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_LOG/go.calls"
case "$1" in
mod) exit 0 ;;
build)
	ver=; com=; out=
	while [ $# -gt 0 ]; do
		case "$1" in
		-ldflags) ver=$(sed -n 's/.*-X main.version=\([^ ]*\).*/\1/p' <<<"$2"); com=$(sed -n 's/.*-X main.commit=\([^ ]*\).*/\1/p' <<<"$2"); shift ;;
		-o) out=$2; shift ;;
		esac
		shift
	done
	minor=${ver#v0.}; minor=${minor%%.*}
	printf '#!/bin/sh\n[ "$1" = -version ] && echo "easyims-mmtel %s %s schema %s"\n' "$ver" "$com" "$minor" >"$out"
	chmod +x "$out"
	;;
esac
G
chmod +x "$fakego"

# fresh NAME: a new host root in $t/NAME; sets H (its root) and the environment.
fresh() {
	H=$t/$1
	mkdir -p "$H/lib/go/1.27.5/bin" "$H/var" "$H/bin" "$H/log"
	cp "$fakego" "$H/lib/go/1.27.5/bin/go"
	echo 0123 >"$H/lib/go/1.27.5/.sha256"
	echo inactive >"$H/unit"
	: >"$H/log/go.calls"
	: >"$H/log/systemctl.calls"
	cat >"$H/systemctl" <<'S'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_LOG/systemctl.calls"
case "$1" in
is-active) [ "$(cat "$FAKE_HOST/unit")" = active ] ;;
restart) [ ! -e "$FAKE_HOST/restart-fails" ] || { echo inactive >"$FAKE_HOST/unit"; exit 1; } ;;
esac
S
	chmod +x "$H/systemctl"
	export FAKE_LOG=$H/log FAKE_HOST=$H
	export MMTEL_LIB=$H/lib MMTEL_VAR=$H/var MMTEL_BINLINK=$H/bin/easyims-mmtel MMTEL_LOCK=$H/lock
	export MMTEL_SYSTEMCTL=$H/systemctl MMTEL_SETTLE=0 MMTEL_ALLOW_NONROOT=1 MMTEL_REPO=$repo
	export MMTEL_BUNDLED=$H/none MMTEL_SOURCE_ENV=$H/source.env MMTEL_GO_BASE=file://$H/nowhere
	pin v0.1.0 "$c010"
}
# pin TAG COMMIT: the host's source.env.
pin() {
	cat >"$H/source.env" <<E2
SOURCE_REPO=https://example.invalid/EasyCore-MMTel
SOURCE_TAG=$1
SOURCE_REF=$2
GO_VERSION=1.27.5
GO_SHA256=0123
E2
}
run() { out=$("$here/install-mmtel.sh" "$@" 2>&1) && rc=0 || rc=$?; }
ver() { "$H/bin/easyims-mmtel" -version; }
calls() { wc -l <"$H/log/go.calls" | tr -d ' '; }

# 1. a fresh install of the pin
fresh a
run
check "the pin installs" [ "$rc" = 0 ]
check "it says what it installed" contains "$out" "installed v0.1.0 $c010"
check "/usr/bin links to the build" [ "$(ver)" = "easyims-mmtel v0.1.0 $c010 schema 1" ]
check "build.json is written" contains "$(cat "$H/lib/mmtel/${c010:0:12}/build.json")" '"schema": 1'
check "no previous build yet" [ ! -e "$H/lib/mmtel/previous" ]

# 2. an unchanged pin builds nothing
before=$(calls)
run
check "an unchanged pin exits 0" [ "$rc" = 0 ]
check "it says unchanged" contains "$out" "unchanged"
check "it built nothing" [ "$(calls)" = "$before" ]

# 3. an upgrade keeps the previous build and restarts a running unit
echo active >"$H/unit"
run --tag v0.1.1 --commit "$c011"
check "the upgrade works" [ "$rc" = 0 ]
check "the new tag is current" [ "$(ver)" = "easyims-mmtel v0.1.1 $c011 schema 1" ]
check "the old build is kept as previous" [ -d "$H/lib/mmtel/${c010:0:12}" ] && [ "$(basename "$(readlink "$H/lib/mmtel/previous")")" = "${c010:0:12}" ]
check "the unit was restarted" grep -q '^restart ' "$H/log/systemctl.calls"

# 4. the pin never downgrades
before=$(calls)
run
check "the pin leaves a newer patch of its schema" contains "$out" "unchanged"
check "and builds nothing" [ "$(calls)" = "$before" ]
check "the newer build still runs" [ "$(ver)" = "easyims-mmtel v0.1.1 $c011 schema 1" ]

# 5. a tag that is another commit is refused
run --tag v0.1.1 --commit "$c010"
check "a wrong commit exits 5" [ "$rc" = 5 ]
run --tag v0.1.1 --commit abc
check "a malformed commit is a usage error" [ "$rc" = 2 ]

# 6. another schema is refused for an upgrade
run --tag v0.2.0 --commit "$c020"
check "another schema exits 10" [ "$rc" = 10 ]

# 7. rollback, and again (it swaps), and nothing to roll back to
run --rollback
check "rollback works" [ "$rc" = 0 ] && [ "$(ver)" = "easyims-mmtel v0.1.0 $c010 schema 1" ]
run --rollback
check "a second rollback swaps back" [ "$(ver)" = "easyims-mmtel v0.1.1 $c011 schema 1" ]
fresh b
run
run --rollback
check "no previous build exits 9" [ "$rc" = 9 ]

# 8. a restart that fails switches back
fresh c
run
echo active >"$H/unit"
touch "$H/restart-fails"
run --tag v0.1.1 --commit "$c011"
check "a failed restart exits 8" [ "$rc" = 8 ]
check "and the old build is current again" [ "$(ver)" = "easyims-mmtel v0.1.0 $c010 schema 1" ]
rm -f "$H/restart-fails"

# 9. a pin above the installed tag replaces it
fresh d
run
pin v0.1.1 "$c011"
run
check "a newer pin is installed" [ "$rc" = 0 ] && [ "$(ver)" = "easyims-mmtel v0.1.1 $c011 schema 1" ]

# 10. the offline fallback
fresh e
export MMTEL_REPO=$t/no-such-repo
# shellcheck disable=SC2016
printf '#!/bin/sh\n[ "$1" = -version ] && echo "easyims-mmtel v0.1.0 %s schema 1"\n' "$c010" >"$H/bundled"
chmod +x "$H/bundled"
export MMTEL_BUNDLED=$H/bundled
run
check "offline installs the bundled build" [ "$rc" = 0 ] && contains "$out" "offline: installed the bundled build of v0.1.0"
check "it runs" [ "$(ver)" = "easyims-mmtel v0.1.0 $c010 schema 1" ]
fresh f
export MMTEL_REPO=$t/no-such-repo
run --tag v0.1.1 --commit "$c011"
check "an upgrade with no route exits 6" [ "$rc" = 6 ]
unset MMTEL_REPO
export MMTEL_REPO=$repo

# 11. a bad Go download is refused
fresh g
rm -rf "$H/lib/go"
mkdir -p "$H/nowhere"
run
check "no cached Go and no route falls back, or fails with 6" [ "$rc" = 6 ]
check "it says Go cannot be downloaded" contains "$out" "Go 1.27.5 cannot be downloaded"

# 12. a Go download that matches its sha256 but does not unpack stops the install (7), never "unreachable"
fresh h
rm -rf "$H/lib/go"
mkdir -p "$H/dl"
echo "not a tar archive" >"$H/dl/go1.27.5.linux-amd64.tar.gz"
sum=$(sha256sum "$H/dl/go1.27.5.linux-amd64.tar.gz" | cut -d' ' -f1)
sed -i "s/^GO_SHA256=.*/GO_SHA256=$sum/" "$H/source.env"
export MMTEL_GO_BASE=file://$H/dl
run --tag v0.1.1 --commit "$c011"
check "an archive that does not unpack exits 7" [ "$rc" = 7 ]
check "it says the archive does not unpack" contains "$out" "does not unpack"
check "no half-installed Go is left" [ ! -e "$H/lib/go/1.27.5" ]

echo "$((n - fails))/$n passed"
[ "$fails" = 0 ]
