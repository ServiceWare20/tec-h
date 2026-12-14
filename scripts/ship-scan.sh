#!/bin/sh
# Usage: ship-scan.sh <dist dir>
# Exits 1, listing "file: match", when anything in the folder or inside its archives holds the
# builder's user name, home path, host name, git address or T3 machine labels, an email address,
# a token or private key, a tailnet name, or (in text files) a to-do placeholder.
# The personal strings are read at run time, so this script names nobody. Extra private words
# (project names, chat titles), one per line, come from ${XDG_CONFIG_HOME:-~/.config}/tec-h/private-words
# if it exists; that file lives outside the repo.
# No literal in this script or its test matches a pattern below, so the scan can cover them too.
set -eu
[ $# -eq 1 ] && [ -d "$1" ] || { echo "usage: $0 <dist dir>" >&2; exit 2; }
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

{
	id -un
	printf '%s\n' "$HOME"
	hostname -s
	git config user.name || true
	git config user.email || true
	if command -v t3 > /dev/null; then
		# 10 s limit, so a hung t3 cannot hang make dist (macOS has no timeout command)
		t3 environment list --json > "$tmp/envs" 2> /dev/null &
		p=$!
		(sleep 10 && kill "$p") > /dev/null 2>&1 &
		w=$!
		wait "$p" || true
		{ kill "$w" && wait "$w"; } 2> /dev/null || true # quiet: bash reports the killed job
		grep -o '"label" *: *"[^"]*"' "$tmp/envs" | sed 's/.*"\([^"]*\)"$/\1/' || true
	fi
	cfg=${XDG_CONFIG_HOME:-$HOME/.config}
	# the old t3c folder until it has moved (alias: t3c)
	cat "$cfg/tec-h/private-words" 2> /dev/null || cat "$cfg/t3c/private-words" 2> /dev/null || true
} | grep -v '^$' > "$tmp/fixed" || true

# The email pattern needs a known ending and \b: the looser x@y.zz form, or no \b, matches
# tec-h's own key names (focus.next at order.me). The glued case is covered by the git address above.
# sk- needs \b and a key body: a bare sk- matches words such as desk- in every build. Keys with a
# known prefix are caught glued to the string before them too.
# Each pattern takes the whole token, so a hit names it in full.
cat > "$tmp/patterns" << 'EOF'
[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.(com|net|org|io|dev|ai|co|me|app|ro|uk|de|eu|us)\b
\bsk-[A-Za-z0-9_-]{20,}
sk-(ant|proj)-[A-Za-z0-9_-]{20,}
ghp_[A-Za-z0-9]+
github_pat_[A-Za-z0-9_]+
BEGIN [A-Z ]*PRIVATE KEY
[A-Za-z0-9.-]+\.ts\.net
EOF

mkdir "$tmp/x"
for a in "$1"/*.tar.gz; do
	[ -e "$a" ] || continue
	mkdir "$tmp/x/${a##*/}"
	tar -xzf "$a" -C "$tmp/x/${a##*/}"
	tar -tvzf "$a" > "$tmp/x/${a##*/} (tar header)" # owner and group names
done

find "$1" "$tmp/x" -type f ! -name '*.tar.gz' | sort | while IFS= read -r f; do
	if grep -qI '' "$f"; then
		cat "$f" > "$tmp/text"
		todo=TO""DO
	else
		strings -a "$f" > "$tmp/text"
		todo=
	fi
	{
		grep -oF -f "$tmp/fixed" "$tmp/text" || true
		grep -oE -f "$tmp/patterns" "$tmp/text" || true
		[ -z "$todo" ] || grep -o "$todo" "$tmp/text" || true
	} | sort -u | sed "s|^|${f#"$tmp/x/"}: |"
done > "$tmp/hits"

if [ -s "$tmp/hits" ]; then
	cat "$tmp/hits"
	echo "ship-scan: $(wc -l < "$tmp/hits" | tr -d ' ') hits in $1" >&2
	exit 1
fi
echo "ship-scan: clean ($1)"
