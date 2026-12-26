#!/bin/sh
# jk installer: the Go jk (client and daemon in one executable) and the packs, into $JK_HOME (default ~/.jk).
#
#   curl -fsSL https://jumpkick.build/install.sh | sh
#   curl -fsSL https://jumpkick.build/install.sh | sh -s -- --with-java
#
# --with-java (or JK_INSTALL_WITH=java) also installs the Java pack's files now, verified against
# the same signed SHA256SUMS; otherwise jk fetches them the first time a Java project needs them
# (`jk pack install java` does it later, for a CI image or a machine about to go offline).
#
# Environment:
#   JK_HOME          where jk lives (default $HOME/.jk); the binaries go to $JK_HOME/bin
#   JK_VERSION       a version to install (default: the latest)
#   JK_RELEASES_URL  the release site (default https://jumpkick.build/releases)
#   JK_RELEASE_KEYS  trusted ed25519 public keys, base64, comma separated, beside the ones
#                    built in below
#   JK_INSTALL_VIA   the package manager whose jk runs this: nothing is said about PATH then
#   JK_INSTALL_STALL  seconds a download may stand still before the install gives up (default 30)
#   JK_INSTALL_PLATFORM  <os>/<arch> to unpack another platform's build (darwin/arm64 into a
#                    folder shared with a Mac, say), made current on that machine by
#                    <home>/versions/<v>/bin/jk self activate <v>; default this machine's
#
# The release layout is docs/design/release.md's. LATEST and SHA256SUMS are signed (ed25519 SSH
# signatures, namespace jk-release); both are checked with ssh-keygen before anything they name is
# used, and the archive is checked against SHA256SUMS. Nothing is installed when a check fails.
#
# Everything runs from main, called on the last line: a download cut short does nothing.

# The release keys built in (ed25519 public keys, base64, space-separated): the one 0.70.0 and
# later are signed with. JK_RELEASE_KEYS adds to them.
BUILTIN_KEYS="SLhL+yeSmwEhZepcDRlzya3sit/601IlmIub0KTfni4="

# installed_record prints the INSTALLED record of the tree unpacked in $1 from archive $2 of digest
# $3: the files by path in byte order (LC_ALL=C), the same bytes jk and install.ps1 write
# (internal/release's TestInstalledRecordSameEverywhere runs this function alone).
installed_record() {
  printf 'archive %s %s\n' "$2" "$3"
  (cd "$1" && find bin packs FORM -type f 2>/dev/null | LC_ALL=C sort | while IFS= read -r f; do
    printf '%s  %s\n' "$(sha256 "$f")" "$f"
  done)
}

main() {
  set -eu
  with="${JK_INSTALL_WITH:-}"
  for a in "$@"; do
    case "$a" in
      --with-java) with="$with java" ;;
      *) printf 'jk install: unknown argument %s (want --with-java)\n' "$a" >&2; exit 2 ;;
    esac
  done
  home="${JK_HOME:-${HOME:?is not set: set it, or set JK_HOME to where jk is to live}/.jk}"
  base="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
  base="${base%/}"
  keys="$(printf '%s' "${JK_RELEASE_KEYS:-} $BUILTIN_KEYS" | tr ',' ' ')"

  need() { command -v "$1" >/dev/null 2>&1 || die "$1 is needed and not on PATH"; }
  die() { printf 'jk install: %s\n' "$*" >&2; exit 1; }
  say() { printf 'jk install: %s\n' "$*" >&2; }

  # Run as root into a home another user owns, everything it made would be root's, and that user's
  # jk could never update it: refused (the simpler rule than handing each file over).
  if [ "$(id -u)" = 0 ]; then
    d="$home"
    while [ ! -e "$d" ] && [ "$d" != "$(dirname "$d")" ]; do d="$(dirname "$d")"; done
    # shellcheck disable=SC2012 # one directory, its numeric owner: portable where find -printf is not
    owner="$(ls -nd "$d" | awk '{print $3}')"
    [ "$owner" = 0 ] || die "$home belongs to uid $owner, and this runs as root: run the installer as that user"
  fi

  # curl: https only, TLS 1.2 or later, redirects included; plain http only to this machine's
  # loopback (a local mirror or a test server), which no network path sits on. Either way the
  # signatures below decide what is installed.
  case "$base" in
    http://127.0.0.1:* | http://127.0.0.1/* | http://localhost:* | http://localhost/* | http://\[::1\]:* | http://\[::1\]/*)
      proto='=https,http' ;;
    *) proto='=https' ;;
  esac
  if command -v curl >/dev/null 2>&1; then
    # A server that does not answer, or stops sending, ends the install; it does not hang it.
    fetch() {
      curl -fsSL --proto "$proto" --proto-redir "$proto" --tlsv1.2 --connect-timeout 15 \
        --speed-limit 1024 --speed-time "${JK_INSTALL_STALL:-30}" --retry 2 -o "$2" "$1"
    }
  elif command -v wget >/dev/null 2>&1; then
    fetch() { wget -q -T "${JK_INSTALL_STALL:-30}" -O "$2" "$1"; } # busybox's wget takes no protocol options
  else
    die "curl or wget is needed"
  fi
  need tar
  if command -v sha256sum >/dev/null 2>&1; then
    sha256() { sha256sum "$1" | cut -d' ' -f1; }
  else
    need shasum
    sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
  fi
  [ -n "$(printf '%s' "$keys" | tr -d ' ')" ] || die "no release key is trusted: set JK_RELEASE_KEYS"

  case "$(uname -s)" in
    Linux) hostos=linux ;;
    Darwin) hostos=darwin ;;
    *) hostos="" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) hostarch=amd64 ;;
    aarch64 | arm64) hostarch=arm64 ;;
    *) hostarch="" ;;
  esac
  if [ -n "${JK_INSTALL_PLATFORM:-}" ]; then
    os="${JK_INSTALL_PLATFORM%%/*}"
    arch="${JK_INSTALL_PLATFORM#*/}"
    case "$os/$arch" in
      linux/amd64 | linux/arm64 | darwin/amd64 | darwin/arm64) ;;
      *) die "JK_INSTALL_PLATFORM=$JK_INSTALL_PLATFORM: want linux or darwin / amd64 or arm64 (Windows: install.ps1)" ;;
    esac
  else
    [ -n "$hostos" ] || die "this installer is for Linux and macOS; on Windows use install.ps1"
    [ -n "$hostarch" ] || die "no build for $(uname -m)"
    os=$hostos
    arch=$hostarch
  fi
  [ -z "$with" ] || [ -z "${JK_INSTALL_PLATFORM:-}" ] || die "--with-java installs packs with the installed jk, which runs on its own platform: run jk pack install java there"

  tmp="$(mktemp -d "${TMPDIR:-/var/tmp}/jk-install.XXXXXX")"
  part=""
  trap 'rm -rf "$tmp" ${part:+"$part"}' EXIT
  # A signal ends the install (and cleans up, by the trap above); it does not go on to the next step.
  trap 'exit 130' INT
  trap 'exit 143' TERM

  # sshpub KEY: an OpenSSH ssh-ed25519 line for a base64 raw 32-byte key, or failure.
  # The wire form is string "ssh-ed25519" || string <32 bytes>, then base64. 51 bytes encode to
  # 68 characters, so the line does not wrap.
  sshpub() {
    printf '\000\000\000\013ssh-ed25519\000\000\000\040' >"$tmp/wire"
    printf '%s' "$1" | base64 -d >>"$tmp/wire" 2>/dev/null || return 1
    [ "$(wc -c <"$tmp/wire" | tr -d '[:space:]')" = 51 ] || return 1
    printf 'ssh-ed25519 %s' "$(base64 <"$tmp/wire" | tr -d '[:space:]')"
  }
  # checks SSH FILE SIGFILE KEY: SSH (ssh-keygen) verifies the SSH signature in SIGFILE over FILE
  # by the base64 ed25519 public key KEY.
  checks() {
    pub=$(sshpub "$4") || return 1
    printf 'release@jumpkick.build namespaces="jk-release" %s\n' "$pub" >"$tmp/allowed"
    "$1" -Y verify -f "$tmp/allowed" -I release@jumpkick.build -n jk-release -s "$3" <"$2" >/dev/null 2>&1
  }
  # An ssh-keygen that verifies SSH signatures (OpenSSH 8.0 or later). macOS ships one;
  # its openssl is LibreSSL and cannot verify ed25519, so this installer does not use openssl.
  # Each candidate is tried on a throwaway signature over the one byte "r".
  probe_pub='NpUN2+pjgcSreAb/AIlJjLVLvlgx4MhK2vI+r9BEnbA='
  probe_sig='U1NIU0lHAAAAAQAAADMAAAALc3NoLWVkMjU1MTkAAAAgNpUN2+pjgcSreAb/AIlJjLVLvlgx4MhK2vI+r9BEnbAAAAAKamstcmVsZWFzZQAAAAAAAAAGc2hhNTEyAAAAUwAAAAtzc2gtZWQyNTUxOQAAAECXMucBYnLH0I5hbsTQL044UUNkqrhnY10d/NuiNBzxV4R+xjKCE8kKqbYPOw9rr4mOw5l7zCzPT0FoxUL0iPQC'
  printf 'r' >"$tmp/probe"
  printf '%s\n%s\n%s\n' '-----BEGIN SSH SIGNATURE-----' "$probe_sig" '-----END SSH SIGNATURE-----' >"$tmp/probe.sig"
  sshk=""
  for s in "$(command -v ssh-keygen 2>/dev/null || true)" /usr/bin/ssh-keygen; do
    if [ -n "$s" ] && [ -x "$s" ] && checks "$s" "$tmp/probe" "$tmp/probe.sig" "$probe_pub"; then
      sshk="$s"
      break
    fi
  done
  [ -n "$sshk" ] || die "no ssh-keygen here verifies signatures (OpenSSH 8.0 or later): install OpenSSH (on Linux, the openssh-client package) and run this again"

  # verify FILE SIG: the SSH signature SIG over FILE, by any trusted key.
  verify() {
    grep -q '^-----BEGIN SSH SIGNATURE-----' "$2" || die "$(basename "$2") is not an SSH signature"
    for k in $keys; do
      if checks "$sshk" "$1" "$2" "$k"; then
        return 0
      fi
    done
    die "$(basename "$1"): the signature matches no trusted release key"
  }

  version="${JK_VERSION:-}"
  if [ -z "$version" ]; then
    fetch "$base/latest/LATEST" "$tmp/LATEST" || die "cannot read $base/latest/LATEST"
    fetch "$base/latest/LATEST.sig" "$tmp/LATEST.sig" || die "cannot read LATEST.sig"
    verify "$tmp/LATEST" "$tmp/LATEST.sig"
    version="$(sed -n 's/^version \([0-9][0-9A-Za-z.+-]*\)$/\1/p' "$tmp/LATEST")"
    [ -n "$version" ] || die "LATEST names no version"
    # A signed LATEST can still be an old one (a stale cache, a mirror, a replay): one issued
    # before the newest this home accepted is refused, as jk self update refuses it.
    issued="$(sed -n 's/^issued \([0-9][0-9]*\)$/\1/p' "$tmp/LATEST")"
    [ -n "$issued" ] || die "LATEST has no issued line"
    seen=0
    [ -f "$home/versions/latest-issued" ] && seen="$(tr -cd 0-9 <"$home/versions/latest-issued")"
    [ "$issued" -ge "${seen:-0}" ] || die "LATEST was issued at $issued, before the one this home already saw ($seen): a stale or replayed release index; refusing it (JK_VERSION=<version> installs a version by name)"
  fi
  version="${version#v}"
  name="jk-$version-$os-$arch.tar.gz"
  say "installing jk $version ($os/$arch) into $home"

  fetch "$base/$version/SHA256SUMS" "$tmp/SHA256SUMS" || die "release $version is not published"
  fetch "$base/$version/SHA256SUMS.sig" "$tmp/SHA256SUMS.sig" || die "release $version has no signature"
  verify "$tmp/SHA256SUMS" "$tmp/SHA256SUMS.sig"
  want="$(awk -v n="$name" '$2 == n { print $1 }' "$tmp/SHA256SUMS")"
  [ -n "$want" ] || die "release $version has no build for $os/$arch"
  fetch "$base/$version/$name" "$tmp/$name" || die "cannot download $name"
  [ "$(sha256 "$tmp/$name")" = "$want" ] || die "$name does not match SHA256SUMS"

  dest="$home/versions/$version"
  # Writable by its owner alone, whatever the shell's umask.
  umask 022
  mkdir -p "$home/versions" "$home/bin"
  # A name of this run's own: two first runs of a package manager's jk may install at once.
  part="$dest.part-${tmp##*.}"
  mkdir "$part"
  tar -xzf "$tmp/$name" -C "$part"
  [ -x "$part/bin/jk" ] || die "$name holds no bin/jk"
  # What was unpacked, for jk to check before it makes this version current again (a rollback).
  installed_record "$part" "$name" "$want" >"$part/INSTALLED"
  # The signed SHA256SUMS beside the record: jk checks the record against it, and it against a
  # release key, before it makes this version current (now or at a rollback).
  cp "$tmp/SHA256SUMS" "$tmp/SHA256SUMS.sig" "$part/"
  # One unpacked before from the same archive, its files unchanged, is kept (a daemon of that
  # version reads its packs there); anything else goes aside and the new one in. Another run may
  # place its own at any point: what is there is looked at again, never taken for a failure.
  old="$dest.old-${tmp##*.}"
  tries=0
  while :; do
    if [ -e "$dest" ]; then
      if cmp -s "$dest/INSTALLED" "$part/INSTALLED"; then
        rm -rf "$part"
        break
      fi
      rm -rf "$old"
      mv "$dest" "$old" || [ ! -e "$dest" ] || die "cannot replace $dest"
    fi
    why="$(mv "$part" "$dest" 2>&1)" && break
    tries=$((tries + 1))
    [ -e "$dest" ] && [ "$tries" -lt 5 ] && continue
    # The one set aside goes back.
    [ -e "$dest" ] || [ ! -e "$old" ] || mv "$old" "$dest" || :
    die "cannot put jk $version in place: $why"
  done
  # A version placed just before the move took this one inside it: that one stays.
  rm -rf "$old" "${dest:?}/${part##*/}"
  if [ -n "${issued:-}" ] && [ "$issued" -gt "${seen:-0}" ]; then
    printf '%s\n' "$issued" >"$home/versions/latest-issued"
  fi
  if [ "$os/$arch" != "$hostos/$hostarch" ]; then
    # Another platform's build cannot run here to make itself current: that machine's jk does.
    say "unpacked jk $version ($os/$arch) into $dest; on that machine, $dest/bin/jk self activate $version makes it current"
    return 0
  fi
  # The unpacked jk makes itself current as every activation of the home does: under the home's
  # lock, recorded first, so a kill at any point leaves a home the next jk finishes; a record an
  # interrupted activation left is superseded by this install.
  JK_HOME="$home" "$dest/bin/jk" self activate "$version" >&2 || die "jk $version could not make itself current"

  say "installed $("$home/bin/jk" --version 2>/dev/null || echo "jk $version")"
  # The packs asked for now rather than on first use: each pack's archive, checked against the
  # signed SHA256SUMS here and against the digest its stub pins by jk pack install.
  for p in $with; do
    pa="jk-pack-$p-$version.tar.gz"
    pwant="$(awk -v n="$pa" '$2 == n { print $1 }' "$tmp/SHA256SUMS")"
    [ -n "$pwant" ] || die "release $version has no $pa"
    say "fetching the $p pack ($pa)"
    fetch "$base/$version/$pa" "$tmp/$pa" || die "cannot download $pa"
    [ "$(sha256 "$tmp/$pa")" = "$pwant" ] || die "$pa does not match SHA256SUMS"
    JK_HOME="$home" "$home/bin/jk" pack install "$p" --from "$tmp/$pa" >&2 || die "jk pack install $p failed"
  done
  # A package manager's jk is on PATH already, and runs this one.
  [ -z "${JK_INSTALL_VIA:-}" ] || return 0
  case ":${PATH:-}:" in
    *":$home/bin:"*) ;;
    *) say "add jk to your PATH: export PATH=\"$home/bin:\$PATH\"" ;;
  esac
}

main "$@"
