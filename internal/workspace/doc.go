// Package workspace reads jk.toml, finds workspaces and their members, merges configuration
// layers, and reads and writes jk-lock.toml. It knows no language: which pack ids exist, what
// their tables' version key requests and which native files mark their members come from the
// packs' descriptors at run time, as a Claims set. docs/manifest.md is the format.
//
// # Manifest
//
// The top level holds what every language has; each pack owns exactly one table, named for it
// ([java], [go]), and the subtrees of that name under the core tables that take them
// ([workspace.java], [profiles.ci.java]). ParseManifest splits a jk.toml into what the core reads
// and what it hands on.
//
// The core reads:
//
//	name, version, description   identity; a member without version takes the root's
//	pack = "<id>"                the member's primary pack, when several could claim it
//	[workspace]                  members (paths and globs) and exclude (.gitignore-style);
//	                             modules is refused ("write members"); [workspace.<pack>] is the pack's
//	[workspaces]                 a group root: members, exclude = [{ path, reason }], and
//	                             [profiles.<name>.workspaces] include; nothing else in the file
//	[env]                        require, optional, vars, inherit, scope
//	[config]                     the configuration layer (see LoadConfig)
//	[profiles.<name>]            inherits and env; [profiles.<name>.<pack>] is the pack's
//	[uses]                       <member> = "<output kind>": this member consumes that member's
//	                             output as a typed artifact (assets, openapi, wasm, …)
//	[<pack>] version             the member's toolchain request, of the kind the pack's descriptor
//	                             names (ManifestUse.Toolchain); { workspace = true } or no version
//	                             inherits the root's. The scalar java = 25 is refused with what to
//	                             write. A member that writes none inherits the root's request for
//	                             its packs.
//
// Lanes are core tables kept whole as Table values for the subsystem that runs them: [format],
// [guards], [release], [test], [publish], [graph], [run], [dev], [audit], and the extra lanes
// NewClaims names. Three are split tables whose keys the core checks: [test] (suites, tags,
// tiers, selection, the test processes' environment; [test.suites.<name>] tags, exclude-tags, env,
// timeout, explicit), [publish] (sign, key-file, sbom, provenance, skip) and [format] (style,
// enforce, ratchet-from, exclude); a key outside its half is refused with the pack halves it may
// go in ([java.test], …). A pack's table and its subtrees are opaque Tables of that pack,
// preserved exactly as JSON-able values with the position of every key, and handed to it in
// member/read (Workspace.MemberRead) together with the [test] and [publish] lanes. Any other name
// is an error naming the nearest valid spelling, or the pack table it belongs under when it is one
// of the keys a descriptor lists for suggestions. Every error is an *Error, file:line:col: message.
//
// # Members and packs
//
// A member is a directory with a jk.toml or with a native file a pack marks as its own (role truth
// or marker): a directory holding only go.mod is a Go member with no jk.toml at all. Without a
// [workspace] table the root is the one member ("."). With one, members are the listed entries:
// a literal path, or a glob whose segments may use *, ?, [...] and ** (any depth). A wildcard never
// enters or selects a hidden directory, a nested checkout (a directory with a .git entry), or a
// DefaultPrune name (target, node_modules, build, out, dist); exclude drops glob matches. Literal
// entries keep their order, a glob's matches are sorted, and a member named twice counts once.
// The root is a member only when it lists "." (a wildcard never selects it). Member ids are protocol.Member: the path from the
// root with "/", "." for the root.
//
// Several packs may have a part in one member (a Node build inside a JVM module, a Go module with
// a package.json for tooling). The primary pack, which plans the member, is decided level by level,
// and the first level with a candidate decides:
//
//  1. pack = "<id>" in the member's jk.toml;
//  2. the packs whose table (or a subtree of it) the member's own jk.toml writes;
//  3. the packs whose truth file is in the directory (go.mod, *.csproj);
//  4. the packs whose marker file is in the directory, or with no jk.toml, whose build file is;
//     where only build files of several packs are there, the one pack whose wrapper (role
//     wrapper) is in the directory, the others taking no part in the member, and with every
//     pack's wrapper or none an error naming the files and how to choose;
//  5. for a member with a jk.toml, the workspace root's primary pack, when the root's own jk.toml
//     writes exactly one pack's table (a root with [java] and [go] names no default).
//
// Two candidates at the deciding level are an error asking for pack = "<id>". Every other pack
// with a table, truth or marker file in the member is secondary: Member.Packs lists the primary
// first, then the rest by id, and each pack reads its own tables. A pack's lock and import files
// never make a member its own. A member no pack claims has Primary "".
//
// # Discovery
//
// Open climbs from a directory to the filesystem root, stopping below any JK_CEILING_DIRECTORIES
// entry. The nearest jk.toml with a [workspace] table is the workspace root; the member holding the
// start directory is the deepest member whose directory contains it. A project (jk.toml or native
// marker) below the workspace root that the root does not list stands alone. Without a workspace
// root the nearest project is a standalone workspace of one member. The nearest group root above
// decides the group: it is the group only when it lists the workspace.
//
// Dependencies between members come from [uses] and, once packs have read their members, from
// member/read's dependsOn (Workspace.GraphWith). A loop is a *CycleError: "dependency cycle: a → b
// → a". Member selectors (-m) follow SelectFrom.
//
// # Lock
//
// jk-lock.toml holds [inputs] (a digest per pack, and "core" for toolchain requests, of what each
// part was produced from), [[toolchain]] pins keyed by kind (with [[toolchain.download]] rows per
// platform), and [pack.<id>] sections that jkd stores and writes back without reading. The
// encoding is deterministic and sorted, one table per row (a pack section's JSON objects become
// TOML tables, and a string holding several lines, such as the Java pack's rendered per-member
// lock, a multi-line literal string), so branches merge line by line;
// WriteLock replaces the file atomically. Lock.Stale names the parts whose inputs moved.
//
// # Fingerprint
//
// Workspace.Fingerprint stamps every manifest read or looked for, every truth and lock file, the
// lock, and every directory listed. Changed costs one stat per entry, so the daemon can keep a
// parsed workspace and reload it only when its shape changed.
package workspace
