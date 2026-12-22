#!/bin/sh
# jk, as Homebrew installs it: a script that runs the jk in ~/.jk (JK_HOME moves it), which updates
# itself there. With none there it first runs jk's installer, which checks the release's signatures.
home="${JK_HOME:-${HOME:?}/.jk}"
jk="$home/bin/jk"
if [ ! -x "$jk" ]; then
  # stdin and stdout are the command's own. Another first run may have installed jk meanwhile.
  JK_INSTALL_VIA=homebrew sh "@INSTALLER@" </dev/null >&2 || [ -x "$jk" ] || exit 1
fi
case "${0##*/}" in jkx) jk="${jk}x" ;; esac
exec "$jk" "$@"
