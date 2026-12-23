#!/bin/sh
# jk wrapper, written by `jk wrapper`: runs the jk installed for this user, and installs one first
# when there is none (the installer checks the release's signatures). Commit it beside jk.toml.
jk_bin="${JK_HOME:-${HOME:?is not set: set it, or JK_HOME}/.jk}/bin/jk"
if [ ! -x "$jk_bin" ]; then
  if found="$(command -v jk 2>/dev/null)" && [ "$found" != "$0" ] && [ -x "$found" ]; then
    exec "$found" "$@"
  fi
  url="${JK_INSTALL_URL:-https://jumpkick.build/install.sh}"
  echo "jk is not installed: installing it from $url" >&2
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" | sh || exit 1
  else
    wget -qO- "$url" | sh || exit 1
  fi
fi
exec "$jk_bin" "$@"
