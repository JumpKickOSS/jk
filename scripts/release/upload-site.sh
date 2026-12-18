#!/usr/bin/env bash
# Puts a signed release on jumpkick.build/releases: run by the orchestrator, under the owner's
# Google account, from the files of the GitHub release (gh release download) or the release
# workflow's `site` artifact. jumpkick.build/releases/* is a Firebase Hosting redirect (302) to
# the bucket's releases/ folder, so this writes the bucket and nothing else. In order:
#
#   1. lays DIR out as the site (a flat download: LATEST and LATEST.sig to latest/, the rest to
#      VERSION/) and verifies it as a client does, against the keys install.sh builds in;
#   2. refuses a version the site already serves with another SHA256SUMS (a version never
#      changes); else copies VERSION/ in, never overwriting an object (gsutil cp -n), cached for a
#      year (a version directory is immutable);
#   3. checks the site now serves every file of VERSION/ as signed (jk-dist verify over HTTPS);
#   4. only then moves the pointers: latest/INDEX and latest/INDEX.sig (the release index, refused
#      unless it is made from and newer than the one the site serves, checked before any upload and
#      again here), then latest/LATEST.sig and latest/LATEST, uncached;
#   5. verifies LATEST and INDEX as a client sees them, and keeps a copy of the INDEX and INDEX.sig
#      it served (<scratch>/served/, below).
#
# With --index, only the pointers DIR holds (latest/INDEX and its signature, written by index.sh
# for a withdrawal or a tombstone, and LATEST when index.sh --latest moved it), each verified first.
#
# The index is written with a precondition: each object only if it is still the one the check
# read (its generation, x-goog-if-generation-match; 0 for one that did not exist), so two operators
# uploading at once cannot both land, and the second learns of the first. INDEX goes before
# INDEX.sig: a client reading between the two sees a pair that does not verify and keeps its own
# copy, and a cut between the two leaves the site serving such a pair. Then no index follows the
# served one until it is repaired: `--repair FILE` takes the kept copy of the last served INDEX
# that verified (FILE.sig beside it, as every successful upload keeps them in <scratch>/served/),
# and is accepted only while the served pair does not verify, for an index that verifies, is made
# from FILE (its previous line) and issued after it.
# Nothing is deleted by this script. (The Java pack's build downloads its pinned 0.60.0 files from
# gs://<bucket>/bootstrap/, not from releases/.)
#
#   scripts/release/upload-site.sh VERSION DIR [--repair FILE]
#   scripts/release/upload-site.sh --index DIR [--repair FILE]
#
#   JK_RELEASE_BUCKET   the bucket (default jumpkick); objects go to gs://<bucket>/releases/
#   JK_RELEASES_URL     the public URL it serves at (default https://jumpkick.build/releases)
#   JK_RELEASE_KEYS     the trusted keys (default install.sh's BUILTIN_KEYS)
#   CLOUDSDK_CORE_ACCOUNT  the Google account gsutil writes as (the owner's; gcloud's active
#                       account on the workstation may be another)
#   JK_SITE_DEST        a local directory instead of the bucket (the dry run: a file server over it
#                       plays the site; the precondition is then a stand-in: the files' digests
#                       read before the check, compared again before each copy); JK_UPLOAD_DRY_RUN=1
#                       prints each gsutil command instead
#   JK_RELEASE_SCRATCH  where the kept copy of the served index lives (default
#                       ${XDG_CACHE_HOME:-$HOME/.cache}/jk-release): <scratch>/served/INDEX, INDEX.sig
set -euo pipefail
cd "$(dirname "$0")/../.."
usage="usage: upload-site.sh VERSION DIR [--repair FILE] | --index DIR [--repair FILE]"
index_only=0
repair=""
args=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --index) index_only=1 ;;
    --repair)
      repair="${2:?$usage}"
      shift
      ;;
    *) args+=("$1") ;;
  esac
  shift
done
if [ "$index_only" = 1 ]; then
  [ "${#args[@]}" = 1 ] || { echo "$usage" >&2; exit 2; }
  version=""
  src="${args[0]}"
else
  [ "${#args[@]}" = 2 ] || { echo "$usage" >&2; exit 2; }
  version="${args[0]#v}"
  src="${args[1]}"
  [ -n "$version" ] || { echo "$usage" >&2; exit 2; }
fi
[ -z "$repair" ] || [ -f "$repair" ] || { echo "upload-site.sh: --repair $repair: no such file (the kept copy: <scratch>/served/INDEX)" >&2; exit 2; }
kept="${JK_RELEASE_SCRATCH:-${XDG_CACHE_HOME:-$HOME/.cache}/jk-release}/served"
bucket="${JK_RELEASE_BUCKET:-jumpkick}"
base="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
base="${base%/}"
keys="${JK_RELEASE_KEYS:-$(sed -n 's/^BUILTIN_KEYS="\(.*\)"$/\1/p' install.sh)}"
[ -n "$keys" ] || { echo "upload-site.sh: no trusted key (install.sh's BUILTIN_KEYS is empty)" >&2; exit 1; }
export JK_RELEASE_KEYS="$keys"
die() { echo "upload-site.sh: $*" >&2; exit 1; }
distcmd() { go run ./internal/release/cmd/jk-dist "$@"; }
repairflag=()
[ -z "$repair" ] || repairflag=(-repair-from "$repair")

work="$(mktemp -d "${TMPDIR:-/var/tmp}/jk-upload.XXXXXX")"
trap 'rm -rf "$work"' EXIT

# index_check: what the site serves of the staged index (served_index, served_sig: 1 when the
# served object has the staged bytes), then the check that the staged index may replace it. When
# the site serves the staged INDEX already (a run of this very directory was cut short after it),
# there is nothing to check it against: the staged pair verifies, and the upload goes on.
index_check() {
  served_index=0 served_sig=0
  [ "${JK_UPLOAD_DRY_RUN:-}" = 1 ] || {
    curl -fsS -o "$work/served-INDEX" "$base/latest/INDEX" 2>/dev/null && cmp -s "$work/served-INDEX" "$stage/latest/INDEX" && served_index=1
    curl -fsS -o "$work/served-INDEX.sig" "$base/latest/INDEX.sig" 2>/dev/null && cmp -s "$work/served-INDEX.sig" "$stage/latest/INDEX.sig" && served_sig=1
  }
  # A repair is of a pair that does not verify: with --repair, the served check says so.
  if [ "$served_index" = 1 ] && [ "${#repairflag[@]}" = 0 ]; then
    echo "upload-site.sh: the site serves this INDEX already (an upload cut short): going on from there"
    distcmd verify -site "$stage" -pointers
    return
  fi
  distcmd verify -site "$stage" -pointers -served "$base" "${repairflag[@]}"
}
stage="$work/site"
if [ "$index_only" = 0 ]; then
  mkdir -p "$stage/$version" "$stage/latest"
  # Only the files a release is made of: what SHA256SUMS lists, its signature, the Sigstore bundles,
  # the package manifests and the pointer. Anything else in DIR is left out, and said so.
  from="$src"
  [ -f "$src/$version/SHA256SUMS" ] && from="$src/$version"
  [ -f "$from/SHA256SUMS" ] || die "$src has no SHA256SUMS of $version"
  latestdir="$from"
  [ -f "$src/latest/LATEST" ] && latestdir="$src/latest"
  cp "$latestdir/LATEST" "$latestdir/LATEST.sig" "$stage/latest/" || die "$src has no LATEST and LATEST.sig"
  cp "$latestdir/INDEX" "$latestdir/INDEX.sig" "$stage/latest/" || die "$src has no INDEX and INDEX.sig (the release index sign.sh --latest writes)"
  for f in "$from"/*; do
    n="$(basename "$f")"
    case "$n" in
      SHA256SUMS | SHA256SUMS.sig | jk.rb | jk.json | *.sigstore.json) cp "$f" "$stage/$version/" ;;
      LATEST | LATEST.sig | INDEX | INDEX.sig) ;;
      *)
        if awk -v n="$n" '$2 == n { found = 1 } END { exit !found }' "$from/SHA256SUMS"; then
          cp "$f" "$stage/$version/"
        else
          echo "upload-site.sh: $n is not part of release $version: left out"
        fi
        ;;
    esac
  done
  grep -qx "version $version" "$stage/latest/LATEST" || die "$src's LATEST does not name $version"
  distcmd verify -site "$stage" -version "$version"
  distcmd verify -site "$stage"
  # An index not made from the served one (signed before a withdrawal was published, or beside
  # another change) never replaces it: it names the served index's digest as its previous.
  index_check
fi

# served_state DEST: what the site holds at DEST now, for the precondition: the object's generation
# (0: none). With JK_SITE_DEST the store is modelled as the bucket is: a counter per object in
# <dest>/.generation/, bumped by every write (site_write), the same bytes written again included.
served_state() {
  if [ -n "${JK_SITE_DEST:-}" ]; then
    if [ -f "$JK_SITE_DEST/.generation/$1" ]; then cat "$JK_SITE_DEST/.generation/$1"
    elif [ -e "$JK_SITE_DEST/$1" ]; then echo 1
    else echo 0; fi
  elif [ "${JK_UPLOAD_DRY_RUN:-}" = 1 ]; then
    echo "<generation of $1>"
  else
    local g
    g="$(gsutil stat "gs://$bucket/releases/$1" 2>/dev/null | sed -n 's/^ *Generation: *//p')" || true
    echo "${g:-0}"
  fi
}

# pointer_states: the index's objects as the check is about to read them (INDEX, then INDEX.sig).
# Read before the check, so a change after this read fails the precondition whether the check saw
# it or not.
pointer_states() {
  pre_index="$(served_state latest/INDEX)"
  pre_sig="$(served_state latest/INDEX.sig)"
}

# site_write SRC DEST: one object of the JK_SITE_DEST store, its generation bumped.
site_write() {
  local g
  g="$(served_state "$2")"
  mkdir -p "$(dirname "$JK_SITE_DEST/$2")" "$(dirname "$JK_SITE_DEST/.generation/$2")"
  cp "$1" "$JK_SITE_DEST/$2"
  echo $((g + 1)) >"$JK_SITE_DEST/.generation/$2"
}

# put_if SRC DEST STATE: one uncached pointer object, only while the site still holds STATE there.
put_if() {
  if [ -n "${JK_SITE_DEST:-}" ]; then
    [ "$(served_state "$2")" = "$3" ] ||
      die "the site's $2 changed since the check read it (another upload?): nothing more is written; check the served index and upload again"
    site_write "$1" "$2"
  elif [ "${JK_UPLOAD_DRY_RUN:-}" = 1 ]; then
    echo "dry-run: gsutil -q -h \"Cache-Control:no-cache, max-age=0\" -h x-goog-if-generation-match:$3 cp $1 gs://$bucket/releases/$2"
  else
    gsutil -q -h "Cache-Control:no-cache, max-age=0" -h "x-goog-if-generation-match:$3" cp "$1" "gs://$bucket/releases/$2" ||
      die "gs://$bucket/releases/$2 is not the object the check read (another upload?), or could not be written: check the served index and upload again"
  fi
}

# put_index: INDEX, then INDEX.sig, each under its precondition; the copy kept after. An object
# the site serves already with these very bytes is not written again: a run cut short after it
# (between INDEX and INDEX.sig, or before LATEST) is finished by running it again with the same
# directory.
put_index() {
  [ -z "${JK_UPLOAD_TEST_BETWEEN:-}" ] || bash -c "$JK_UPLOAD_TEST_BETWEEN" # the rehearsal's second operator
  [ "$served_index" = 1 ] || put_if "$stage/latest/INDEX" latest/INDEX "$pre_index"
  [ "$served_sig" = 1 ] || put_if "$stage/latest/INDEX.sig" latest/INDEX.sig "$pre_sig"
  [ -z "${JK_UPLOAD_TEST_STOP_AFTER_INDEX:-}" ] || die "stopped after the index, before LATEST (the rehearsal's interrupted operator)"
}


# keep_served: the index just served and verified, the base of a later --repair.
keep_served() {
  [ "${JK_UPLOAD_DRY_RUN:-}" = 1 ] && return 0
  mkdir -p "$kept"
  cp "$stage/latest/INDEX" "$kept/INDEX.new" && cp "$stage/latest/INDEX.sig" "$kept/INDEX.sig.new"
  mv "$kept/INDEX.new" "$kept/INDEX" && mv "$kept/INDEX.sig.new" "$kept/INDEX.sig"
  echo "upload-site.sh: kept a copy of the served index in $kept"
}

# put CACHE SRC DEST keep|replace: one object; keep never overwrites one that exists.
put() {
  local noclobber=()
  [ "$4" = keep ] && noclobber=(-n)
  if [ -n "${JK_SITE_DEST:-}" ]; then
    if [ -e "$JK_SITE_DEST/$3" ] && [ "$4" = keep ]; then return 0; fi
    site_write "$2" "$3"
  elif [ "${JK_UPLOAD_DRY_RUN:-}" = 1 ]; then
    echo "dry-run: gsutil -q -h \"Cache-Control:$1\" cp ${noclobber[*]} $2 gs://$bucket/releases/$3"
  else
    gsutil -q -h "Cache-Control:$1" cp "${noclobber[@]}" "$2" "gs://$bucket/releases/$3"
  fi
}

if [ "$index_only" = 1 ]; then
  # The pointers only: DIR's INDEX (and LATEST, when it holds one) over what the site serves,
  # verified together before anything is written.
  rm -rf "$stage"
  mkdir -p "$stage/latest"
  latestdir="$src"
  [ -f "$src/latest/INDEX" ] && latestdir="$src/latest"
  cp "$latestdir/INDEX" "$latestdir/INDEX.sig" "$stage/latest/" || die "$src has no INDEX and INDEX.sig"
  if [ -f "$latestdir/LATEST" ]; then
    cp "$latestdir/LATEST" "$latestdir/LATEST.sig" "$stage/latest/"
  else
    for f in LATEST LATEST.sig; do
      curl -fsSL -o "$stage/latest/$f" "$base/latest/$f" || die "cannot read $base/latest/$f"
    done
  fi
  pointer_states
  index_check
  put_index
  if [ -f "$latestdir/LATEST" ]; then
    put "no-cache, max-age=0" "$stage/latest/LATEST.sig" latest/LATEST.sig replace
    put "no-cache, max-age=0" "$stage/latest/LATEST" latest/LATEST replace
  fi
  [ "${JK_UPLOAD_DRY_RUN:-}" = 1 ] && exit 0
  distcmd verify -site "$base" -pointers
  keep_served
  echo "upload-site.sh: $base serves the release index issued $(sed -n 's/^issued //p' "$stage/latest/INDEX")"
  exit 0
fi

if curl -fsSL -o "$work/served-SHA256SUMS" "$base/$version/SHA256SUMS" 2>/dev/null; then
  cmp -s "$work/served-SHA256SUMS" "$stage/$version/SHA256SUMS" ||
    die "$base/$version is published already with another SHA256SUMS: a version never changes"
  echo "upload-site.sh: $base/$version is served already with this SHA256SUMS; copying only what is missing"
fi
[ -n "${JK_SITE_DEST:-}" ] || [ "${JK_UPLOAD_DRY_RUN:-}" = 1 ] ||
  echo "upload-site.sh: writing gs://$bucket/releases/ as ${CLOUDSDK_CORE_ACCOUNT:-the active gcloud account}"
n=0
for f in "$stage/$version"/*; do
  put "public, max-age=31536000, immutable" "$f" "$version/$(basename "$f")" keep
  n=$((n + 1))
done
echo "upload-site.sh: $n files of $version copied"

[ "${JK_UPLOAD_DRY_RUN:-}" = 1 ] && { echo "dry-run: then jk-dist verify -site $base -version $version, the pointer, jk-dist verify -site $base"; exit 0; }
# The pointer moves only once every file is served as signed.
distcmd verify -site "$base" -version "$version" || die "$base does not serve $version as signed: the pointer is not moved"
# Again, just before the pointers move: an index published while the files were copied wins, and
# one published after this check fails the precondition.
pointer_states
index_check || die "the site's index changed meanwhile: sign.sh --latest again, then upload"
put_index
put "no-cache, max-age=0" "$stage/latest/LATEST.sig" latest/LATEST.sig replace
put "no-cache, max-age=0" "$stage/latest/LATEST" latest/LATEST replace
distcmd verify -site "$base"
keep_served
echo "upload-site.sh: $base serves jk $version, and latest/LATEST names it"
