# shellcheck shell=bash
# Sourced by remote-check.sh and session-series.sh.
#
# plain_name <option> <name>: ends the script unless <name> is one plain directory name. It goes,
# unquoted, into commands for the other host's shell, `rm -rf /var/tmp/<name>` among them: an empty
# one would remove all of /var/tmp there, ../x what is beside it, and "a b" two directories.
plain_name() {
	case "$2" in
	"" | [!A-Za-z0-9]* | *[!A-Za-z0-9._-]*)
		echo "$1 '$2': want a plain name (letters, digits, '.', '_' and '-', a letter or digit first)" >&2
		exit 2
		;;
	esac
}
