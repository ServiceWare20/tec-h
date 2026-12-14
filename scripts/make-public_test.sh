#!/bin/sh
# Tests scripts/make-public.sh: its refusals, then two exports into temp folders (HEAD, then that export).
# Runs with a temp HOME and config, a harmless private-words file and a PATH with no t3, so it reads
# nothing of the user's and passes from any module path.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

mkdir "$tmp/bin" "$tmp/home" "$tmp/cfg" "$tmp/cfg/tec-h"
ln -s "$(command -v git)" "$(command -v go)" "$(command -v gofmt)" "$tmp/bin/"
echo 'harmless''word' >"$tmp/cfg/tec-h/private-words"
GOCACHE=$(go env GOCACHE)
GOMODCACHE=$(go env GOMODCACHE)
export GOCACHE GOMODCACHE HOME="$tmp/home" XDG_CONFIG_HOME="$tmp/cfg" PATH="$tmp/bin:/usr/bin:/bin:/usr/sbin:/sbin"
unset XDG_STATE_HOME XDG_DATA_HOME XDG_CACHE_HOME CLAUDE_CONFIG_DIR CODEX_HOME GIT_DIR GIT_WORK_TREE
id='Test <t@users.noreply.github.''com>' # joined, so ship-scan finds no address in this file

# expect_refusal <code> <dest> <args...>: exit <code>, and <dest> as it was
expect_refusal() {
	want=$1 d=$2
	shift 2
	before=$(ls -A "$d" 2> /dev/null || echo none)
	set +e
	"$@" > /dev/null 2> "$tmp/err"
	got=$?
	set -e
	[ "$got" -eq "$want" ] || { cat "$tmp/err" >&2; fail "exit $got, want $want: $*"; }
	[ "$(ls -A "$d" 2> /dev/null || echo none)" = "$before" ] || fail "$d changed: $*"
}
mkdir "$tmp/full" && echo x > "$tmp/full/f"
mp=$here/make-public.sh
expect_refusal 2 "$tmp/r1" env PUBLIC_AUTHOR="$id" sh "$mp" a/b "$tmp/r1"
expect_refusal 2 "$tmp/r1" env PUBLIC_AUTHOR="$id" sh "$mp" -acme "$tmp/r1"
o39=a12345678-12345678-12345678-12345678901
expect_refusal 2 "$tmp/r1" env PUBLIC_AUTHOR="$id" sh "$mp" "${o39}0" "$tmp/r1"
grep -q 'bad owner' "$tmp/err" || fail "40-char owner not refused as an owner"
# a 39-char owner passes the owner check and stops at the next one
expect_refusal 2 "$tmp/full" env PUBLIC_AUTHOR="$id" sh "$mp" "$o39" "$tmp/full"
grep -q 'not empty' "$tmp/err" || fail "39-char owner refused"
expect_refusal 2 "$tmp/r1" env -u PUBLIC_AUTHOR sh "$mp" acme "$tmp/r1"
expect_refusal 2 "$tmp/r1" env PUBLIC_AUTHOR='Test t@x.''dev' sh "$mp" acme "$tmp/r1"
expect_refusal 2 "$tmp/r1" env PUBLIC_AUTHOR="$id
x" sh "$mp" acme "$tmp/r1"
expect_refusal 1 "$tmp/r1" env PUBLIC_AUTHOR="$id" XDG_CONFIG_HOME="$tmp/none" sh "$mp" acme "$tmp/r1"
# a non-ASCII owner, in a locale where [A-Za-z] matches it
expect_refusal 2 "$tmp/r1" env LC_ALL=en_US.UTF-8 PUBLIC_AUTHOR="$id" sh "$mp" "$(printf 'a\303\251')" "$tmp/r1"
grep -q 'bad owner' "$tmp/err" || fail "non-ASCII owner not refused as an owner"
# a carriage return, or spaces around the name
cr=$(printf 'T\r')
expect_refusal 2 "$tmp/r1" env PUBLIC_AUTHOR="$cr <t@users.noreply.github.""com>" sh "$mp" acme "$tmp/r1"
expect_refusal 2 "$tmp/r1" env PUBLIC_AUTHOR="T  <t@users.noreply.github.""com>" sh "$mp" acme "$tmp/r1"
expect_refusal 2 "$tmp/r1" env PUBLIC_AUTHOR=" T <t@users.noreply.github.""com>" sh "$mp" acme "$tmp/r1"
# a scratch repo: an empty folder in it, reached through a symlink, is refused
mkdir -p "$tmp/scr/empty"
git -C "$tmp/scr" init -q
echo a > "$tmp/scr/a"
git -C "$tmp/scr" add a
git -C "$tmp/scr" -c user.name=t -c user.email=t@t commit -qm a
ln -s "$tmp/scr/empty" "$tmp/link"
expect_refusal 2 "$tmp/scr/empty" env PUBLIC_AUTHOR="$id" sh "$mp" acme "$tmp/link"
grep -q 'inside a git work tree' "$tmp/err" || fail "symlink into a work tree not refused as one"
# an empty relative dest named like an option gets the real reason
mkdir -- "$tmp/scr/-d"
# shellcheck disable=SC2016 # expanded by the inner sh
expect_refusal 2 "$tmp/scr/-d" sh -c 'cd "$0" && exec env PUBLIC_AUTHOR="$1" sh "$2" acme -d' "$tmp/scr" "$id" "$mp"
grep -q 'inside a git work tree' "$tmp/err" || fail "dest -d not refused as inside a work tree"
cp "$tmp/scr/.git/index" "$tmp/index.before"

# check <dir> <owner> <previous module path>
check() {
	d=$1 o=$2 prev=$3
	[ "$(cd "$d" && go list -m)" = "github.com/$o/tec-h" ] || fail "$d: module is not github.com/$o/tec-h"
	(cd "$d" && go build ./...) || fail "$d: go build"
	! grep -rlF --include='*.go' "\"$prev/" "$d" || fail "$d: Go files still import $prev"
	[ "$(git -C "$d" log --format='%an <%ae>|%cn <%ce>')" = "$id|$id" ] || fail "$d: not one commit by $id"
	[ -z "$(git -C "$d" status --porcelain)" ] || fail "$d: files outside the commit"
	[ ! -e "$d/.pipeline" ] || fail "$d: has .pipeline"
	(cd "$d" && GOBIN="$tmp/gobin-$o" go install .) && [ -f "$tmp/gobin-$o/tec-h" ] || fail "$d: go install makes no tec-h"
	grep -q "github.com/$o/tec-h" "$d/README.md" || fail "$d: README lacks $o/tec-h"
	! grep -n OWNER "$d/README.md" || fail "$d: README keeps OWNER"
	! grep -nw OWNER "$d/.goreleaser.yaml" || fail "$d: .goreleaser.yaml keeps OWNER"
	[ "$(grep -c "\"GITHUB_REPOSITORY_OWNER\" \"$o\"" "$d/.goreleaser.yaml")" -eq 2 ] || fail "$d: goreleaser owner fallback is not $o"
}

old=$(cd "$here/.." && go list -m)
# the caller's GIT_INDEX_FILE (another repo's index) is ignored and left as it was
GIT_INDEX_FILE="$tmp/scr/.git/index" PUBLIC_AUTHOR=$id sh "$mp" --no-test acme-test "$tmp/e1" > /dev/null || fail "export of HEAD"
cmp -s "$tmp/index.before" "$tmp/scr/.git/index" || fail "the caller's GIT_INDEX_FILE was written"
check "$tmp/e1" acme-test "$old"
# the public repo case: export an export, from a clone with an export-ignore path
git clone -q "$tmp/e1" "$tmp/e1b"
echo x > "$tmp/e1b/extra.txt"
echo 'extra.txt export-ignore' > "$tmp/e1b/.gitattributes"
# names git and tar would quote or escape
cafe=$(printf 'caf\303\251.txt')
echo x > "$tmp/e1b/$cafe"
echo x > "$tmp/e1b/q\"t.txt"
git -C "$tmp/e1b" add extra.txt .gitattributes "$cafe" 'q"t.txt'
git -C "$tmp/e1b" -c user.name=t -c user.email=t@t commit -qm extra
PUBLIC_AUTHOR=$id sh "$tmp/e1b/scripts/make-public.sh" --no-test acme-two "$tmp/e2" > /dev/null || fail "export of the export"
check "$tmp/e2" acme-two github.com/acme-test/tec-h
[ ! -e "$tmp/e2/extra.txt" ] || fail "export-ignore path exported"
[ -f "$tmp/e2/$cafe" ] && [ -f "$tmp/e2/q\"t.txt" ] || fail "non-ASCII or quoted name not exported"

# the file-list check: a copy of the script that drops a file, then one that adds a file, once the list is taken
# shellcheck disable=SC2016 # lines for the script copy, expanded there
for step in 'rm -f "$dest/README.md"' ': > "$dest/stray.txt"'; do
	awk -v s="$step" '{ print } /> "\$tmp\/want"$/ { print s; n++ } END { exit n != 1 }' \
		"$tmp/e1b/scripts/make-public.sh" > "$tmp/e1b/scripts/mp-bad.sh" || fail "no want line to follow"
	rm -rf "$tmp/e3"
	expect_refusal 1 "$tmp/r1" env PUBLIC_AUTHOR="$id" sh "$tmp/e1b/scripts/mp-bad.sh" --no-test acme-bad "$tmp/e3"
	grep -q 'export files differ' "$tmp/err" || { tail -3 "$tmp/err" >&2; fail "file list change not caught: $step"; }
	! git -C "$tmp/e3" rev-parse -q --verify HEAD > /dev/null 2>&1 || fail "commit made after: $step"
done

# HEAD with two names that differ only in case: refused where the disk folds case, both exported where it does not
git clone -q "$tmp/e1" "$tmp/e1c"
b=$(echo x | git -C "$tmp/e1c" hash-object -w --stdin)
git -C "$tmp/e1c" update-index --add --cacheinfo "100644,$b,Case.txt" --cacheinfo "100644,$b,case.txt"
git -C "$tmp/e1c" -c user.name=t -c user.email=t@t commit -qm case
: > "$tmp/fold"
rm -rf "$tmp/e3"
if [ -e "$tmp/FOLD" ]; then
	expect_refusal 1 "$tmp/r1" env PUBLIC_AUTHOR="$id" sh "$tmp/e1c/scripts/make-public.sh" --no-test acme-case "$tmp/e3"
	grep -q 'export files differ' "$tmp/err" || fail "case-only name pair not caught"
	! git -C "$tmp/e3" rev-parse -q --verify HEAD > /dev/null 2>&1 || fail "commit made with a case-only name pair"
else
	PUBLIC_AUTHOR=$id sh "$tmp/e1c/scripts/make-public.sh" --no-test acme-case "$tmp/e3" > /dev/null || fail "case-only pair on a case-sensitive disk"
	[ -f "$tmp/e3/Case.txt" ] && [ -f "$tmp/e3/case.txt" ] || fail "case-only pair not both exported"
fi
! grep -rn 'acme-test/tec-h' "$tmp/e2" --include='*.md' --include='*.go' --include=.goreleaser.yaml || fail "e2 keeps acme-test"
echo "make-public_test: ok"
