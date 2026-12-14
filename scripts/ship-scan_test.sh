#!/bin/sh
# Tests scripts/ship-scan.sh on planted dist folders, then on two real builds of this repo
# (without and with -trimpath). Run: run-capped 300 sh scripts/ship-scan_test.sh
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# Fake samples are joined at run time so this file holds no hit of its own (ship-scan.sh scans it too).
# A fake t3 with one machine label in spaced JSON (it hangs when T3_HANG is set), and a git
# config with a known name and address.
label=planted-"box"
gitname=Planted' Person'
gitmail=someone@example.'com'
mkdir "$tmp/fakebin"
# shellcheck disable=SC2016 # $T3_HANG is for the fake t3
printf '#!/bin/sh\n[ -z "${T3_HANG:-}" ] || sleep 60\necho %s\n' "'[{\"environmentId\": \"1\", \"label\": \"$label\"}]'" > "$tmp/fakebin/t3"
chmod 755 "$tmp/fakebin/t3"
printf '[user]\n\tname = %s\n\temail = %s\n' "$gitname" "$gitmail" > "$tmp/gitconfig"

# mkdist <dir> <text for the binary> <text for README.md>: a dist folder with one archive, owned
# by 0:0 with no names as make dist writes it, unless OWNED=1 keeps the current user in the headers.
mkdist() {
	d=$1
	rm -rf "$d" "$tmp/stage"
	mkdir -p "$d" "$tmp/stage"
	printf '\177ELF\0\0\0%s\0\0clean string here\0' "$2" > "$tmp/stage/tec-h"
	printf '# tec-h\n%s\n' "$3" > "$tmp/stage/README.md"
	if [ "${OWNED:-}" = 1 ]; then set --; else set -- --owner=0 --group=0 --numeric-owner; fi
	tar --format ustar "$@" -czf "$d/tec-h_v0_linux_amd64.tar.gz" -C "$tmp/stage" tec-h README.md
	cp "$tmp/stage/README.md" "$d/"
	cp "$here/get-tec-h.sh" "$d/"
}
# Every scan reads private-words from $xdg, never the owner's real one.
xdg="$tmp/xdg"
# scan <dir>: runs the scan outside any git repo, with the fake t3 and git config.
scan() { (cd "$tmp" && PATH="$tmp/fakebin:$PATH" GIT_CONFIG_GLOBAL="$tmp/gitconfig" GIT_CONFIG_NOSYSTEM=1 XDG_CONFIG_HOME="$xdg" sh "$here/ship-scan.sh" "$1"); }

# check <exit> <dir> <what> [match]: scanning <dir> exits <exit>, and names [match] if given.
check() {
	set +e
	scan "$2" > "$tmp/out" 2>&1
	rc=$?
	set -e
	[ $rc = "$1" ] || fail "$3: exit $rc, want $1: $(cat "$tmp/out")"
	[ -z "${4:-}" ] || grep -qF "$4" "$tmp/out" || fail "'$4' not named: $(cat "$tmp/out")"
}
# expect <exit> <binary text> <readme text> [match]: the same for a dist made by mkdist.
expect() {
	mkdist "$tmp/d" "$2" "$3"
	check "$1" "$tmp/d" "binary '$2', readme '$3'" "${4:-}"
}

expect 0 'nothing here' 'Run tec-h setup.'
expect 1 "$HOME/Work/tec-h/main.go" '' "tec-h_v0_linux_amd64.tar.gz/tec-h: $HOME"
expect 1 "$(id -un)" '' "$(id -un)"
expect 1 '' "ssh $label" "README.md: $label"
expect 1 'token gh''p_0123456789abcdefghij' '' 'gh''p_0123456789abcdefghij'
expect 1 '' 'github''_pat_0123' 'github''_pat_0123'
expect 1 '-----BEGIN OPENSSH PRIVATE'' KEY-----' '' 'PRIVATE KEY'
expect 1 '' 'box.tail1234.ts''.net' 'box.tail1234.ts''.net'
expect 1 'sk-ant-api03-''abcdefghijklmnopqrstuvwxyz' '' 'sk-ant-api03'
expect 1 'xxsk-ant-api03-''abcdefghijklmnopqrstuvwxyz' '' 'sk-ant-api03'
expect 1 '' "by $gitname" "README.md: $gitname"
# A hung t3 does not hang the scan: past the time limit its labels are skipped.
export T3_HANG=1
start=$(date +%s)
expect 0 '' "ssh $label"
[ $(($(date +%s) - start)) -lt 30 ] || fail "a hung t3 held the scan"
unset T3_HANG
expect 0 'desk-abcdefghijklmnopqrstuvwxyz' ''
expect 1 'mail a.b@example.''com' '' 'a.b@example.''com'
expect 1 '' 'x@foo.''ro' 'x@foo.''ro'
expect 0 'quit@quit.force focus.next@order.mexyz' ''
# An address glued to the next string: the pattern misses it (its \b keeps key names such as
# focus.next at order.me out), so only the builder's own git address is caught there.
expect 0 'other@example.comfoo' ''
expect 1 "${gitmail}foo" '' "$gitmail"
expect 1 '' 'Get T3 from TO''DO.' 'README.md: TO''DO'
# Private words: a word in $xdg/tec-h/private-words is a hit, and in the old $xdg/t3c one until
# that folder has moved; with neither file it is not.
mkdir -p "$xdg/tec-h"
echo 'quokka-zebra' > "$xdg/tec-h/private-words"
expect 1 '' 'ask quokka-zebra' 'README.md: quokka-zebra'
mv "$xdg/tec-h" "$xdg/t3c"
expect 1 '' 'ask quokka-zebra' 'README.md: quokka-zebra'
rm -r "$xdg"
expect 0 '' 'ask quokka-zebra'
# An archive written as the current user carries the user name in its tar headers.
OWNED=1 expect 1 'nothing here' '' "tec-h_v0_linux_amd64.tar.gz (tar header): $(id -un)"

# The scanner's own files hold no hit, so a source scan covers them too; a real token in them still fails.
mkdir "$tmp/self"
cp "$here/ship-scan.sh" "$here/ship-scan_test.sh" "$tmp/self/"
check 0 "$tmp/self" 'scanner files'
tok=gh''p_$(printf 'a1b2c3d4e5f6%.0s' 1 2 3)
echo "tok=$tok" >> "$tmp/self/ship-scan.sh"
check 1 "$tmp/self" 'token in ship-scan.sh' "ship-scan.sh: $tok"
cp "$here/ship-scan.sh" "$tmp/self/"
echo 'host=mybox.tail9.ts''.net' >> "$tmp/self/ship-scan_test.sh"
check 1 "$tmp/self" 'tailnet name in ship-scan_test.sh' 'ship-scan_test.sh: mybox.tail9.ts''.net'

# Real builds: without -trimpath the binary holds the build paths; a release build is clean.
cd "$here/.."
CGO_ENABLED=0 go build -o "$tmp/real/tec-h" .
mkdir "$tmp/real/d"
tar -czf "$tmp/real/d/tec-h_v0_raw.tar.gz" -C "$tmp/real" tec-h
if XDG_CONFIG_HOME="$xdg" sh "$here/ship-scan.sh" "$tmp/real/d" > "$tmp/out" 2>&1; then fail "build without -trimpath passed"; fi
CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o "$tmp/real/tec-h" .
rm "$tmp/real/d/tec-h_v0_raw.tar.gz"
tar --format ustar --owner=0 --group=0 --numeric-owner -czf "$tmp/real/d/tec-h_v0_release.tar.gz" -C "$tmp/real" tec-h
XDG_CONFIG_HOME="$xdg" sh "$here/ship-scan.sh" "$tmp/real/d" > "$tmp/out" 2>&1 || fail "release build has hits: $(cat "$tmp/out")"

echo "ship-scan.sh: ok"
