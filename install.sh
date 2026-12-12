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
#   JK_INSTALL_PLATFORM  <os>/<arch> to install another platform's build (darwin/arm64 into a
#                    folder shared with a Mac, say); default this machine's
#
# The release layout is docs/design/release.md's. LATEST and SHA256SUMS are signed (ed25519 SSH
# signatures, namespace jk-release); both are checked with ssh-keygen before anything they name is
# used, and the archive is checked against SHA256SUMS. Nothing is installed when a check fails.
#
# Everything runs from main, called on the last line: a download cut short does nothing.

# The release keys built in (ed25519 public keys, base64, space-separated): the one 0.70.0 and
# later are signed with. JK_RELEASE_KEYS adds to them.
BUILTIN_KEYS="SLhL+yeSmwEhZepcDRlzya3sit/601IlmIub0KTfni4="

main() {
  set -eu
  with="${JK_INSTALL_WITH:-}"
  for a in "$@"; do
    case "$a" in
      --with-java) with="$with java" ;;
      *) printf 'jk install: unknown argument %s (want --with-java)\n' "$a" >&2; exit 2 ;;
    esac
  done
  home="${JK_HOME:-$HOME/.jk}"
  base="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
  base="${base%/}"
  keys="$(printf '%s' "${JK_RELEASE_KEYS:-} $BUILTIN_KEYS" | tr ',' ' ')"

  need() { command -v "$1" >/dev/null 2>&1 || die "$1 is needed and not on PATH"; }
  die() { printf 'jk install: %s\n' "$*" >&2; exit 1; }
  say() { printf 'jk install: %s\n' "$*" >&2; }

  # curl: https only, TLS 1.2 or later, redirects included; plain http only to this machine's
  # loopback (a local mirror or a test server), which no network path sits on. Either way the
  # signatures below decide what is installed.
  case "$base" in
    http://127.0.0.1:* | http://127.0.0.1/* | http://localhost:* | http://localhost/* | http://\[::1\]:* | http://\[::1\]/*)
      proto='=https,http' ;;
    *) proto='=https' ;;
  esac
  if command -v curl >/dev/null 2>&1; then
    fetch() { curl -fsSL --proto "$proto" --proto-redir "$proto" --tlsv1.2 -o "$2" "$1"; }
  elif command -v wget >/dev/null 2>&1; then
    fetch() { wget -q -O "$2" "$1"; } # busybox's wget takes no protocol options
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

  if [ -n "${JK_INSTALL_PLATFORM:-}" ]; then
    os="${JK_INSTALL_PLATFORM%%/*}"
    arch="${JK_INSTALL_PLATFORM#*/}"
    case "$os/$arch" in
      linux/amd64 | linux/arm64 | darwin/amd64 | darwin/arm64) ;;
      *) die "JK_INSTALL_PLATFORM=$JK_INSTALL_PLATFORM: want linux or darwin / amd64 or arm64 (Windows: install.ps1)" ;;
    esac
  else
    case "$(uname -s)" in
      Linux) os=linux ;;
      Darwin) os=darwin ;;
      *) die "this installer is for Linux and macOS; on Windows use install.ps1" ;;
    esac
    case "$(uname -m)" in
      x86_64 | amd64) arch=amd64 ;;
      aarch64 | arm64) arch=arm64 ;;
      *) die "no build for $(uname -m)" ;;
    esac
  fi

  tmp="$(mktemp -d "${TMPDIR:-/var/tmp}/jk-install.XXXXXX")"
  trap 'rm -rf "$tmp"' EXIT INT TERM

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
  mkdir -p "$home/versions" "$home/bin"
  rm -rf "$dest.part"
  mkdir -p "$dest.part"
  tar -xzf "$tmp/$name" -C "$dest.part"
  [ -x "$dest.part/bin/jk" ] || die "$name holds no bin/jk"
  rm -rf "$dest"
  mv "$dest.part" "$dest"

  # Copies, the running ones renamed aside: a jk in use keeps its file.
  for f in "$dest"/bin/*; do
    b="$(basename "$f")"
    cp "$f" "$home/bin/$b.new"
    chmod 755 "$home/bin/$b.new"
    [ -e "$home/bin/$b" ] && mv -f "$home/bin/$b" "$home/bin/$b.old"
    mv -f "$home/bin/$b.new" "$home/bin/$b"
  done
  if [ -e "$home/bin/jk" ]; then
    rm -f "$home/bin/jkx.new"
    if ln -s jk "$home/bin/jkx.new" 2>/dev/null || ln "$home/bin/jk" "$home/bin/jkx.new" 2>/dev/null; then
      mv -f "$home/bin/jkx.new" "$home/bin/jkx"
    else
      cp "$home/bin/jk" "$home/bin/jkx.new"
      chmod 755 "$home/bin/jkx.new"
      [ -e "$home/bin/jkx" ] && mv -f "$home/bin/jkx" "$home/bin/jkx.old"
      mv -f "$home/bin/jkx.new" "$home/bin/jkx"
    fi
  fi
  if [ -d "$dest/packs" ]; then
    rm -rf "$home/packs.new"
    cp -R "$dest/packs" "$home/packs.new"
    rm -rf "$home/packs"
    mv "$home/packs.new" "$home/packs"
  fi
  cur=""
  [ -f "$home/versions/current" ] && cur="$(cat "$home/versions/current")"
  if [ -n "$cur" ] && [ "$cur" != "$version" ]; then
    printf '%s\n' "$cur" >"$home/versions/previous"
  fi
  printf '%s\n' "$version" >"$home/versions/current"
  if [ -n "${issued:-}" ] && [ "$issued" -gt "${seen:-0}" ]; then
    printf '%s\n' "$issued" >"$home/versions/latest-issued"
  fi

  say "installed $("$home/bin/jk" --version 2>/dev/null || echo "jk $version")"
  # The packs asked for now rather than on first use: each pack's archive, checked against the
  # signed SHA256SUMS here and against the digest its stub pins by jk pack install.
  [ -z "$with" ] || [ -z "${JK_INSTALL_PLATFORM:-}" ] || die "--with-java installs packs with the installed jk, which runs on its own platform: run jk pack install java there"
  for p in $with; do
    pa="jk-pack-$p-$version.tar.gz"
    pwant="$(awk -v n="$pa" '$2 == n { print $1 }' "$tmp/SHA256SUMS")"
    [ -n "$pwant" ] || die "release $version has no $pa"
    say "fetching the $p pack ($pa)"
    fetch "$base/$version/$pa" "$tmp/$pa" || die "cannot download $pa"
    [ "$(sha256 "$tmp/$pa")" = "$pwant" ] || die "$pa does not match SHA256SUMS"
    JK_HOME="$home" "$home/bin/jk" pack install "$p" --from "$tmp/$pa" >&2 || die "jk pack install $p failed"
  done
  case ":${PATH:-}:" in
    *":$home/bin:"*) ;;
    *) say "add jk to your PATH: export PATH=\"$home/bin:\$PATH\"" ;;
  esac
}

main "$@"
