#!/bin/sh
# Tests scripts/install.sh against a temporary prefix only. Never touches ~/.local/bin.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

printf '\177ELF-new-binary' > "$tmp/new"

# 1. empty directory: creates it, installs tec-h, links the t3c alias to it
sh "$here/install.sh" "$tmp/new" "$tmp/p1/bin" > /dev/null
cmp -s "$tmp/new" "$tmp/p1/bin/tec-h" || fail "binary not installed"
[ -x "$tmp/p1/bin/tec-h" ] || fail "binary not executable"
[ "$(readlink "$tmp/p1/bin/t3c")" = tec-h ] || fail "t3c alias not linked to tec-h"

# 2. reinstall replaces the binary and keeps our alias
printf '\177ELF-newer' > "$tmp/newer"
sh "$here/install.sh" "$tmp/newer" "$tmp/p1/bin" > /dev/null
cmp -s "$tmp/newer" "$tmp/p1/bin/tec-h" || fail "reinstall did not replace the binary"
[ "$(readlink "$tmp/p1/bin/t3c")" = tec-h ] || fail "alias lost on reinstall"

# 3. a live t3c symlink to an old binary (ours from an older layout) is repointed to tec-h,
# with no "left" line
mkdir -p "$tmp/p2/bin"
ln -s "$tmp/newer" "$tmp/p2/bin/t3c"
sh "$here/install.sh" "$tmp/new" "$tmp/p2/bin" > "$tmp/out3"
[ "$(readlink "$tmp/p2/bin/t3c")" = tec-h ] || fail "old t3c link not repointed"
! grep -q left "$tmp/out3" || fail "a t3c link was reported as left: $(cat "$tmp/out3")"

# 4. a foreign t3c file (an old binary or script) is left as is, with one line saying so
mkdir -p "$tmp/p3/bin"
printf '#!/bin/zsh\necho old\n' > "$tmp/p3/bin/t3c"
sh "$here/install.sh" "$tmp/new" "$tmp/p3/bin" > "$tmp/out4"
grep -q 'echo old' "$tmp/p3/bin/t3c" || fail "foreign t3c changed"
[ ! -L "$tmp/p3/bin/t3c" ] || fail "foreign t3c replaced by a link"
cmp -s "$tmp/new" "$tmp/p3/bin/tec-h" || fail "tec-h not installed beside a foreign t3c"
grep -q "left $tmp/p3/bin/t3c as is" "$tmp/out4" || fail "no line about the foreign t3c: $(cat "$tmp/out4")"

# 5. a missing source or wrong arguments fail and change nothing
if sh "$here/install.sh" "$tmp/nope" "$tmp/p5/bin" 2> /dev/null; then fail "missing source accepted"; fi
[ ! -e "$tmp/p5/bin" ] || fail "partial install"
if sh "$here/install.sh" "$tmp/new" 2> /dev/null; then fail "one argument accepted"; fi

echo "install.sh: ok"
