package osfile

import (
	"runtime"
	"strings"
)

// RemoteVolume is the volume p is on when, on Windows, that is not a drive letter (nor the current
// drive, for a rooted \x): a share (\\host\share), a device (\\.\COM1, \\.\pipe\x), or a path in
// the \\?\ or \??\ namespaces (\\?\C:\x, \\?\UNC\host\share, \\?\Volume{…}). A share is keyed as
// \\host\share however it is spelled (\\?\UNC\host\share, forward slashes). It is "" for every
// other path, and on every other system.
//
// Opening such a path connects to that host over SMB, offering the user's Windows credentials, or
// acts on that device, so the confined channels ([Within], the agent channel's checks) refuse one a
// request names before opening it, unless the operator allowed that volume (a root on it). A
// mapped drive letter (Z:\ for a share) is the user's own configuration and is a drive here.
func RemoteVolume(p string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	return windowsRemoteVolume(p)
}

// windowsRemoteVolume is RemoteVolume's parsing, on any system (so its table runs everywhere).
func windowsRemoteVolume(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	if strings.HasPrefix(s, `\??\`) {
		s = `\\?\` + s[len(`\??\`):]
	}
	if !strings.HasPrefix(s, `\\`) {
		return ""
	}
	parts := strings.Split(s[2:], `\`)
	first := func(n int, from []string) []string { return from[:min(n, len(from))] }
	if (parts[0] == "?" || parts[0] == ".") && len(parts) > 1 && strings.EqualFold(parts[1], "UNC") {
		parts = parts[2:] // \\?\UNC\host\share is \\host\share
	}
	return `\\` + strings.Join(first(2, parts), `\`)
}

// SameRemoteVolume reports whether p's remote volume is "" or that of one of roots: whether the
// confined channels may open p as far as its volume goes.
func SameRemoteVolume(p string, roots ...string) bool {
	v := RemoteVolume(p)
	if v == "" {
		return true
	}
	for _, r := range roots {
		if strings.EqualFold(RemoteVolume(r), v) {
			return true
		}
	}
	return false
}

// RemoteRefusal is why p, on remote volume vol, is not opened for a confined caller: the caller
// appends what allows it.
func RemoteRefusal(p, vol string) string {
	return p + " is on " + vol + ", a network share or a device, which jk does not open for an agent's request: " +
		"opening it would connect to that host with your Windows credentials (or act on that device)"
}
