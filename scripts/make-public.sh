#!/bin/sh
# Usage: PUBLIC_AUTHOR='Name <your GitHub noreply address>' sh scripts/make-public.sh [--no-test] <owner> <dest> [version]
# Makes <dest> a fresh one-commit repo of this repo's HEAD with module path github.com/<owner>/tec-h:
# renames the module, builds and tests the export, runs ship-scan on it, then commits as PUBLIC_AUTHOR.
# It never pushes, adds a remote or touches this repo; it prints the owner's push commands instead.
# Exit 2: bad arguments (nothing written). Exit 1: a failed step (no commit).
set -eu
# bytewise checks in any locale; git and cd act only on the paths named here, never the caller's repo
LC_ALL=C
export LC_ALL
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR CDPATH
usage() { echo "usage: PUBLIC_AUTHOR='Name <email>' sh $0 [--no-test] <owner> <dest> [version]" >&2; exit 2; }
refuse() { echo "make-public: $*" >&2; exit 2; }
die() { echo "make-public: $*" >&2; exit 1; }

notest=
[ "${1:-}" = --no-test ] && { notest=1; shift; }
[ $# -eq 2 ] || [ $# -eq 3 ] || usage
owner=$1 dest=$2

# GitHub owner rule: 1-39 letters, digits and single inner hyphens.
case $owner in '' | -* | *- | *--* | *[!A-Za-z0-9-]*) refuse "bad owner: $owner" ;; esac
[ ${#owner} -le 39 ] || refuse "bad owner: $owner"

author=${PUBLIC_AUTHOR:-}
name=${author%% <*}
email=${author#"$name <"}
email=${email%>}
bad_author() { refuse "PUBLIC_AUTHOR must be 'Name <email>' on one line"; }
case $author in *[[:cntrl:]]*) bad_author ;; esac
case $name in '' | ' '* | *' ' | *[\<\>]*) bad_author ;; esac
case $email in *[\<\>\ ]* | *@*@* | @* | *@) bad_author ;; *@*) ;; *) bad_author ;; esac
[ "$author" = "$name <$email>" ] || bad_author

# the real folder, symlinks resolved, so the work-tree check sees where files would land
if [ -e "$dest" ] || [ -L "$dest" ]; then
	[ -d "$dest" ] && [ -z "$(ls -A -- "$dest")" ] || refuse "$dest exists and is not empty"
	dest=$(cd -P -- "$dest" && pwd -P)
	at=$dest
else
	parent=$(cd -P -- "$(dirname -- "$dest")" 2> /dev/null && pwd -P) || refuse "no folder $(dirname -- "$dest")"
	dest=$parent/$(basename -- "$dest")
	at=$parent
fi
git -C "$at" rev-parse --is-inside-work-tree > /dev/null 2>&1 && refuse "$dest is inside a git work tree"

# ship-scan skips a missing private-words file; a public export must not.
cfg=${XDG_CONFIG_HOME:-$HOME/.config}
[ -f "$cfg/tec-h/private-words" ] || [ -f "$cfg/t3c/private-words" ] || die "missing $cfg/tec-h/private-words"

src=$(cd "$(dirname "$0")/.." && git rev-parse --show-toplevel)
version=${3:-$(git -C "$src" describe --tags --always)}
gocache=$(go env GOCACHE)
gomodcache=$(go env GOMODCACHE)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

mkdir -p "$dest"
git -C "$src" archive -o "$tmp/head.tar" HEAD
tar -x -C "$dest" -f "$tmp/head.tar"
# HEAD's own file list, raw bytes like ls-files -z, less the files export-ignore marks; a name that
# extraction lost (two names differing only in case, on a case-insensitive disk) then fails the check.
# shortcut: a directory-only export-ignore pattern is not resolved per file, so it fails closed; resolve it if one is ever used.
git -C "$src" ls-tree -r -z --name-only HEAD |
	git -C "$src" check-attr -z --stdin --source HEAD export-ignore |
	tr '\0' '\n' | awk 'NR % 3 == 1 { p = $0 } NR % 3 == 0 && $0 != "set" { print p }' | sort > "$tmp/want"
cd "$dest"

new=github.com/$owner/tec-h
old=$(go list -m)
if [ "$old" != "$new" ]; then
	go mod edit -module "$new"
	old_re=$(printf '%s' "$old" | sed 's/[].[\*^$]/\\&/g')
	# imports only: every quoted "<module>/ in Go source is an import path (aliased ones too)
	grep -rlF --include='*.go' "\"$old/" . | while IFS= read -r f; do
		sed "s|\"$old_re/|\"$new/|g" "$f" > "$tmp/f" && cat "$tmp/f" > "$f"
		gofmt -w "$f"
	done
fi
# the README token OWNER, and the previous export's owner; also goreleaser's owner fallback,
# so a local snapshot names the real owner
from=OWNER
case $old in github.com/*/tec-h)
	from=${old#github.com/}
	from="OWNER|${from%/tec-h}"
	;;
esac
find . -type f \( -name '*.md' -o -name .goreleaser.yaml \) | while IFS= read -r f; do
	sed -E -e "s#($from)/tec-h#$owner/tec-h#g" \
		-e "s#(\"GITHUB_REPOSITORY_OWNER\" \")($from)\"#\\1$owner\"#g" "$f" > "$tmp/f"
	cmp -s "$tmp/f" "$f" || cat "$tmp/f" > "$f"
done

# Build and test with a throwaway HOME and no XDG or agent homes, sharing the caller's Go caches.
home=$tmp/home
mkdir "$home"
p=$(($(getconf _NPROCESSORS_ONLN) / 2))
[ "$p" -ge 1 ] || p=1
run() {
	env -u XDG_CONFIG_HOME -u XDG_STATE_HOME -u XDG_DATA_HOME -u XDG_CACHE_HOME -u CLAUDE_CONFIG_DIR -u CODEX_HOME \
		HOME="$home" GOCACHE="$gocache" GOMODCACHE="$gomodcache" "$@"
}
run go build ./... || die "go build failed in $dest"
run go vet ./... || die "go vet failed in $dest"
[ -n "$notest" ] || run go test -timeout 10m -p "$p" ./... || die "go test failed in $dest"

sh scripts/ship-scan.sh . || die "ship-scan found the hits above in $dest"

git init -q -b main
git add -A -f
git ls-files -z | tr '\0' '\n' | sort > "$tmp/got"
cmp -s "$tmp/want" "$tmp/got" || { diff "$tmp/want" "$tmp/got" >&2 || :; die "export files differ from HEAD's archive"; }
GIT_AUTHOR_NAME=$name GIT_AUTHOR_EMAIL=$email GIT_COMMITTER_NAME=$name GIT_COMMITTER_EMAIL=$email \
	git -c core.hooksPath=/dev/null -c commit.gpgsign=false -c user.name="$name" -c user.email="$email" \
	commit -q -m "tec-h $version"

cat << EOF
make-public: $dest holds one commit, module $new.
Owner steps [owner: logins, deploy], run in $dest:
  gh repo create $owner/tec-h --public --source . --push
  gh secret set HOMEBREW_TAP_TOKEN --repo $owner/tec-h   # optional: the Homebrew tap
  git tag v0.1.0 && git push origin v0.1.0
EOF
