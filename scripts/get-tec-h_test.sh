#!/bin/sh
# Tests scripts/get-tec-h.sh against a fake dist folder. HOME and the bin dir are temp folders, so
# it never touches the real ~/.local/bin or rc files. Run: run-capped 120 sh scripts/get-tec-h_test.sh
# shellcheck disable=SC2016 # the generated scripts and rc lines keep their $ for later
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
srv=
trap '[ -z "$srv" ] || kill "$srv" 2>/dev/null; rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# Helpers on the test PATH: a fake uname that picks the platform, withtty (runs a command on a new
# pty, so /dev/tty works) and notty (runs it with no controlling terminal). Only system dirs follow,
# so neither the bin dir nor a real tec-h is on it.
b=$tmp/fakebin
mkdir "$b"
printf '#!/bin/sh\ncase $1 in -s) echo "$FAKE_OS" ;; -m) echo "$FAKE_ARCH" ;; *) exit 1 ;; esac\n' > "$b/uname"
# The real interpreter, not a shim or /usr/bin/python3 on macOS: those write under the temp HOME.
py=$(python3 -c 'import sys; print(sys.executable)')
# pty.spawn is not used: on macOS with Python 3.9 it never returns after the child exits.
{ echo "#!$py"; cat <<'EOF'; } > "$b/withtty"
import fcntl, os, select, subprocess, sys, termios
m, s = os.openpty()
def ctty():
    os.setsid()
    fcntl.ioctl(0, termios.TIOCSCTTY, 0)
p = subprocess.Popen(sys.argv[1:], stdin=s, stdout=s, stderr=s, preexec_fn=ctty)
os.close(s)
while True:
    if select.select([m], [], [], 0.1)[0]:
        try:
            d = os.read(m, 4096)
        except OSError:
            d = b""
        if d:
            sys.stdout.buffer.write(d)
            continue
    if p.poll() is not None:
        break
sys.stdout.flush()
sys.exit(p.returncode)
EOF
printf '#!%s\nimport os, sys\nos.setsid()\nos.execvp(sys.argv[1], sys.argv[1:])\n' "$py" > "$b/notty"
chmod 755 "$b/uname" "$b/withtty" "$b/notty"
syspath=$b:/usr/bin:/bin:/usr/sbin:/sbin

# The fake tec-h notes each call in $MARK and exits with $SETUP_EXIT.
dist=$tmp/dist
mkdir "$dist"
for p in darwin_arm64 darwin_amd64 linux_amd64 linux_arm64; do
	mkdir -p "$tmp/stage/$p"
	printf '#!/bin/sh\n# fake %s\necho "$*" >> "$MARK"\nexit "${SETUP_EXIT:-0}"\n' "$p" > "$tmp/stage/$p/tec-h"
	chmod 755 "$tmp/stage/$p/tec-h"
	cp "$here/install.sh" "$tmp/stage/$p/"
	echo readme > "$tmp/stage/$p/README.md"
	tar -czf "$dist/tec-h_v0.0.0-test_$p.tar.gz" -C "$tmp/stage/$p" tec-h install.sh README.md
done
(cd "$dist" && shasum -a 256 tec-h_*.tar.gz > checksums.txt)
cp "$here/get-tec-h.sh" "$dist/"

# run <home> [NAME=value ...] <cmd...>: a clean environment with HOME=<home>, zsh, Linux x86_64.
run() {
	h=$1; shift
	mkdir -p "$h"
	env -i HOME="$h" PATH="$syspath" SHELL=/bin/zsh MARK="$h/mark" FAKE_OS=Linux FAKE_ARCH=x86_64 "$@"
}

# 1. folder mode with a tty: installs the right archive, runs setup by full path, adds PATH once,
# links the t3c alias (none there before)
h=$tmp/h1
run "$h" TEC_H_BIN_DIR="$h/bin" withtty sh "$dist/get-tec-h.sh" > "$tmp/out1" 2>&1 || fail "folder install exited non-zero: $(cat "$tmp/out1")"
grep -q 'fake linux_amd64' "$h/bin/tec-h" || fail "wrong or no binary installed"
[ "$(cat "$h/mark")" = setup ] || fail "setup not run by full path (PATH lacks the bin dir)"
[ "$(grep -c "$h/bin" "$h/.zshrc")" = 1 ] || fail "PATH line not added to .zshrc"
[ "$(readlink "$h/bin/t3c")" = tec-h ] || fail "no t3c alias link"

# 2. a second run reinstalls, keeps our alias and does not add the PATH line again
run "$h" TEC_H_BIN_DIR="$h/bin" withtty sh "$dist/get-tec-h.sh" > "$tmp/out2" 2>&1 || fail "second run exited non-zero"
grep -q "installed $h/bin/tec-h" "$tmp/out2" || fail "second run did not reinstall"
[ "$(grep -c "$h/bin" "$h/.zshrc")" = 1 ] || fail "PATH line doubled"
[ "$(readlink "$h/bin/t3c")" = tec-h ] || fail "t3c alias lost on the second run"

# 2b. a foreign t3c (an old binary) is left as is and named; the old T3C_BIN_DIR name still works
h=$tmp/h2b
mkdir -p "$h/bin"
printf 'old binary' > "$h/bin/t3c"
run "$h" T3C_BIN_DIR="$h/bin" notty sh "$dist/get-tec-h.sh" > "$tmp/out2b" 2>&1 || fail "foreign t3c: exit non-zero: $(cat "$tmp/out2b")"
[ "$(cat "$h/bin/t3c")" = 'old binary' ] || fail "foreign t3c changed"
[ -x "$h/bin/tec-h" ] || fail "T3C_BIN_DIR not read"
grep -q "left $h/bin/t3c as is" "$tmp/out2b" || fail "foreign t3c not named: $(cat "$tmp/out2b")"

# 3. default bin dir, rc already has a .local/bin PATH line: rc unchanged
h=$tmp/h3
mkdir -p "$h"
printf 'export PATH="$HOME/.local/bin:$PATH"\n' > "$h/.zshrc"
cp "$h/.zshrc" "$tmp/zshrc3"
run "$h" notty sh "$dist/get-tec-h.sh" > /dev/null 2>&1 || fail "default bin dir install failed"
[ -x "$h/.local/bin/tec-h" ] || fail "not installed in ~/.local/bin"
cmp -s "$h/.zshrc" "$tmp/zshrc3" || fail "rc changed although it had a .local/bin line"

# 4. --no-modify-path, and a bin dir already on PATH: no rc file written
h=$tmp/h4
run "$h" TEC_H_BIN_DIR="$h/bin" notty sh "$dist/get-tec-h.sh" --no-modify-path > /dev/null 2>&1 || fail "--no-modify-path run failed"
[ ! -e "$h/.zshrc" ] || fail "--no-modify-path wrote .zshrc"
h=$tmp/h4b
run "$h" TEC_H_BIN_DIR="$h/bin" PATH="$h/bin:$syspath" notty sh "$dist/get-tec-h.sh" > /dev/null 2>&1 || fail "on-PATH run failed"
[ ! -e "$h/.zshrc" ] || fail "rc written although the bin dir is on PATH"

# 5. bash and fish rc files
h=$tmp/h5
run "$h" TEC_H_BIN_DIR="$h/bin" SHELL=/bin/bash notty sh "$dist/get-tec-h.sh" > /dev/null 2>&1 || fail "bash run failed"
grep -qF "export PATH=\"$h/bin:\$PATH\"" "$h/.bashrc" || fail "no PATH line in .bashrc"
h=$tmp/h5b
run "$h" TEC_H_BIN_DIR="$h/bin" SHELL=/usr/bin/fish notty sh "$dist/get-tec-h.sh" > /dev/null 2>&1 || fail "fish run failed"
grep -qF "fish_add_path \"$h/bin\"" "$h/.config/fish/config.fish" || fail "no fish_add_path line"

# 5c. dash with SHELL unset (docker on Debian): exit 0, a ~/.profile line, the rerun line
h=$tmp/h5c
if command -v dash > /dev/null 2>&1; then
	mkdir -p "$h"
	env -i HOME="$h" PATH="$syspath" MARK="$h/mark" FAKE_OS=Linux FAKE_ARCH=x86_64 TEC_H_BIN_DIR="$h/bin" \
		notty dash "$dist/get-tec-h.sh" > "$tmp/out5c" 2>&1 || fail "dash, SHELL unset: exit non-zero: $(cat "$tmp/out5c")"
	[ -x "$h/bin/tec-h" ] || fail "dash, SHELL unset: not installed"
	grep -qF "export PATH=\"$h/bin:\$PATH\"" "$h/.profile" || fail "dash, SHELL unset: no PATH line in .profile"
	grep -q "$h/bin/tec-h setup" "$tmp/out5c" || fail "dash, SHELL unset: no rerun line"
else
	echo "skip 5c: dash is not installed" >&2
fi

# 6. no tty, or --skip-setup: no setup, exit 0, rerun line with the full path
h=$tmp/h6
run "$h" TEC_H_BIN_DIR="$h/bin" notty sh "$dist/get-tec-h.sh" > "$tmp/out6" 2>&1 || fail "no tty: exit non-zero"
[ ! -e "$h/mark" ] || fail "no tty: setup ran"
grep -q "$h/bin/tec-h setup" "$tmp/out6" || fail "no tty: no rerun line with the full path"
h=$tmp/h6b
run "$h" TEC_H_BIN_DIR="$h/bin" withtty sh "$dist/get-tec-h.sh" --skip-setup > "$tmp/out6b" 2>&1 || fail "--skip-setup: exit non-zero"
[ ! -e "$h/mark" ] || fail "--skip-setup: setup ran"
grep -q "$h/bin/tec-h setup" "$tmp/out6b" || fail "--skip-setup: no rerun line with the full path"

# 7. a setup that fails leaves exit 0, the binary installed and the rerun line
h=$tmp/h7
run "$h" TEC_H_BIN_DIR="$h/bin" SETUP_EXIT=1 withtty sh "$dist/get-tec-h.sh" > "$tmp/out7" 2>&1 || fail "failed setup failed the install"
[ "$(cat "$h/mark")" = setup ] || fail "setup not called"
[ -x "$h/bin/tec-h" ] || fail "binary missing after a failed setup"
grep -q "$h/bin/tec-h setup" "$tmp/out7" || fail "no rerun line after a failed setup"

# 8. platform mapping: aarch64 and Darwin arm64 pick the arm64 archives
h=$tmp/h8
run "$h" TEC_H_BIN_DIR="$h/bin" FAKE_ARCH=aarch64 notty sh "$dist/get-tec-h.sh" > /dev/null 2>&1 || fail "linux aarch64 failed"
grep -q 'fake linux_arm64' "$h/bin/tec-h" || fail "aarch64 did not pick linux_arm64"
run "$h" TEC_H_BIN_DIR="$h/bin" FAKE_OS=Darwin FAKE_ARCH=arm64 notty sh "$dist/get-tec-h.sh" > /dev/null 2>&1 || fail "darwin arm64 failed"
grep -q 'fake darwin_arm64' "$h/bin/tec-h" || fail "Darwin arm64 did not pick darwin_arm64"

# 9. unknown platform: exit 1, nothing installed
for plat in 'FreeBSD amd64' 'Linux i686'; do
	h=$tmp/h9
	rm -rf "$h"
	if run "$h" TEC_H_BIN_DIR="$h/bin" FAKE_OS="${plat% *}" FAKE_ARCH="${plat#* }" notty sh "$dist/get-tec-h.sh" > "$tmp/out9" 2>&1; then fail "$plat accepted"; fi
	grep -q "unsupported platform: $plat" "$tmp/out9" || fail "$plat: no unsupported platform line"
	[ ! -e "$h/bin" ] || fail "$plat: something installed"
done

# 10. tampered archive: exit 1, both digests shown, nothing installed
cp -R "$dist" "$tmp/bad"
printf x >> "$tmp/bad/tec-h_v0.0.0-test_linux_amd64.tar.gz"
want=$(grep linux_amd64 "$dist/checksums.txt" | cut -d' ' -f1)
got=$(shasum -a 256 "$tmp/bad/tec-h_v0.0.0-test_linux_amd64.tar.gz" | cut -d' ' -f1)
h=$tmp/h10
if run "$h" TEC_H_BIN_DIR="$h/bin" notty sh "$tmp/bad/get-tec-h.sh" > "$tmp/out10" 2>&1; then fail "tampered archive accepted"; fi
grep -q "$want" "$tmp/out10" || fail "mismatch does not show the expected digest"
grep -q "$got" "$tmp/out10" || fail "mismatch does not show the digest it got"
[ ! -e "$h/bin" ] || fail "tampered archive installed something"

# 11. an archive name with a path in checksums.txt is refused, even when the file it names is good
cp -R "$dist" "$tmp/evil"
sed 's|  tec-h_v0.0.0-test_linux_amd64|  ../dist/tec-h_v0.0.0-test_linux_amd64|' "$dist/checksums.txt" > "$tmp/evil/checksums.txt"
h=$tmp/h11
if run "$h" TEC_H_BIN_DIR="$h/bin" notty sh "$tmp/evil/get-tec-h.sh" > "$tmp/out11" 2>&1; then fail "archive name with a path accepted"; fi
grep -q 'no tec-h archive for linux amd64' "$tmp/out11" || fail "archive name with a path not refused by name: $(cat "$tmp/out11")"
[ ! -e "$h/bin" ] || fail "archive name with a path installed something"

# 12. piped with no stamped URL and no TEC_H_BASE: exit 1 with a hint, nothing installed
h=$tmp/h12
if (cd "$tmp" && run "$h" TEC_H_BIN_DIR="$h/bin" notty sh < "$dist/get-tec-h.sh" > "$tmp/out12" 2>&1); then fail "piped with no source accepted"; fi
grep -q 'sh get-tec-h.sh' "$tmp/out12" || fail "piped with no source: no hint to run it from the folder"
[ ! -e "$h/bin" ] || fail "piped with no source installed something"

# 12b. URL mode with neither curl nor wget: one line naming them, nothing installed
mkdir "$tmp/nonet"
ln -s "$(command -v mktemp)" "$(command -v rm)" "$tmp/nonet/"
h=$tmp/h12b
if run "$h" TEC_H_BIN_DIR="$h/bin" TEC_H_BASE=https://example.invalid PATH="$b:$tmp/nonet" /bin/sh "$dist/get-tec-h.sh" > "$tmp/out12b" 2>&1; then fail "no curl or wget: exit 0"; fi
[ "$(wc -l < "$tmp/out12b")" -eq 1 ] || fail "no curl or wget: more than one line: $(cat "$tmp/out12b")"
grep -q 'curl or wget' "$tmp/out12b" || fail "no curl or wget: line does not name them: $(cat "$tmp/out12b")"
[ ! -e "$h/bin" ] || fail "no curl or wget: something installed"

# 13. URL mode over http: TEC_H_BASE (and the old T3C_BASE name), and a BASE_URL stamped by
# `make stamp` (as make dist does it) into a URL holding & and ;, which break the script unless
# the stamped value is quoted
python3 -u -m http.server 0 --bind 127.0.0.1 --directory "$dist" > "$tmp/srv.log" 2>&1 &
srv=$!
i=0
until port=$(sed -n 's/.* port \([0-9]*\).*/\1/p' "$tmp/srv.log") && [ -n "$port" ]; do
	i=$((i + 1)); [ $i -lt 100 ] || fail "http.server did not start"; sleep 0.1
done
url=http://127.0.0.1:$port
h=$tmp/h13
run "$h" TEC_H_BIN_DIR="$h/bin" TEC_H_BASE="$url" notty sh -c "curl -fsSL $url/get-tec-h.sh | sh" > /dev/null 2>&1 || fail "URL mode with TEC_H_BASE failed"
grep -q 'fake linux_amd64' "$h/bin/tec-h" || fail "URL mode did not install"
h=$tmp/h13a
run "$h" TEC_H_BIN_DIR="$h/bin" T3C_BASE="$url" notty sh -c "curl -fsSL $url/get-tec-h.sh | sh" > /dev/null 2>&1 || fail "URL mode with T3C_BASE failed"
[ -x "$h/bin/tec-h" ] || fail "T3C_BASE not read"
# 13a. every download refuses a redirect to plain http: a curl spy on PATH records its arguments
mkdir "$tmp/spy"
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >> "$CURL_LOG"\nexec %s "$@"\n' "$(command -v curl)" > "$tmp/spy/curl"
chmod 755 "$tmp/spy/curl"
h=$tmp/h13s
run "$h" TEC_H_BIN_DIR="$h/bin" TEC_H_BASE="$url" CURL_LOG="$tmp/curl.log" PATH="$tmp/spy:$syspath" notty sh "$dist/get-tec-h.sh" > /dev/null 2>&1 || fail "URL mode with the curl spy failed"
[ "$(wc -l < "$tmp/curl.log")" -eq 2 ] || fail "want 2 curl calls: $(cat "$tmp/curl.log")"
if grep -v -- '--proto-redir =https ' "$tmp/curl.log"; then fail "a curl call lacks --proto-redir =https"; fi
ln -s . "$dist/a&b;c"
make -s -C "$here/.." stamp DIST="$tmp/stamp" BASE_URL="$url/a&b;c" > /dev/null || fail "make stamp failed"
cp "$tmp/stamp/get-tec-h.sh" "$dist/stamped.sh"
h=$tmp/h13b
run "$h" TEC_H_BIN_DIR="$h/bin" notty sh -c "curl -fsSL $url/stamped.sh | sh" > /dev/null 2>&1 || fail "URL mode with a stamped BASE_URL failed"
grep -q 'fake linux_amd64' "$h/bin/tec-h" || fail "stamped URL mode did not install"
kill "$srv"
wait "$srv" 2> /dev/null || true
srv=

# 14. the script cut off after any line runs nothing and writes nothing under HOME
n=$(wc -l < "$here/get-tec-h.sh")
k=1
while [ $k -lt "$n" ]; do
	h=$tmp/cut
	rm -rf "$h"
	head -n $k "$here/get-tec-h.sh" | run "$h" TEC_H_BIN_DIR="$h/bin" TEC_H_BASE="$dist" notty sh > /dev/null 2>&1 || true
	[ -z "$(ls -A "$h")" ] || fail "cut after line $k wrote under HOME: $(ls -A "$h")"
	k=$((k + 1))
done
h=$tmp/whole
run "$h" TEC_H_BIN_DIR="$h/bin" TEC_H_BASE="$dist" notty sh < "$here/get-tec-h.sh" > /dev/null 2>&1 || fail "whole script piped failed"
[ -x "$h/bin/tec-h" ] || fail "whole script piped installed nothing"

echo "get-tec-h.sh: ok"
