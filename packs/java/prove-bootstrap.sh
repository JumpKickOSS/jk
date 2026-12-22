#!/bin/sh
# Proves that the pack builds itself: stage 1 is the pack assembled here (by the released jk and
# its own pack, assemble.sh); stage 2 is the same source built by that jk with the stage 1 pack in
# place of its own. lib/ and plugins/ of the two must be the same bytes, describe.json too. Exits 1
# naming every file that differs. The checkout's pack is left as it is.
#
#   JK_PACK_BUILD_HOME=/var/tmp/<dir> prove-bootstrap.sh [<scratch>]
#
# <scratch> (default a new directory under /var/tmp, removed on success) gets stage 2's checkout.
set -eu
: "${JK_PACK_BUILD_HOME:?set JK_PACK_BUILD_HOME=/var/tmp/<dir>, the home the pack was built in}"
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
[ -f "$here/describe.json" ] || { echo "prove-bootstrap.sh: assemble the pack first (packs/java/assemble.sh)" >&2; exit 2; }
keep=${1:-}
work=${keep:-$(mktemp -d /var/tmp/jk-stage2.XXXXXX)}
rm -rf "${work:?}/src" "$work/packs"
mkdir -p "$work/src" "$work/packs/java"
# Stage 2 builds the files the checkout holds, committed or not, in a directory of their own.
(cd "$root" && git ls-files -co --exclude-standard | while IFS= read -r f; do if [ -f "$f" ]; then printf '%s\n' "$f"; fi; done | tar -cf - -T -) \
    | tar -xf - -C "$work/src"
(cd "$here" && tar -cf - pack.json host-jdk.json describe.json agents guards lib plugins) | tar -xf - -C "$work/packs/java"
JK_PACK_BUILT_BY="$work/packs" "$work/src/packs/java/assemble.sh"
differ=0
for d in lib plugins; do
    # lib/SOURCE names the checkout a pack was built in.
    diff -r -x SOURCE "$here/$d" "$work/src/packs/java/$d" || differ=1
done
cmp "$here/describe.json" "$work/src/packs/java/describe.json" || differ=1
if [ "$differ" != 0 ]; then
    echo "prove-bootstrap.sh: the pack built by itself is not the pack (stage 2 is $work/src/packs/java)" >&2
    exit 1
fi
echo "prove-bootstrap.sh: $(find "$here/lib" "$here/plugins" -name '*.jar' | wc -l | tr -d ' ') jars and describe.json are the same bytes built by the released pack and by this one"
[ -n "$keep" ] || rm -rf "$work"
