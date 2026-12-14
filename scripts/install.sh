#!/bin/sh
# Usage: install.sh <built binary> <bin dir>
# Installs the binary as <bin dir>/tec-h and links the old name t3c to it, unless <bin dir>/t3c
# is a file (an old binary or script), which is left as is. Writes only inside <bin dir>.
set -eu
[ $# -eq 2 ] || { echo "usage: $0 <binary> <bin dir>" >&2; exit 2; }
src=$1 dir=$2
[ -f "$src" ] || { echo "no such binary: $src" >&2; exit 1; }
mkdir -p "$dir"
dst=$dir/tec-h
# a new name and a rename: replacing a running binary in place can fail
cp "$src" "$dst.new"
chmod 755 "$dst.new"
mv "$dst.new" "$dst"
echo "installed $dst"
if [ -L "$dir/t3c" ] || [ ! -e "$dir/t3c" ]; then
	ln -sfn tec-h "$dir/t3c"
else
	echo "left $dir/t3c as is; remove it to run tec-h as t3c too"
fi
