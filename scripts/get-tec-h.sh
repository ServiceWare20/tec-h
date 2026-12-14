#!/bin/sh
# Installs tec-h for this user (no sudo) into ~/.local/bin, then starts `tec-h setup`.
#   From the tec-h folder:   sh get-tec-h.sh
#   From a web address:      curl -fsSL <url>/get-tec-h.sh | sh
# Options: --skip-setup, --no-modify-path. TEC_H_BASE=<url or folder> says where the files are,
# TEC_H_BIN_DIR=<dir> where tec-h goes (the old T3C_BASE and T3C_BIN_DIR names still work).
# All code is in functions and the last line is the only call, so a download cut off part-way runs nothing.
BASE_URL=

say() { printf '%s\n' "$*"; }
die() { printf 'tec-h: %s\n' "$*" >&2; exit 1; }

platform() {
	s=$(uname -s) m=$(uname -m)
	case $s in Darwin) os=darwin ;; Linux) os=linux ;; *) os= ;; esac
	case $m in arm64 | aarch64) arch=arm64 ;; x86_64 | amd64) arch=amd64 ;; *) arch= ;; esac
	[ -n "$os" ] && [ -n "$arch" ] || die "unsupported platform: $s $m (tec-h runs on macOS and Linux, arm64 or x86_64)"
}

# fetch <file> <dest>: copies <file> from the source folder or URL.
fetch() {
	case $src in
	http://* | https://*)
		# curl refuses a redirect to plain http.
		# shortcut: wget has no switch for that (--https-only is for recursive mode), upgrade if hosts lack curl.
		if command -v curl > /dev/null; then
			curl -fsSL --proto-redir =https "$src/$1" -o "$2"
		elif command -v wget > /dev/null; then
			wget -qO "$2" "$src/$1"
		else
			die "downloading tec-h needs curl or wget: install one, then run this again"
		fi ;;
	*) cp "$src/$1" "$2" ;;
	esac || die "could not get $src/$1"
}

sha256() {
	if command -v sha256sum > /dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1
}

add_to_path() {
	case ":$PATH:" in *":$bin_dir:"*) return 0 ;; esac
	shell=${SHELL:-} # docker sets no SHELL
	shell=${shell##*/}
	case $shell in
	zsh) rc=$HOME/.zshrc ;;
	bash) rc=$HOME/.bashrc ;;
	fish) rc=$HOME/.config/fish/config.fish ;;
	*) rc=$HOME/.profile ;;
	esac
	if [ "$shell" = fish ]; then
		line="fish_add_path \"$bin_dir\""
	else
		line="case \":\$PATH:\" in *\":$bin_dir:\"*) ;; *) export PATH=\"$bin_dir:\$PATH\" ;; esac"
	fi
	# a rc file that already sets up this bin dir (or ~/.local/bin in any spelling) is left alone
	pat=$bin_dir
	[ "$bin_dir" != "$HOME/.local/bin" ] || pat=.local/bin
	grep -qsF "$pat" "$rc" && return
	mkdir -p "$(dirname "$rc")"
	printf '\n# added by get-tec-h.sh\n%s\n' "$line" >> "$rc"
	say "Added $bin_dir to PATH in $rc. Open a new terminal to run tec-h by name."
}

# A setup that fails, is cancelled or cannot run (no terminal) never fails the install.
run_setup() {
	if [ -z "$skip_setup" ] && (: < /dev/tty) 2> /dev/null; then
		trap : INT # ctrl-c stops setup, not this script
		if "$bin_dir/tec-h" setup < /dev/tty; then return; fi
	fi
	say "To finish, run: $bin_dir/tec-h setup"
}

main() {
	set -eu
	skip_setup='' modify_path=1
	for a in "$@"; do
		case $a in
		--skip-setup) skip_setup=1 ;;
		--no-modify-path) modify_path='' ;;
		*) die "unknown option: $a (options: --skip-setup, --no-modify-path)" ;;
		esac
	done
	bin_dir=${TEC_H_BIN_DIR:-${T3C_BIN_DIR:-$HOME/.local/bin}}
	src=${TEC_H_BASE:-${T3C_BASE:-$BASE_URL}}
	if [ -z "$src" ]; then
		[ -f "$0" ] && [ -f "$(dirname "$0")/checksums.txt" ] ||
			die "no tec-h files found. Open the tec-h folder you were given in a terminal and run: sh get-tec-h.sh"
		src=$(cd "$(dirname "$0")" && pwd)
	fi
	platform

	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	fetch checksums.txt "$tmp/checksums.txt"
	# only a plain archive name for this platform, so a bad checksums.txt cannot point elsewhere
	entry=$(grep -E "^[0-9a-f]{64}  tec-h_[A-Za-z0-9.+-]+_${os}_${arch}\.tar\.gz\$" "$tmp/checksums.txt" | head -n 1) || true
	[ -n "$entry" ] || die "no tec-h archive for $os $arch in $src/checksums.txt"
	want=${entry%% *} name=${entry##* }
	fetch "$name" "$tmp/$name"
	got=$(sha256 "$tmp/$name")
	[ "$got" = "$want" ] || die "checksum mismatch for $name, nothing installed
  expected $want
  got      $got"

	mkdir "$tmp/x"
	tar -xzf "$tmp/$name" -C "$tmp/x"
	sh "$tmp/x/install.sh" "$tmp/x/tec-h" "$bin_dir"
	[ "$os" != darwin ] || xattr -d com.apple.quarantine "$bin_dir/tec-h" 2> /dev/null || true
	rm -rf "$tmp"

	[ -z "$modify_path" ] || add_to_path
	run_setup
}

main "$@"
