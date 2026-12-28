package protocol

import (
	"encoding/json"
	"slices"
	"strings"
)

// ---- dependency queries and edits (client → jkd → pack) ----
//
// The deps/* family answers what a user asks of a project's dependencies, in any language: the
// resolved tree, why a package is there at the version it has, what could move, and edits to
// the manifest. The same params and result travel on both contracts: a client names a project
// directory (Dir) and members; jkd asks each member's pack with the members it owns and the
// pack's lock section (Lock), and joins the answers. A package is the pack's own spelling
// (maven:org.slf4j:slf4j-api, npm:react), as in ResolvedPackage; a scope is the pack's word for
// the role a dependency plays (main, test, processor, dev, peer), rendered as given.

// DepsParams: deps/tree, deps/why and deps/outdated.
type DepsParams struct {
	// Dir is the project (client → jkd); Members narrows it (empty: the member Dir names, else
	// every member). jkd sends the pack only Members, each one of the pack's.
	Dir string `json:"dir,omitempty"`
	// Root is the workspace's root (jkd → pack, always): the workspace the request is about.
	Root    string   `json:"root,omitempty"`
	Members []string `json:"members,omitempty"`
	// Package is what deps/why asks about: a package id, or a name the pack matches (a Maven
	// group:artifact, an artifact alone, an npm name).
	Package string `json:"package,omitempty"`
	// Packages narrows deps/outdated to these (jk update's, spelled as Package); empty: every one.
	Packages []string `json:"packages,omitempty"`
	// Lock is the pack's lock section (jkd → pack), as deps/resolve gets it.
	Lock json.RawMessage `json:"lock,omitempty"`
	// Features names optional capabilities of the members' manifests to turn on beside their
	// defaults; NoDefaultFeatures leaves the defaults off (deps/tree, deps/why: the graph as a
	// build under that selection would see it).
	Features          []string `json:"features,omitempty"`
	NoDefaultFeatures bool     `json:"noDefaultFeatures,omitempty"`
	// Offline: deps/outdated answers from what is on this machine.
	Offline bool `json:"offline,omitempty"`
	// Update (client → jkd) is that deps/outdated is jk update's question, whose lock job comes next:
	// a lock of an older form, which that job writes anew, refuses nothing.
	Update bool   `json:"update,omitempty"`
	Token  string `json:"token,omitempty"`
	// Env (client → jkd) is the asker's environment, as ImportParams.Env.
	Env map[string]string `json:"env,omitempty"`
}

// DepsResult is each member's answer.
type DepsResult struct {
	Members     []MemberDeps `json:"members,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	// Unknown (pack → jkd) are those of the request's packages that nothing the asked members
	// declare or resolve answers to; a name no pack knows is an error of jkd's answer.
	Unknown []string `json:"unknown,omitempty"`
	// Network is the registry traffic jkd sent for the question, by host, as a job's outcome has it.
	Network []HostTraffic `json:"network,omitempty"`
}

// MemberDeps is one member's answer to a deps/* query; the field of the query asked is set.
type MemberDeps struct {
	Member string `json:"member"`
	Pack   string `json:"pack,omitempty"`
	// Tree (deps/tree): the member's direct dependencies, each with what it brings, as resolved.
	Tree []DepNode `json:"tree,omitempty"`
	// Paths (deps/why): every way the member reaches the package asked about.
	Paths []DepPath `json:"paths,omitempty"`
	// Updates (deps/outdated): the packages that have a newer version than the one resolved.
	Updates []DepUpdate `json:"updates,omitempty"`
}

// DepNode is a package in a resolved tree.
type DepNode struct {
	Package string `json:"package"`
	Version string `json:"version,omitempty"`
	// Requested is the selector the parent asked for, when the resolution picked another version.
	Requested string `json:"requested,omitempty"`
	Scope     string `json:"scope,omitempty"`
	// Note is the pack's word on this node: "seen above" (its dependencies are listed once),
	// "managed", "omitted: conflict".
	Note string    `json:"note,omitempty"`
	Deps []DepNode `json:"deps,omitempty"`
}

// DepPath is one way a member reaches a package.
type DepPath struct {
	// Chain is package@version from the member's direct dependency to the package asked about.
	Chain []string `json:"chain"`
	Scope string   `json:"scope,omitempty"`
	// Rule is why the package has the version it has: the pack's sentence (the highest version
	// any path asks for, a platform's pin, the lock's preference, a member's constraint).
	Rule string `json:"rule,omitempty"`
}

// DepUpdate is a package with a newer version. One a member has at two versions, each on a path of its
// own, has an update for each, told apart by Scope.
type DepUpdate struct {
	Package string `json:"package"`
	Current string `json:"current"`
	// Latest is the newest version the repositories list; Compatible the newest the member's
	// selector or the package's compatibility rule (the same major) admits.
	Latest     string `json:"latest,omitempty"`
	Compatible string `json:"compatible,omitempty"`
	// Scope is the roles that version is resolved for, comma-separated in the pack's words.
	Scope string `json:"scope,omitempty"`
	// Direct says the member declares the package itself; Selector is what it declares (an exact
	// version is a pin, which jk update moves; a range or "latest" floats on a relock).
	Direct   bool   `json:"direct,omitempty"`
	Selector string `json:"selector,omitempty"`
	// Table is the pack's own table whose version this is, when no dependency table declares the
	// package: jk update takes it for the package's name.
	Table string `json:"table,omitempty"`
}

// Move is the version jk update moves u's pin to: the newest on its major, or with major the newest;
// empty when u is none of names (no names: every package is) or no pin a newer version is out for. A
// range or latest has none: the relock moves it, and the manifest keeps its text.
func (u DepUpdate) Move(names []string, major bool) string {
	to := u.Compatible
	if major {
		to = u.Latest
	}
	if !u.Direct || to == u.Current || u.Selector != u.Current || len(names) > 0 && !slices.ContainsFunc(names, u.named) {
		return ""
	}
	return to
}

// named reports whether name is u's package, with its kind or without, the end of it, or the table that holds its version.
func (u DepUpdate) named(name string) bool {
	kind, _, _ := strings.Cut(u.Package, ":")
	return strings.HasSuffix(u.Package, ":"+strings.TrimPrefix(name, kind+":")) || u.Table != "" && name == u.Table
}

// DepsEditParams: deps/edit. Add and Remove change a member's manifest; the pack answers the new
// text of each file it edits (keeping comments and layout), and jkd writes them.
type DepsEditParams struct {
	Dir string `json:"dir,omitempty"`
	// Root is the workspace's root (jkd → pack, always).
	Root   string `json:"root,omitempty"`
	Member string `json:"member,omitempty"`
	// Add are dependencies to declare (or whose version to change); Remove, by package or name.
	Add    []DepChange `json:"add,omitempty"`
	Remove []string    `json:"remove,omitempty"`
	// Members (client → jkd), in place of Member, Add and Remove, are several members' changes made as
	// one edit (jk update's): each member's manifest is written or none is.
	Members []MemberChange `json:"members,omitempty"`
	// DryRun answers the edits without writing them (client → jkd).
	DryRun bool `json:"dryRun,omitempty"`
	// Update is that the edit is jk update's (DepsParams.Update): each package's version changes
	// where it is written for the member, which may be the workspace's manifest.
	Update bool `json:"update,omitempty"`
	// Lock is the pack's lock section (jkd → pack): one it cannot use fails the edit, before a
	// manifest is written that no lock would follow.
	Lock json.RawMessage `json:"lock,omitempty"`
	// Offline: a version the pack must look up (an Add without one) comes from this machine.
	Offline bool   `json:"offline,omitempty"`
	Token   string `json:"token,omitempty"`
	// Env (client → jkd) is the asker's environment, as ImportParams.Env.
	Env map[string]string `json:"env,omitempty"`
}

// MemberChange is what one member of an edit of several declares.
type MemberChange struct {
	Member string      `json:"member"`
	Add    []DepChange `json:"add"`
}

// Moves are the changes jk update makes to members' manifests: every pin DepUpdate.Move moves.
func Moves(members []MemberDeps, names []string, major bool) []MemberChange {
	var out []MemberChange
	for _, m := range members {
		c := MemberChange{Member: m.Member}
		for _, u := range m.Updates {
			if to := u.Move(names, major); to != "" {
				c.Add = append(c.Add, DepChange{Package: u.Package, Version: to, Scope: u.Scope})
			}
		}
		if len(c.Add) > 0 {
			out = append(out, c)
		}
	}
	return out
}

// DepChange is one dependency to declare.
type DepChange struct {
	// Package is the package or a name the pack resolves (a Maven group:artifact, an alias).
	Package string `json:"package"`
	// Version is the selector to write; empty asks the pack for the newest release.
	Version string `json:"version,omitempty"`
	// Scope is the role (main by default; the pack's words, test, processor, ...); an update's is that
	// of the DepUpdate it moves, which a package resolved at two versions has one of for each.
	Scope string `json:"scope,omitempty"`
}

// DepsEditResult is the edits and what they declare.
type DepsEditResult struct {
	Edits []FileEdit `json:"edits,omitempty"`
	// Declared says, one line each, what the manifest now declares that it did not ("commons-lang3
	// = 3.21.0 in [java.dependencies]"), and what it no longer does.
	Declared []string `json:"declared,omitempty"`
	// Members (jkd → client) is Declared by member, for an edit of several: a line about a version they
	// share is each one's here, and once in Declared.
	Members []MemberDeclared `json:"members,omitempty"`
	// Changed are the packages whose version an update's edits change; one that is at its version
	// already is not among them.
	Changed []string `json:"changed,omitempty"`
	// Relock (jkd → client) is the members the lock job after the edit resolves beside those of its
	// own scope (BuildRequest.lockMembers): the one edited, those that use it, and every member of
	// its pack where the lock was whole.
	Relock []string `json:"relock,omitempty"`
	// Undo (jkd → client) names what the edited files held: the lock job after the edit is given it
	// (BuildRequest.undo) and puts them back unless it succeeds. Empty when nothing was written.
	Undo        string       `json:"undo,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

// MemberDeclared is what an edit of several members changed in one's manifest.
type MemberDeclared struct {
	Member   string   `json:"member"`
	Declared []string `json:"declared,omitempty"`
}

// FileEdit is the whole new text of a file.
type FileEdit struct {
	File string `json:"file"`
	Text string `json:"text"`
}
