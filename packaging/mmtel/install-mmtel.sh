#!/usr/bin/env bash
# Builds and installs EasyIMS's MMTel server (easyims-mmtel) from the module
# EasyCore-MMTel at a tag (ADR-0047), as root.
#
#   install-mmtel.sh                      install the pin of source.env
#   install-mmtel.sh --tag T --commit C   install tag T (EasyManager's upgrade);
#                                         C is the 40-hex commit it must name
#   install-mmtel.sh --rollback           switch back to the previous build
#
# Layout (never edited by hand):
#   /usr/lib/easyims/go/<ver>/               the Go toolchain, sha256 checked
#   /var/lib/easyims/src/EasyCore-MMTel      the source cache (a git clone)
#   /usr/lib/easyims/mmtel/<commit12>/       easyims-mmtel and build.json
#   /usr/lib/easyims/mmtel/current, previous links to those directories
#   /usr/bin/easyims-mmtel                   link to current/easyims-mmtel
#
# The pin never downgrades: when the installed build has the pinned schema and
# a tag at or above the pinned tag, nothing is built. An unchanged build is
# not restarted; a failed restart switches back. With no route to the
# repository or to go.dev, the pin is installed from the build bundled in the
# release (mmtel/easyims-mmtel next to packaging/). EASY_OFFLINE=1 (an offline
# release install) goes straight to the bundled build.
#
# Prints one line per step, "mmtel: [NN%] text" (the progress the job shows),
# and a last line that says what was done. Exit codes:
#   0 done or unchanged   2 usage          3 not root       4 another run
#   5 the tag is not the commit given       6 repository or Go unreachable
#   7 the build failed    8 the restart failed, switched back
#   9 nothing to roll back to               10 the tag has another schema
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
# Paths and tools; the environment overrides are for the tests.
LIB=${MMTEL_LIB:-/usr/lib/easyims}
VAR=${MMTEL_VAR:-/var/lib/easyims}
BINLINK=${MMTEL_BINLINK:-/usr/bin/easyims-mmtel}
LOCK=${MMTEL_LOCK:-/run/easyims-mmtel-install.lock}
UNIT=${MMTEL_UNIT:-easyims-mmtel.service}
SYSTEMCTL=${MMTEL_SYSTEMCTL:-systemctl}
SETTLE=${MMTEL_SETTLE:-4}
# The bundled build: next to the script on a host (/usr/lib/easyims/mmtel-installer), or in a release.
BUNDLED=${MMTEL_BUNDLED:-$here/easyims-mmtel}
if [ -z "${MMTEL_BUNDLED:-}" ] && [ ! -x "$BUNDLED" ]; then BUNDLED=$here/../../mmtel/easyims-mmtel; fi
GO_BASE=${MMTEL_GO_BASE:-https://go.dev/dl}

say() { echo "mmtel: $*"; }
step() { # percent text
	echo "mmtel: [$1%] $2"
}
die() { # code text
	local code=$1
	shift
	echo "mmtel: $*" >&2
	exit "$code"
}

MODE=pin
TAG=
COMMIT=
while [ $# -gt 0 ]; do
	case "$1" in
	--tag)
		[ $# -ge 2 ] || die 2 "--tag needs a value"
		TAG=$2
		MODE=tag
		shift 2
		;;
	--commit)
		[ $# -ge 2 ] || die 2 "--commit needs a value"
		COMMIT=$2
		shift 2
		;;
	--rollback)
		MODE=rollback
		shift
		;;
	*) die 2 "unknown option $1 (--tag T --commit C, --rollback)" ;;
	esac
done
if [ "$MODE" = tag ]; then
	[[ $TAG =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 2 "--tag must look like v0.1.2"
	[[ $COMMIT =~ ^[0-9a-f]{40}$ ]] || die 2 "--commit must be the 40-hex commit of the tag"
elif [ -n "$COMMIT" ]; then
	die 2 "--commit goes with --tag"
fi

[ "$(id -u)" -eq 0 ] || [ "${MMTEL_ALLOW_NONROOT:-}" = 1 ] || die 3 "run as root"
exec 9>"$LOCK"
flock -n 9 || die 4 "another MMTel install is running"

# shellcheck source=/dev/null
. "${MMTEL_SOURCE_ENV:-$here/source.env}"
: "${SOURCE_REPO:?source.env: SOURCE_REPO}" "${SOURCE_TAG:?source.env: SOURCE_TAG}" "${SOURCE_REF:?source.env: SOURCE_REF}"
: "${GO_VERSION:?source.env: GO_VERSION}" "${GO_SHA256:?source.env: GO_SHA256}"
REPO=${MMTEL_REPO:-$SOURCE_REPO}

MM=$LIB/mmtel
SRC=$VAR/src/EasyCore-MMTel
GODIR=$LIB/go/$GO_VERSION

# ------------------------------------------------------------------ helpers

# The numbers of a vX.Y.Z tag, "X Y Z".
tag_nums() {
	local t=${1#v}
	echo "${t//./ }"
}
tag_minor() { tag_nums "$1" | cut -d' ' -f2; }
# tag_ge A B: A is at or above B.
tag_ge() {
	local a b i
	read -ra a <<<"$(tag_nums "$1")"
	read -ra b <<<"$(tag_nums "$2")"
	for i in 0 1 2; do
		[ "${a[$i]}" -gt "${b[$i]}" ] && return 0
		[ "${a[$i]}" -lt "${b[$i]}" ] && return 1
	done
	return 0
}
# jfield FILE KEY: a string or number of the flat build.json.
jfield() {
	sed -n "s/.*\"$2\": *\"\{0,1\}\([^\",}]*\)\"\{0,1\}.*/\1/p" "$1" 2>/dev/null | head -n1
}
# build_of NAME: the directory the link NAME in $MM points to ("" when none).
build_of() {
	local l=$MM/$1
	[ -L "$l" ] || return 0
	basename "$(readlink "$l")"
}
# unit_active: the MMTel service runs (so a changed binary needs a restart).
unit_active() { "$SYSTEMCTL" is-active --quiet "$UNIT"; }
# relink NAME TARGET: point the link NAME at the directory TARGET (atomic).
relink() {
	ln -sfn "$2" "$MM/.$1.new"
	mv -T "$MM/.$1.new" "$MM/$1"
}
# binlink: /usr/bin/easyims-mmtel is a link to the current build (also over
# a binary an older release installed there).
binlink() {
	ln -sfn "$MM/current/easyims-mmtel" "$BINLINK.new"
	mv -T "$BINLINK.new" "$BINLINK"
}

# restart_checked: restart the unit and see that it stays up.
restart_checked() {
	"$SYSTEMCTL" restart "$UNIT" || return 1
	local i=0
	while [ "$i" -lt "$SETTLE" ]; do
		sleep 1
		unit_active || return 1
		i=$((i + 1))
	done
	return 0
}

# switch_to DIR: make DIR the current build, keep the one it replaces as
# previous, point /usr/bin at it, restart the service when it runs and the
# binary changed. A restart that fails switches back.
switch_to() {
	local new=$1 old
	old=$(build_of current)
	if [ "$old" = "$new" ]; then
		binlink
		return 0
	fi
	[ -z "$old" ] || [ "$(build_of previous)" = "$old" ] || relink previous "$old"
	local oldprev
	oldprev=$(build_of previous)
	relink current "$new"
	binlink
	if unit_active; then
		step 90 "restarting $UNIT"
		if ! restart_checked; then
			if [ -n "$old" ]; then
				relink current "$old"
				binlink
				[ -z "$oldprev" ] || relink previous "$oldprev"
				"$SYSTEMCTL" restart "$UNIT" || true
				die 8 "the service did not stay up on $new: switched back to $old"
			fi
			die 8 "the service did not stay up on $new and there is no earlier build to go back to"
		fi
	fi
	return 0
}

# prune: only the current and the previous build stay.
prune() {
	local c p d
	c=$(build_of current)
	p=$(build_of previous)
	for d in "$MM"/*/; do
		[ ! -L "${d%/}" ] || continue
		d=$(basename "$d")
		[ "$d" = "$c" ] || [ "$d" = "$p" ] || rm -rf "${MM:?}/$d"
	done
}

# register_build BINARY TAG COMMIT: store a built binary as a build directory
# and name it in BUILD_DIR.
BUILD_DIR=
register_build() {
	local bin=$1 tag=$2 commit=$3 dir schema out
	out=$("$bin" -version) || die 7 "the new binary does not run"
	[ "$out" = "easyims-mmtel $tag $commit schema $(tag_minor "$tag")" ] ||
		die 7 "the new binary says '$out', expected the tag $tag, commit $commit and schema $(tag_minor "$tag")"
	schema=${out##* }
	dir=${commit:0:12}
	rm -rf "${MM:?}/$dir.new"
	install -d -m 0755 "$MM/$dir.new"
	install -m 0755 "$bin" "$MM/$dir.new/easyims-mmtel"
	printf '{"tag": "%s", "commit": "%s", "schema": %s, "built_at": "%s"}\n' "$tag" "$commit" "$schema" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$MM/$dir.new/build.json"
	rm -rf "${MM:?}/$dir"
	mv -T "$MM/$dir.new" "$MM/$dir"
	BUILD_DIR=$dir
}

# ------------------------------------------------------------ the toolchain

# ensure_go: the pinned toolchain under $GODIR, from the cache or go.dev.
ensure_go() {
	if [ -x "$GODIR/bin/go" ] && [ -f "$GODIR/.sha256" ] && [ "$(cat "$GODIR/.sha256")" = "$GO_SHA256" ]; then
		return 0
	fi
	step 20 "downloading Go $GO_VERSION"
	local tmp tgz
	tmp=$(mktemp -d "$VAR/.go.XXXXXX") || die 7 "cannot make a work directory under $VAR"
	tgz=$tmp/go.tgz
	if ! curl -fsSL --retry 2 --connect-timeout 15 -o "$tgz" "$GO_BASE/go$GO_VERSION.linux-amd64.tar.gz"; then
		rm -rf "$tmp"
		WHY="Go $GO_VERSION cannot be downloaded from $GO_BASE"
		return 1
	fi
	if [ "$(sha256sum "$tgz" | cut -d' ' -f1)" != "$GO_SHA256" ]; then
		rm -rf "$tmp"
		die 7 "the Go $GO_VERSION download does not match its pinned sha256: refusing it"
	fi
	# This function runs inside a condition, where set -e does not apply: every step is checked.
	if ! { mkdir "$tmp/x" && tar -C "$tmp/x" -xzf "$tgz" && [ -x "$tmp/x/go/bin/go" ]; }; then
		rm -rf "$tmp"
		die 7 "the Go $GO_VERSION archive does not unpack here (tar failed)"
	fi
	if ! { echo "$GO_SHA256" >"$tmp/x/go/.sha256" && install -d -m 0755 "$LIB/go" && rm -rf "$GODIR" && mv -T "$tmp/x/go" "$GODIR"; }; then
		rm -rf "$tmp"
		die 7 "cannot install Go $GO_VERSION under $LIB/go"
	fi
	rm -rf "$tmp"
}

# ------------------------------------------------------------- the source

# fetch_source TAG COMMIT: the tag in the source cache, checked out. Returns 1
# when the repository cannot be reached and the cache does not have the tag.
fetch_source() {
	local tag=$1 commit=$2 got
	command -v git >/dev/null || die 7 "git is not installed (install.sh installs it)"
	# This function runs inside a condition, where set -e does not apply: every step is checked.
	if [ ! -d "$SRC/.git" ]; then
		{ install -d -m 0755 "$(dirname "$SRC")" && rm -rf "$SRC" && git init -q "$SRC" && git -C "$SRC" remote add origin "$REPO"; } ||
			die 7 "cannot set up the source cache $SRC"
	fi
	git -C "$SRC" remote set-url origin "$REPO" || die 7 "cannot set up the source cache $SRC"
	if ! git -C "$SRC" rev-parse -q --verify "refs/tags/$tag^{commit}" >/dev/null 2>&1; then
		step 30 "fetching $tag from $REPO"
		if ! git -C "$SRC" fetch -q --force --no-tags origin "refs/tags/$tag:refs/tags/$tag" 2>/dev/null; then
			WHY="$REPO cannot be reached (or has no tag $tag)"
			return 1
		fi
	fi
	got=$(git -C "$SRC" rev-parse "refs/tags/$tag^{commit}")
	if [ "$got" != "$commit" ]; then
		# a tag the cache holds may have been fetched before it moved: look once more
		git -C "$SRC" fetch -q --force --no-tags origin "refs/tags/$tag:refs/tags/$tag" 2>/dev/null || true
		got=$(git -C "$SRC" rev-parse "refs/tags/$tag^{commit}")
	fi
	[ "$got" = "$commit" ] || die 5 "the tag $tag is commit $got, not $commit: refusing it"
	{ git -C "$SRC" checkout -q --force --detach "$commit" && git -C "$SRC" clean -qfdx; } || die 7 "cannot check out $tag in $SRC"
}

# build_tag TAG COMMIT: compile it into BUILD_DIR. Returns 1 when the Go
# modules cannot be downloaded (the same as an unreachable repository).
build_tag() {
	local tag=$1 commit=$2 tmp rc=0
	tmp=$(mktemp -d "$VAR/.mmtel-build.XXXXXX")
	install -d -m 0755 "$VAR/build"
	step 50 "building $tag"
	(
		cd "$SRC"
		export CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-mod=readonly GOPATH="$VAR/build/gopath" GOCACHE="$VAR/build/gocache" GOPROXY="${MMTEL_GOPROXY:-https://proxy.golang.org,direct}"
		"$GODIR/bin/go" mod download || exit 66
		"$GODIR/bin/go" build -trimpath -mod=readonly -ldflags "-s -w -X main.version=$tag -X main.commit=$commit" -o "$tmp/easyims-mmtel" ./cmd/easyims-mmtel
	) >"$tmp/build.log" 2>&1 || rc=$?
	if [ "$rc" -ne 0 ]; then
		tail -n 5 "$tmp/build.log" | sed 's/^/mmtel: build: /' >&2
		rm -rf "$tmp"
		if [ "$rc" -eq 66 ]; then
			WHY="the Go modules of $tag cannot be downloaded"
			return 1
		fi
		die 7 "the build of $tag failed"
	fi
	step 70 "checking the new binary"
	register_build "$tmp/easyims-mmtel" "$tag" "$commit"
	rm -rf "$tmp"
}

# bundled_install: the pin from the build in the release (no network).
bundled_install() {
	local out tag commit
	[ -x "$BUNDLED" ] || die 6 "the repository or Go cannot be reached, and this release has no bundled build"
	out=$("$BUNDLED" -version) || die 6 "the repository cannot be reached and the bundled build does not run"
	[ "$out" = "easyims-mmtel $SOURCE_TAG $SOURCE_REF schema $(tag_minor "$SOURCE_TAG")" ] ||
		die 6 "the repository cannot be reached and the bundled build ($out) is not the pin $SOURCE_TAG"
	tag=$SOURCE_TAG
	commit=$SOURCE_REF
	register_build "$BUNDLED" "$tag" "$commit"
	switch_to "$BUILD_DIR"
	prune
	say "offline: installed the bundled build of $tag $commit"
}

# ------------------------------------------------------------------- modes

install -d -m 0755 "$MM" "$VAR"

if [ "$MODE" = rollback ]; then
	prev=$(build_of previous)
	cur=$(build_of current)
	[ -n "$prev" ] && [ -d "$MM/$prev" ] || die 9 "there is no previous build to roll back to"
	step 40 "switching back to $(jfield "$MM/$prev/build.json" tag) $prev"
	[ -z "$cur" ] || relink previous "$cur"
	relink current "$prev"
	binlink
	if unit_active; then
		step 90 "restarting $UNIT"
		if ! restart_checked; then
			[ -z "$cur" ] || relink current "$cur"
			relink previous "$prev"
			binlink
			"$SYSTEMCTL" restart "$UNIT" || true
			die 8 "the service did not stay up on $prev: switched back to ${cur:-the build before}"
		fi
	fi
	say "rolled back to $(jfield "$MM/$prev/build.json" tag) $prev (was $(jfield "$MM/$cur/build.json" tag) $cur)"
	exit 0
fi

pin_schema=$(tag_minor "$SOURCE_TAG")
cur=$(build_of current)
cur_tag=
cur_commit=
cur_schema=
if [ -n "$cur" ] && [ -f "$MM/$cur/build.json" ]; then
	cur_tag=$(jfield "$MM/$cur/build.json" tag)
	cur_commit=$(jfield "$MM/$cur/build.json" commit)
	cur_schema=$(jfield "$MM/$cur/build.json" schema)
fi

if [ "$MODE" = tag ]; then
	[ "$(tag_minor "$TAG")" = "$pin_schema" ] ||
		die 10 "$TAG reads schema $(tag_minor "$TAG"), this EasyIMS renders schema $pin_schema: another schema comes with an EasyIMS upgrade"
	want_tag=$TAG
	want_commit=$COMMIT
	if [ "$cur_commit" = "$want_commit" ] && [ "$cur_tag" = "$want_tag" ]; then
		say "unchanged: $want_tag is installed"
		exit 0
	fi
else
	want_tag=$SOURCE_TAG
	want_commit=$SOURCE_REF
	if [ -n "$cur_tag" ] && [ "$cur_schema" = "$pin_schema" ] && tag_ge "$cur_tag" "$SOURCE_TAG" &&
		{ [ "$cur_tag" != "$SOURCE_TAG" ] || [ "$cur_commit" = "$SOURCE_REF" ]; } &&
		[ -x "$BINLINK" ] && [ "$(readlink "$BINLINK")" = "$MM/current/easyims-mmtel" ]; then
		say "unchanged: $cur_tag is installed (the pin is $SOURCE_TAG)"
		exit 0
	fi
fi

step 5 "installing $want_tag ($want_commit)"
# WHY says what could not be reached when a step returns 1.
WHY="the repository or Go cannot be reached"
fallback=0
if [ "${EASY_OFFLINE:-}" = 1 ]; then
	fallback=1
elif ! ensure_go; then
	fallback=1
elif ! fetch_source "$want_tag" "$want_commit"; then
	fallback=1
fi
if [ "$fallback" = 0 ]; then
	if build_tag "$want_tag" "$want_commit"; then
		switch_to "$BUILD_DIR"
		prune
		say "installed $want_tag $want_commit (schema $(tag_minor "$want_tag"))"
		exit 0
	fi
	fallback=1
fi
if [ "$MODE" = pin ]; then
	[ "${EASY_OFFLINE:-}" = 1 ] || say "$WHY: installing the bundled build"
	bundled_install
	exit 0
fi
die 6 "$WHY"
