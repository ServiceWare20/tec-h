#!/bin/sh
# The mechanical part of the t3c -> tec-h rename (plan R3.S1 1.7); safe to run again, a second run changes nothing.
# Usage: sh scripts/rename-tec-h.sh [repo root, default .]
# Rewrites the word t3c to tec-h in every *.go file and DESIGN.md, except import paths (t3c/internal/...)
# task folder names (.pipeline/<date>-t3c-...), any path through .pipeline/, research/ or channels/ (the files
# there keep their names) and lines carrying "// alias: t3c"; dot-folders (.git, .worktrees, .pipeline) are skipped. Then moves the
# files whose names carry t3c (git mv inside a git tree). Goldens are not touched: regenerate them with -regen.
set -eu
cd "${1:-.}"
# -exec … {} + runs nothing when no file matches (xargs runs once on empty input with GNU xargs)
find . -name '.?*' -prune -o -type f \( -name '*.go' -o -path ./DESIGN.md \) -exec perl -pi -e 'next if m{// alias: t3c};
		s{(\S+)}{ my $w = $1; $w =~ m{(?:\.pipeline|research|channels)/} ? $w : $w =~ s/(?<!\d-)\bt3c\b(?!\/internal\/)/tec-h/gr }ge' {} +
# the longer name shifts aligned columns; gofmt puts them back
find . -name '.?*' -prune -o -type f -name '*.go' -exec gofmt -w {} +
mvf() {
	[ -e "$1" ] || return 0
	if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then git mv "$1" "$2"; else mv "$1" "$2"; fi
}
mvf testdata/fake-t3c testdata/fake-tec-h
