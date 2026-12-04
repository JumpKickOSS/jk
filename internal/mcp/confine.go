package mcp

import (
	"slices"
	"strings"

	"jumpkick.build/jk/internal/osfile"
)

// Confinement is where the path arguments of the agent channel may point: inside the session's
// workspace or one of Roots. A session's workspace is the project it was pinned to (stdio `jk mcp`,
// the Jk-Project header), else the first dir it bound; the bind tool may move the bind only
// within it. A call with no session has no workspace: its paths must lie in Roots.
//
// Paths are compared after symbolic links are resolved (of the longest prefix that exists), so a
// link inside the workspace that points out of it does not carry a path out.
type Confinement struct {
	// Off lets a path argument name any directory the daemon's user can reach.
	Off bool
	// Roots are more directories every session may name (absolute).
	Roots []string
	// Hint is how the operator changes this, appended to a refusal ("" for none).
	Hint string
}

// errOutside is a refused path; its text is the refusal.
type errOutside struct{ msg string }

func (e *errOutside) Error() string { return e.msg }

// Allows reports whether path (absolute) may be named by a request whose workspaces are given:
// it lies, once links are resolved on both sides ([osfile.Within]), in one of them or in one of
// Roots, or confinement is off. The agent channel's one test, for MCP's arguments and the HTTP
// routes' paths (internal/httpapi, internal/front) alike.
func (cf Confinement) Allows(workspaces []string, path string) bool {
	if cf.Off {
		return true
	}
	for _, r := range workspaces {
		if r != "" && osfile.Within(r, path) {
			return true
		}
	}
	for _, r := range cf.Roots {
		if osfile.Within(r, path) {
			return true
		}
	}
	return false
}

// RemoteRefusal is the refusal of path when it is on a share, a device or a \\?\ path
// (osfile.RemoteVolume, Windows) that none of workspaces and Roots is on, nil otherwise or with
// confinement off. Checked before anything opens path: opening \\host\share connects to host with
// the user's credentials. Every confined door takes it: the HTTP routes' paths, a bound session's
// arguments (through Allows, osfile.Within) and an unbound session's first dir, which would
// otherwise become its workspace unchecked.
func (cf Confinement) RemoteRefusal(workspaces []string, path string) error {
	vol := osfile.RemoteVolume(path)
	if cf.Off || vol == "" || osfile.SameRemoteVolume(path, append(slices.Clone(workspaces), cf.Roots...)...) {
		return nil
	}
	// What allows it is said to the person (SECURITY.md), never as a recipe to the agent.
	msg := "refused: " + osfile.RemoteRefusal(path, vol) + "; only the person running jk can allow a share for agents (SECURITY.md, \"Paths are confined\")"
	if cf.Hint != "" {
		msg += ". " + cf.Hint
	}
	return &errOutside{msg: msg}
}

// First is nil when path (absolute) may become an unbound session's workspace: any directory, as
// a session's first dir is its own choice, except one on a share or device volume the operator
// has not allowed (RemoteRefusal).
func (cf Confinement) First(path string) error { return cf.RemoteRefusal(nil, path) }

// check is nil when path (absolute) may be used by a call whose workspace is root ("" for none).
func (cf Confinement) check(root, path string) error {
	var roots []string
	if root != "" {
		roots = []string{root}
	}
	if cf.Allows(roots, path) {
		return nil
	}
	if err := cf.RemoteRefusal(roots, path); err != nil {
		return err
	}
	var msg string
	if root == "" {
		msg = "refused: " + path + " is outside the roots an agent may name, and this call has no workspace (open a session with initialize; its first dir becomes its workspace)"
	} else {
		msg = "refused: " + path + " is outside this session's workspace " + root + "; paths from an agent stay inside it"
	}
	if len(cf.Roots) > 0 {
		msg += " or " + strings.Join(cf.Roots, ", ")
	}
	if cf.Hint != "" {
		msg += ". " + cf.Hint
	}
	return &errOutside{msg: msg}
}
