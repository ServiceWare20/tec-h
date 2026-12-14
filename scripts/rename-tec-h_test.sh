#!/bin/sh
# Tests scripts/rename-tec-h.sh on a temporary tree only.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

mkdir -p "$tmp/r/internal/x" "$tmp/r/testdata" "$tmp/r/.worktrees/other" "$tmp/r/scripts"
cat > "$tmp/r/internal/x/x.go" <<'EOF'
package x

import "t3c/internal/keys"

// x opens t3c; the path is ~/.config/t3c/keys and t3c-sent.json.
var a = "t3c:" + keys.Path()
var b = "t3c" // alias: t3c
var c = T3c + t3c_parent + "T3C_REMOTE_BIN"
EOF
cat > "$tmp/r/DESIGN.md" <<'EOF'
# Design

t3c draws `~/.config/t3c/keys`.
Source: `.pipeline/2026-12-09-t3c-terminal-ux/research/design/t3c-panels-design.html`, also (source: `research/design/t3c-auto-signin.html`) and `channels/t3c-build.md`.
EOF
printf 'fake' > "$tmp/r/testdata/fake-t3c"
printf 'package o\n// t3c\n' > "$tmp/r/.worktrees/other/o.go"
printf 'echo t3c\n' > "$tmp/r/scripts/s.sh"

sh "$here/rename-tec-h.sh" "$tmp/r"
cat > "$tmp/want.go" <<'EOF'
package x

import "t3c/internal/keys"

// x opens tec-h; the path is ~/.config/tec-h/keys and tec-h-sent.json.
var a = "tec-h:" + keys.Path()
var b = "t3c" // alias: t3c
var c = T3c + t3c_parent + "T3C_REMOTE_BIN"
EOF
cmp -s "$tmp/want.go" "$tmp/r/internal/x/x.go" || { diff "$tmp/want.go" "$tmp/r/internal/x/x.go" >&2; fail "go file"; }
grep -q 'tec-h draws `~/.config/tec-h/keys`' "$tmp/r/DESIGN.md" || fail "DESIGN.md not renamed"
grep -qF '`.pipeline/2026-12-09-t3c-terminal-ux/research/design/t3c-panels-design.html`' "$tmp/r/DESIGN.md" || fail "task folder path renamed"
grep -qF '(source: `research/design/t3c-auto-signin.html`)' "$tmp/r/DESIGN.md" || fail "research file renamed"
grep -qF '`channels/t3c-build.md`' "$tmp/r/DESIGN.md" || fail "channel file renamed"
[ -e "$tmp/r/testdata/fake-tec-h" ] && [ ! -e "$tmp/r/testdata/fake-t3c" ] || fail "fake-t3c not moved"
grep -q t3c "$tmp/r/.worktrees/other/o.go" || fail "dot-folder touched"
grep -q t3c "$tmp/r/scripts/s.sh" || fail "non-Go file touched"

# a second run changes nothing
cp -R "$tmp/r" "$tmp/r1"
sh "$here/rename-tec-h.sh" "$tmp/r"
diff -r "$tmp/r1" "$tmp/r" >&2 || fail "second run changed files"

# in a git tree the file move is a git mv
mkdir -p "$tmp/g/testdata"
printf 'fake' > "$tmp/g/testdata/fake-t3c"
git -C "$tmp/g" init -q
git -C "$tmp/g" add testdata/fake-t3c
git -C "$tmp/g" -c user.name=t -c user.email=t@t commit -qm init
sh "$here/rename-tec-h.sh" "$tmp/g"
git -C "$tmp/g" diff --cached --name-status | grep -q '^R.*testdata/fake-tec-h' || fail "not a git mv"
echo "rename-tec-h_test: ok"
