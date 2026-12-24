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
here=$(cd "$(dirname "$0")" && pwd -P) # jkd names real paths
root=$(cd "$here/../.." && pwd -P)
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
# is locked by the pack under proof (over the network where the build home lacks a POM: the pack
# was built from a lock, which reads none), and stage 2 builds from that lock only when it pins,
# for each member, what the committed one does: every artifact, plugin, tool and guard pack, with its
# version, digests and scopes (cmd/jk-lock-pins, a line each).
pins() {
    (cd "$here" && go run ./cmd/jk-lock-pins "$1") > "$2"
}
tree=$work/src/packs/java/jvm
buildenv=$("$here/build-home.sh" "$JK_PACK_BUILD_HOME")
# However this ends, the daemon it started stops.
trap '"$here/build-home.sh" "$JK_PACK_BUILD_HOME" --stop || true' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
# One a killed run left could answer with another pack.
"$here/build-home.sh" "$JK_PACK_BUILD_HOME" --stop
jk=$(printf '%s\n' "$buildenv" | sed -n 's/^JK_HOME=//p')/bin/jk
relock() {
    # shellcheck disable=SC2086 # one VAR=value per word is wanted
    (cd "$tree" && env $buildenv "JK_PACKS=$work/packs" "$jk" lock)
    pins "$tree/jk-lock.toml" "$work/pins.stage2"
}
# artifacts <pins>: "<member> <package> <version>" of each artifact.
artifacts() {
    awk -F '\t' '$2 == "artifact" { print $1, $3, $4 }' "$1" | LC_ALL=C sort -u
}
pins "$here/jvm/jk-lock.toml" "$work/pins.committed"
rm "$tree/jk-lock.toml" # this pack refuses a section it cannot read rather than resolve in its place
relock
artifacts "$work/pins.committed" > "$work/artifacts.committed"
artifacts "$work/pins.stage2" > "$work/artifacts.stage2"
LC_ALL=C comm -23 "$work/artifacts.committed" "$work/artifacts.stage2" > "$work/held"
if [ -s "$work/held" ]; then
    # The committed lock keeps versions an earlier solve chose, which a first solve does not. The
    # copy's lock comes to hold them the same way: chosen once, then kept by a lock of the
    # unchanged manifests. Said, since a lock written from nothing would not pin them.
    echo "prove-bootstrap.sh: versions taken from the committed lock, which a first solve does not choose:"
    while read -r member name version; do
        echo "  $member: $name $version (a first solve: $(awk -v m="$member" -v n="$name" '$1 == m && $2 == n { printf "%s%s", sep, $3; sep = ", " }
            END { if (sep == "") printf "none" }' "$work/artifacts.stage2"))"
    done < "$work/held"
    mkdir -p "$work/manifests"
    while read -r member name version; do
        saved=$work/manifests/$(printf '%s' "$member" | tr / _)
        if [ ! -f "$saved" ]; then
            cp "$tree/$member/jk.toml" "$saved"
            printf '\n[java.managed-dependencies]\n' >> "$tree/$member/jk.toml"
        fi
        printf '"%s" = { group = "%s", name = "%s", version = "%s" }\n' "$name" \
            "$(printf '%s' "$name" | cut -d: -f1)" "$(printf '%s' "$name" | cut -d: -f2)" "$version" >> "$tree/$member/jk.toml"
    done < "$work/held"
    relock
    while read -r member _; do
        cp "$work/manifests/$(printf '%s' "$member" | tr / _)" "$tree/$member/jk.toml"
    done < "$work/held"
    relock
fi
"$here/build-home.sh" "$JK_PACK_BUILD_HOME" --stop
if ! diff "$work/pins.committed" "$work/pins.stage2"; then
    echo "prove-bootstrap.sh: this pack locks other files than packs/java/jvm/jk-lock.toml pins" >&2
    exit 1
fi
# Which jars each plugin is laid down with: the released pack's answer on the checkout, whose lock
# pins the same files as the copy's (just compared). The pack under proof builds here, but the
# released jk does not send the outputRoot its ide/model needs. So ide/model is outside this proof
# until the pin moves to a release that sends it: then delete this step and JK_PACK_MODEL.
# shellcheck disable=SC2086 # one VAR=value per word is wanted
(cd "$here/jvm" && env $buildenv "$jk" ide --print-model --no-sources) > "$work/model.released"
"$here/build-home.sh" "$JK_PACK_BUILD_HOME" --stop # started without the pack under proof
sed "s|$here/jvm|$tree|g" "$work/model.released" > "$work/model.json"
if ! grep -qF "\"wsRoot\":\"$tree\"" "$work/model.json" || grep -qF "$here/jvm" "$work/model.json"; then
    echo "prove-bootstrap.sh: the released pack's model does not name $tree: its plugins would be stage 1's" >&2
    exit 1
fi
JK_PACK_MODEL="$work/model.json" JK_PACK_BUILT_BY="$work/packs" "$work/src/packs/java/assemble.sh"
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
