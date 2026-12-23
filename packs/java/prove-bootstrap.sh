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
rm -rf "${work:?}/src" "$work/packs" "$work/manifests"
mkdir -p "$work/src" "$work/packs/java"
# Stage 2 builds the files the checkout holds, committed or not, in a directory of their own.
(cd "$root" && git ls-files -co --exclude-standard | while IFS= read -r f; do if [ -f "$f" ]; then printf '%s\n' "$f"; fi; done | tar -cf - -T -) \
    | tar -xf - -C "$work/src"
(cd "$here" && tar -cf - pack.json host-jdk.json describe.json agents guards lib plugins) | tar -xf - -C "$work/packs/java"
# The tree's jk-lock.toml is the released jk's, whose Java section this pack may not read. The copy
# is locked by the pack under proof, offline, and stage 2 builds from that lock only when it pins,
# for each member, the same packages, versions and digests as the committed one.
#
# pins <lock> prints "<member> <package> <version> <digest>" a line, of either layout: a text of
# rows per member, or a row naming its members.
pins() {
    awk 'function row(   i) {
            if (sum != "") for (i = 0; i < n; i++) print of[i], name, version, sum
            name = version = sum = ""; n = 0; listed = 0
        }
        /^"[^"]*" = \047\047\047/ { row(); member = $1; next }
        /^\047\047\047/ { row(); member = ""; next }
        /^\[pack\.java\.artifact\.members\]/ { listed = 1; next }
        /^\[/ { row(); if (member != "") of[n++] = member; next }
        listed && /^"?[^ ]+"? = / { m = $1; gsub(/"/, "", m); of[n++] = "\"" m "\""; next }
        $1 == "name" || $1 == "coordinate" { name = $3 }
        $1 == "version" && version == "" { version = $3 }
        $1 == "checksum" { sum = $3 }
        $1 == "members" { for (i = 3; i <= NF; i++) { m = $i; gsub(/[][",]/, "", m); if (m != "") of[n++] = "\"" m "\"" } }
        END { row() }' "$1" | LC_ALL=C sort -u
}
tree=$work/src/packs/java/jvm
buildenv=$("$here/build-home.sh" "$JK_PACK_BUILD_HOME")
jk=$(printf '%s\n' "$buildenv" | sed -n 's/^JK_HOME=//p')/bin/jk
relock() {
    # shellcheck disable=SC2086 # one VAR=value per word is wanted
    (cd "$tree" && env $buildenv "JK_PACKS=$work/packs" "$jk" --offline lock) || {
        "$here/build-home.sh" "$JK_PACK_BUILD_HOME" --stop
        exit 1
    }
    pins "$tree/jk-lock.toml" > "$work/pins.stage2"
}
pins "$here/jvm/jk-lock.toml" > "$work/pins.committed"
[ -s "$work/pins.committed" ] || { echo "prove-bootstrap.sh: no rows in packs/java/jvm/jk-lock.toml" >&2; exit 1; }
relock
LC_ALL=C comm -23 "$work/pins.committed" "$work/pins.stage2" > "$work/pins.held"
if [ -s "$work/pins.held" ]; then
    # The committed lock keeps versions an earlier solve chose, which a first solve does not. The
    # copy's lock comes to hold them the same way: chosen once, then kept by a lock of the
    # unchanged manifests.
    mkdir -p "$work/manifests"
    tr -d '"' < "$work/pins.held" | while read -r member name version _; do
        saved=$work/manifests/$(printf '%s' "$member" | tr / _)
        if [ ! -f "$saved" ]; then
            cp "$tree/$member/jk.toml" "$saved"
            printf '\n[java.managed-dependencies]\n' >> "$tree/$member/jk.toml"
        fi
        printf '"%s" = { group = "%s", name = "%s", version = "%s" }\n' "$name" \
            "$(printf '%s' "$name" | cut -d: -f1)" "$(printf '%s' "$name" | cut -d: -f2)" "$version" >> "$tree/$member/jk.toml"
    done
    relock
    tr -d '"' < "$work/pins.held" | while read -r member _; do
        cp "$work/manifests/$(printf '%s' "$member" | tr / _)" "$tree/$member/jk.toml"
    done
    relock
fi
"$here/build-home.sh" "$JK_PACK_BUILD_HOME" --stop
if ! diff "$work/pins.committed" "$work/pins.stage2"; then
    echo "prove-bootstrap.sh: this pack locks other files than packs/java/jvm/jk-lock.toml pins" >&2
    exit 1
fi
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
