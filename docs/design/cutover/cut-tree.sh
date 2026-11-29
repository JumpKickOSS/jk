#!/bin/sh
# Lays out the new jk repository in <out> from commits only (git archive: no .git, no working-tree
# edits, no ignored files):
#   cut-tree.sh <out> <go repo> <go rev> <jk repo> <jk rev>
# The Go tree goes to the root; the Java modules of modules.txt, with the root files their build
# and guards read, go to packs/java/jvm/ at their old relative paths; the root jk.toml is trimmed
# (modules = the 43, [release] dropped). The lock is relocked by the first build with the pinned
# release (packs/java/assemble.sh), and the edits after the cut (docs/design/cutover.md, section 7)
# are made by hand.
set -eu
out=$1 go=$2 gorev=$3 jv=$4 jrev=$5
here=$(cd "$(dirname "$0")" && pwd)
mods=$(cat "$here/modules.txt")
rm -rf "$out"; mkdir -p "$out"
git -C "$go" archive "$gorev" | tar -x -C "$out"
dst=$out/packs/java/jvm
mkdir -p "$dst"
# shellcheck disable=SC2086
git -C "$jv" archive "$jrev" -- $mods jk-lock.toml lombok.config .editorconfig .gitattributes jk-guards.toml \
    jk-guards-baseline.toml fqcn-baseline.txt cycle-baseline.txt package-owners.txt jar-size-baseline.toml \
    .jk/ci/ci-bootstrap-version | tar -x -C "$dst"
# Nested members (server/guard/packs/*) are not in the closure.
rm -rf "$dst/server/guard/packs"
git -C "$jv" show "$jrev:jk.toml" > "$out/.jk-root.toml"
# shellcheck disable=SC2086
python3 -I "$here/trim-root.py" "$out/.jk-root.toml" $mods > "$dst/jk.toml"
rm "$out/.jk-root.toml"
if find "$out" -name .git | grep -q .; then echo "cut-tree.sh: a .git came along" >&2; exit 1; fi
