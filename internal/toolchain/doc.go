// Package toolchain is jkd's one toolchain service for every language: discover what is
// installed, choose what a member builds with, download, verify and install what is missing, pin
// the choice in the lock, and say what environment a toolchain contributes. Step tools (a code
// generator, a package manager) use the same store and installer.
//
// Nothing here names a language. What a kind of toolchain is (where its installs live, how to
// read its version, what it puts on PATH, where its builds are downloaded) arrives as data: a
// Descriptor, which is the protocol's ToolchainKindDecl from the pack/describe answer of the pack
// that owns the kind (FromProtocol converts and validates it), and a Catalog of builds inline or
// at an index URL the descriptor names. The lock's Pin is the protocol's ToolchainPin. A
// toolchain is identified by the token toolchain:<kind>:<identity>.
//
// # Discovery and the asker's environment
//
// Discover looks where the descriptor says, in jkd's own environment. DiscoverFor (and a
// Request's Hints) also reads the descriptor's home variables from the asker's environment, the
// client's that submitted a job: jkd runs in a minimal environment, and a home only the client's
// shell names would otherwise never be found. Only those variables are read from the hints.
//
// # Requests, soft by default
//
// A Requirement is what a member asks for: "25", "temurin-25", "1.27.3", ">=22 <25", "lts",
// "=temurin-25.0.4.1". A request is soft unless it starts with "=" or the caller opts in
// (Request.Exact): any installed toolchain that satisfies its level (the descriptor's LevelRule:
// the first N version numbers, as a floor or as the same line) may serve, ranked pin first, then
// vendor and line as written, then the nearest level, then the newest. Comparators always bind.
// Select never downloads while an install satisfies the request; when none does, it chooses a
// catalog entry, taking a named vendor and line literally.
//
// # Store layout
//
//	<root>/                                   0700; root is <jk home>/toolchains
//	<root>/<kind>/<identity>/                 one install: the unpacked tree (stripped)
//	<root>/<kind>/<identity>/.jk-toolchain.json   completion marker, written before the rename
//	<root>/<kind>/<identity>.used             last use (mtime), refreshed at most hourly
//	<root>/<kind>/<identity>.accepted.sha256  digest of an install accepted without a checksum
//	<root>/.locks/<kind>/<identity>.lock      cross-process install lock (flock / LockFileEx)
//	<root>/.downloads/<sha256>.part[.meta]    resumable partial download and its validator
//	<root>/.stage/<kind>-<identity>-<rand>/   unpack area, renamed into place when complete
//	<root>/.trash/                            removals in progress
//	<root>/.state/catalog-<kind>.json         cached catalog index (ETag, fetch time)
//	<root>/.state/discover-<kind>.json        cached inspections of discovered homes
//
// An install is complete exactly when its directory holds a marker: the tree is unpacked into a
// stage, the marker written into it, and the stage renamed over the install name. Two processes
// installing the same identity serialise on its lock; the second finds the first's install. A
// download is verified against its sha256 (from the entry, or a checksum file whose Ed25519
// signature can be checked) before anything is unpacked, and resumed with Range / If-Range after
// an interruption, in the same call or a later one. Archives (tar.gz, tar, zip, a bare file;
// tar.xz through a registered Decoder) are unpacked refusing anything that could land outside the
// tree: see extract.
//
// # Differences from the Java implementation
//
//   - One store and one installer for every kind; JDK, Node and build-tool stacks were separate.
//   - The lock pin is a generic entry keyed by kind with per-platform digests, not typed slots.
//   - The JetBrains JDK feed, nodejs.org's index and similar upstream formats are not read here:
//     a pack translates its upstream into the catalog format.
//   - IntelliJ's shared ~/.jdks root, ownership markers inside shared roots, the stable pointer
//     names and the per-tool uninstall delegation (sdkman, mise, ...) are not carried: discovered
//     installs are read-only to this package, and only the store's own trees are ever removed.
//   - Owner-only on Windows is not an ACL here; directories get the default ACL. Unverified on
//     Windows and macOS hardware; vetted only.
package toolchain
