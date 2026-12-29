package protocol

import (
	"encoding/json"
	"strconv"
)

// ---- descriptor and lifecycle ----

// ContractVersion is the version of the pack and worker contracts this package defines,
// "pack/<n>". jkd sends it in pack/describe and worker/hello; a host or worker answers the one it
// speaks, and jkd refuses one that answers another, or none. Before 1.0 jkd and the packs it ships
// change together: a change that is not an added optional field, method or event type moves n.
const ContractVersion = "pack/4"

// DescribeParams: pack/describe (jkd → pack), first on the pipe.
type DescribeParams struct {
	// Contract is the contract version jkd speaks (ContractVersion).
	Contract          string   `json:"contract,omitempty"`
	JkdVersion        string   `json:"jkdVersion"`
	MemoryBudgetBytes int64    `json:"memoryBudgetBytes"`
	Offline           bool     `json:"offline"`
	Platform          Platform `json:"platform"`
	// Cache is what jkd offers the pack of its caches (absent when it keeps none).
	Cache *PackCache `json:"cache,omitempty"`
	// Fetch says jkd answers fetch/get on this connection (it needs Cache): a pack resolving
	// against a registry asks jkd for what it reads instead of reaching the network itself.
	Fetch bool `json:"fetch,omitempty"`
}

// PackCache is the same for every pack, hosted in jkd or not: a directory of the pack's own, and
// jkd's content-addressed store for a helper that stores blobs in it (a build tool's remote-cache
// hook, such as the go command's GOCACHEPROG).
type PackCache struct {
	// Dir is the pack's own persistent directory (<home>/cache/packs/<pack>), created; the pack
	// keeps what it likes there, and may find it emptied between runs.
	Dir string `json:"dir"`
	// CAS is the root of jkd's content-addressed store: blobs by digest, written through a
	// temporary file and a rename (internal/cas). A helper may add blobs; it never removes one.
	CAS string `json:"cas,omitempty"`
}

// Depths a pack works at. Depth decides what a pack's actions may do (ValidateActions):
//
//   - own: jkd lays everything out; outputs live under jkd's output directory only (base "out").
//   - intercept: the native tool stays the truth and jkd hooks its cache and steps; outputs may
//     also lie in the source tree (base "member" or "workspace").
//   - delegate: the ecosystem tool does the work in the tree it insists on (an installer's
//     node_modules); as intercept, and the usual store of such a tree is "digest" or "packed".
//   - observe: jkd only runs the tool and records results; every output other than a report is
//     store "digest" (never stored or restored by jkd).
const (
	DepthOwn       = "own"
	DepthIntercept = "intercept"
	DepthDelegate  = "delegate"
	DepthObserve   = "observe"
)

// Descriptor says what a pack reads, recognises, provides and can be asked.
type Descriptor struct {
	// Contract is the contract version the host speaks (ContractVersion).
	Contract    string              `json:"contract"`
	Pack        string              `json:"pack"`
	Version     string              `json:"version"`
	Depth       string              `json:"depth"`
	Manifest    ManifestUse         `json:"manifest"`
	NativeFiles []NativeFile        `json:"nativeFiles,omitempty"`
	Toolchains  []ToolchainKindDecl `json:"toolchains,omitempty"`
	Resolution  string              `json:"resolution"` // own, lock-adapter, none
	// PlanEnv names the variables of the job's environment plan/actions receives
	// (PlanParams.Env): exact names, NAME* for a prefix in any letter case (tools that read settings
	// by a prefix take them so), "*" for all. On Windows a name too is matched in any letter case, and
	// the pack gets the variable under the name it asked for. A pack whose planning runs
	// a tool that reads the environment (the go command's go list) declares what it reads, so the
	// plan describes the build the job's processes will run. Nothing by default.
	PlanEnv []string `json:"planEnv,omitempty"`
	// PlanCache lets jkd reuse the pack's planning answers without its host while their inputs are
	// unchanged (PlanCacheDecl); nil: nothing is reused.
	PlanCache *PlanCacheDecl `json:"planCache,omitempty"`
	StepKinds []StepKindDecl `json:"stepKinds,omitempty"`
	Workers   []WorkerLaunch `json:"workers,omitempty"`
	Methods   []string       `json:"methods,omitempty"`
	Graph     *GraphSupport  `json:"graph,omitempty"`
	// VerbAliases are the pack's own names for the client's verbs (the Java pack's javadoc for
	// docs): jk reads them from the describe file and runs the verb they name.
	VerbAliases []VerbAlias `json:"verbAliases,omitempty"`
	// Programs are names the pack runs as a program with the user's arguments and terminal:
	// `jk <name> …` resolves <name> through tool/resolve and runs it (the Java pack's mvn).
	Programs []string `json:"programs,omitempty"`
}

// VerbAlias is one of a pack's names for a client verb.
type VerbAlias struct {
	Name string `json:"name"`
	Verb string `json:"verb"`
}

// PlanCacheDecl lets jkd reuse a pack's member/read, deps/resolve (when it moved nothing: frozen
// mode, or a lock-mode answer equal to the lock it was given) and plan/actions answers without its host while every input is unchanged: the request itself, the
// pack's identity (descriptor, version, the files of its directory), the bound toolchains, the
// plan environment (planEnv), the files and trees named here, and the reads each answer reports
// (PlanReads). A pack that declares it promises those are all its answers depend on, and that
// test/collect answers from the report bytes alone.
type PlanCacheDecl struct {
	// Files are files whose content the answers depend on (a manifest, a lock); one that does not
	// exist is stamped as absent.
	Files []PlanPath `json:"files,omitempty"`
	// Trees are directories whose listing the answers depend on: a file or directory added or
	// removed anywhere below one makes the answers stale; an edit to a file's content does not.
	Trees []PlanPath `json:"trees,omitempty"`
	// StampTrees are trees whose files' content the answers depend on too, files their writers
	// only ever replace by renaming a new one over them (git's refs): a directory whose stamp moved
	// makes the answers stale even when its entries are the same, which a tree's is not.
	StampTrees []PlanPath `json:"stampTrees,omitempty"`
	// Dirs are directories whose own entries and the content of each file among them the answers
	// depend on, not the directories below (a directory of hook scripts the plan lists and reads):
	// a file added, removed or edited there makes the answers stale. One that does not exist is
	// stamped as absent, so its absence costs one stat to check.
	Dirs []PlanPath `json:"dirs,omitempty"`
	// An answer holding an action input given by digest (content the plan read) is reused only
	// when it reports its reads.
	//
	// UncachedKinds are step kinds whose key material depends on what the pack cannot name (state
	// a previous run left): a plan/actions answer holding one is never reused.
	UncachedKinds []string `json:"uncachedKinds,omitempty"`
}

// PlanPath is a path a PlanCacheDecl names.
type PlanPath struct {
	// Path is relative, with '/'.
	Path string `json:"path"`
	// Base is what Path is relative to: PlanBaseMember (each planned member's directory, the
	// default), PlanBaseWorkspace (the workspace root) or PlanBaseHome (the jk home the host runs
	// with, JK_HOME).
	Base string `json:"base,omitempty"`
}

// PlanPath bases.
const (
	PlanBaseMember    = "member"
	PlanBaseWorkspace = "workspace"
	PlanBaseHome      = "home"
)

// PlanReads is what a planning answer read besides its request and the descriptor's planCache
// inputs, for jkd's plan cache.
type PlanReads struct {
	// Files are absolute paths of files read; one that does not exist is stamped as absent.
	Files []string `json:"files,omitempty"`
	// Digests are the content a file of Files held when the answer read it, by path
	// ("sha256:<hex>"), when the pack knows it: such a file is judged by that content, not by when
	// it was written, so an answer that read a file another request wrote moments before is kept
	// while the file still holds what it read.
	Digests map[string]string `json:"digests,omitempty"`
	// Trees are absolute directories whose listing the answer depends on, with every directory
	// below them.
	Trees []string `json:"trees,omitempty"`
	// Listings are absolute directories whose own entries (names, not their contents nor the
	// directories below) the answer depends on: the directory a file it read sits in, a PATH
	// directory a program was looked up in. One that does not exist is stamped as absent.
	Listings []string `json:"listings,omitempty"`
	// Holders are directories searched for those of their own directories that hold a directory of
	// one name: the answer depends on which do, and on nothing else that comes and goes there.
	Holders []PlanHolders `json:"holders,omitempty"`
	// Dirs are absolute directories whose own entries and the content of each file among them the
	// answer depends on (PlanCacheDecl.Dirs). One that does not exist is stamped as absent.
	Dirs []string `json:"dirs,omitempty"`
	// Uncacheable says why the answer must not be reused (it read the network, the clock, a file
	// it cannot name); empty when it may be.
	Uncacheable string `json:"uncacheable,omitempty"`
}

// PlanHolders is a search for the directories directly in Dir, links to one among them, that hold a
// directory named Entry: any directory beside a project's sources that holds a "src", say. The
// pack searches before it decides anything from what is there and jkd searches again after the
// answer, which is kept only when both found the same. A name outside ASCII is left out of Held, as
// a pack may not be able to spell it; jkd sees such a directory come and go all the same.
type PlanHolders struct {
	Dir   string   `json:"dir"`            // absolute; one that does not exist holds none
	Entry string   `json:"entry"`          // one name
	Held  []string `json:"held,omitempty"` // the ASCII names of the directories that held it, in any order
}

// ManifestUse says what the core reads of the pack's jk.toml table. A pack owns exactly one
// top-level table, named for the pack ([java], [go]), and the subtrees of that name under the core
// tables that take them ([workspace.java], [profiles.ci.java]); jkd hands them over in member/read
// and the pack judges their contents. A member is the pack's when its jk.toml writes the pack's
// table, when it holds a native file of role truth or marker, or when it says pack = "<id>".
type ManifestUse struct {
	// Toolchain is the toolchain kind [<pack>] version requests ("jdk"); "" when the pack's table
	// holds no toolchain request. A member that writes none inherits the workspace root's.
	Toolchain string `json:"toolchain,omitempty"`
	// Keys are the keys of the pack's table, for suggestions only: a top-level name that is one of
	// them is refused with "did you mean [<pack>.<name>]?". They claim nothing.
	Keys []string `json:"keys,omitempty"`
}

// NativeFile is a native file a pack recognises.
type NativeFile struct {
	Pattern string `json:"pattern"`
	Role    string `json:"role"` // truth, lock, import, marker, build, wrapper, workspace
	// Contains, for role workspace, is text the file must hold to be one: a package.json is a
	// workspace file only when it names "workspaces". jkd reads the file for it before asking the
	// pack (workspace/members), whose answer decides; a file without it plays no workspace role.
	Contains string `json:"contains,omitempty"`
}

// ToolchainKindDecl is a toolchain kind a pack provides, described completely as data: how a
// soft request is met, how installs are named, found, identified and activated, and where builds
// are downloaded. jkd's one toolchain service runs the kind from this alone; toolchain/discover,
// toolchain/inspect and toolchain/select are optional refinements.
//
// Paths relative to a home use '/' and may contain "{exe}" (".exe" on Windows, nothing
// elsewhere). Directory patterns may start with "~" and contain $VAR / ${VAR}.
type ToolchainKindDecl struct {
	Kind     string `json:"kind"`
	Label    string `json:"label,omitempty"`
	Download bool   `json:"download,omitempty"`
	// Level says how a soft request for a version line is met by other lines.
	Level ToolchainLevel `json:"level,omitzero"`
	// Identity is the template of an install's identity: {vendor}, {version}, {os}, {arch}.
	// Default "{vendor}-{version}", or "{version}" when the install has no vendor.
	Identity string `json:"identity,omitempty"`
	// Channels are request words that name a channel of the catalog ("lts"), not a vendor.
	Channels []string            `json:"channels,omitempty"`
	Vendors  ToolchainVendors    `json:"vendors,omitzero"`
	Discover ToolchainDiscovery  `json:"discover,omitzero"`
	Inspect  ToolchainInspection `json:"inspect,omitzero"`
	Activate ToolchainActivation `json:"activate,omitzero"`
	Catalog  ToolchainCatalog    `json:"catalog,omitzero"`
}

// ToolchainLevel says how a soft request for a version line is satisfied by other lines.
type ToolchainLevel struct {
	// Components is how many leading numbers name a level (1 for "25" of 25.0.4.1, 2 for "1.27"
	// of 1.27.3). Default 1.
	Components int `json:"components,omitempty"`
	// Compat is "floor" (any level at or above the requested one may serve; the default) or
	// "same" (only the requested level).
	Compat string `json:"compat,omitempty"`
}

// ToolchainVendors normalises and ranks vendor names.
type ToolchainVendors struct {
	// Aliases maps a reported spelling, matched case-insensitively, to the vendor id.
	Aliases map[string]string `json:"aliases,omitempty"`
	// Preferred ranks vendors when a request names none: earlier first.
	Preferred []string `json:"preferred,omitempty"`
}

// ToolchainDiscovery says where installs of a kind may already be on a machine.
type ToolchainDiscovery struct {
	// Env lists variables whose value is a home.
	Env []string `json:"env,omitempty"`
	// Dirs are glob patterns of homes ("~/.jdks/*", "/usr/local/go").
	Dirs []string `json:"dirs,omitempty"`
	// OnPath lists executables whose location on PATH identifies a home.
	OnPath []PathProbe `json:"onPath,omitempty"`
	// HomeSubdirs are tried below a candidate that is not itself a home ("Contents/Home").
	HomeSubdirs []string `json:"homeSubdirs,omitempty"`
}

// PathProbe is an executable on PATH and how far its home is above it.
type PathProbe struct {
	Name string `json:"name"`
	// Up is how many levels above the directory holding the resolved executable the home is:
	// 1 for <home>/bin/x, 0 for <home>/x.
	Up int `json:"up"`
}

// ToolchainInspection says how to tell that a directory is a home and what it holds. The version
// file is read when declared; the probe runs only when no version file answered.
type ToolchainInspection struct {
	// Markers must all exist below the home.
	Markers     []string              `json:"markers,omitempty"`
	VersionFile *ToolchainVersionFile `json:"versionFile,omitempty"`
	Probe       *ToolchainProbe       `json:"probe,omitempty"`
	// Features are pack-defined abilities, each present when its marker is.
	Features []ToolchainFeature `json:"features,omitempty"`
}

// ToolchainVersionFile is a file below the home holding the version (and vendor): found by
// regular expression (first capture group, multi-line mode) or, with JSON, by dotted paths.
type ToolchainVersionFile struct {
	Path    string     `json:"path"`
	Version string     `json:"version,omitempty"`
	Vendor  string     `json:"vendor,omitempty"`
	JSON    *JSONPaths `json:"json,omitempty"`
}

// JSONPaths are dotted paths into a JSON document ("runtime.version").
type JSONPaths struct {
	Version string `json:"version,omitempty"`
	Vendor  string `json:"vendor,omitempty"`
}

// ToolchainProbe is a command run from inside a home, its output searched for the version as a
// version file's text is. Its first argument is a path below the home.
type ToolchainProbe struct {
	Argv []string `json:"argv"`
	// Stream is "stdout", "stderr" or "combined" (default).
	Stream    string            `json:"stream,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	TimeoutMs int64             `json:"timeoutMs,omitempty"`
	Version   string            `json:"version,omitempty"`
	Vendor    string            `json:"vendor,omitempty"`
	JSON      *JSONPaths        `json:"json,omitempty"`
}

// ToolchainFeature is a pack-defined ability of an install, present when its marker exists.
// Activate, when set, is merged into the environment of an install that has the feature; when
// Supplement is also true and a selected install of the kind lacks the feature, shell activation
// applies Activate from the best installed toolchain of the same kind that has it.
type ToolchainFeature struct {
	Name       string               `json:"name"`
	Marker     string               `json:"marker"`
	Activate   *ToolchainActivation `json:"activate,omitempty"`
	Supplement bool                 `json:"supplement,omitempty"`
	// Vendors maps a vendor id an install reports to the vendor's that makes the builds with this
	// feature, where the two report the same name.
	Vendors map[string]string `json:"vendors,omitempty"`
	// Table is the dotted path, below the pack's own table, of the table in which a project says
	// which install supplies the feature: {vendor, version, required}. With required, activation
	// supplements from an install it binds alone; without, that install comes first.
	Table string `json:"table,omitempty"`
}

// ToolchainActivation is what a toolchain contributes to an environment: PATH entries (relative
// to the home) put in front, variables set ("{home}" is the home), variables removed.
type ToolchainActivation struct {
	Path  []string          `json:"path,omitempty"`
	Env   map[string]string `json:"env,omitempty"`
	Unset []string          `json:"unset,omitempty"`
}

// ToolchainCatalog says where builds of the kind can be downloaded: entries inline, an index URL
// serving {"kind", "entries"}, the pack itself (toolchain/catalog, for an upstream feed the pack
// translates into this format), or several of these (inline entries first, then the URL's, then
// the pack's).
type ToolchainCatalog struct {
	URL     string                  `json:"url,omitempty"`
	TTLMs   int64                   `json:"ttlMs,omitempty"`
	Entries []ToolchainCatalogEntry `json:"entries,omitempty"`
	// FromPack says the pack serves the index through toolchain/catalog. jkd asks it at most once
	// per TTL and keeps the answer on disk, as it does an index URL's.
	FromPack bool `json:"fromPack,omitempty"`
}

// ToolchainCatalogEntry is one downloadable build of a kind for one platform.
type ToolchainCatalogEntry struct {
	Identity string   `json:"identity,omitempty"` // default: the kind's identity template
	Vendor   string   `json:"vendor,omitempty"`
	Version  string   `json:"version"`
	Channels []string `json:"channels,omitempty"`
	Platform Platform `json:"platform"`
	Features []string `json:"features,omitempty"`
	// Named marks a build offered only to a request that names its vendor (its licence is the
	// user's to accept): nothing that leaves the vendor open downloads it.
	Named bool   `json:"named,omitempty"`
	URL   string `json:"url"`
	// Realm names the login URL's download needs (a mirror's id), as PackageFile.realm does: jkd looks
	// it up in its own store, then asks the pack (creds/lookup), and sends it to URL's origin only,
	// never to ChecksumURL's or a redirect's.
	Realm string `json:"realm,omitempty"`
	// SHA256 is the archive's digest (lower-case hex). When empty, ChecksumURL names a file that
	// holds it (a bare digest, or sha256sum lines).
	SHA256          string     `json:"sha256,omitempty"`
	ChecksumURL     string     `json:"checksumUrl,omitempty"`
	Signature       *Signature `json:"signature,omitempty"`
	SizeBytes       int64      `json:"sizeBytes,omitempty"`
	Archive         string     `json:"archive"` // tar.gz, tar.xz, tar, zip, none
	StripComponents int        `json:"stripComponents,omitempty"`
	HomeSubdir      string     `json:"homeSubdir,omitempty"`
	// FileName names the installed file of an archive "none" (default: the URL's last segment).
	FileName string `json:"fileName,omitempty"`
}

// Signature is an Ed25519 signature over the bytes of a checksum file.
type Signature struct {
	Alg       string `json:"alg"`       // ed25519
	URL       string `json:"url"`       // the signature, raw 64 bytes or base64
	PublicKey string `json:"publicKey"` // base64
}

// ToolchainPin is one toolchain of a lock. The identity is what builds; the per-platform digests
// let another machine verify its own download of the same identity; Request and Exact record what
// was asked.
type ToolchainPin struct {
	Kind     string `json:"kind"`
	Identity string `json:"identity"`
	Vendor   string `json:"vendor,omitempty"`
	Version  string `json:"version"`
	Request  string `json:"request,omitempty"`
	// Exact pins bind: the identity, and nothing else, builds. A soft pin is a preference.
	Exact bool `json:"exact,omitempty"`
	// SHA256 maps a platform key (os-arch[-variant][-libc]) to the archive's lower-case hex digest.
	SHA256 map[string]string `json:"sha256,omitempty"`
}

// StepKindDecl is a step kind a pack's plans use.
type StepKindDecl struct {
	Kind  string `json:"kind"`
	Label string `json:"label,omitempty"`
	// Stage groups the kind (resolve, compile, check, test, package; open vocabulary). A kind of
	// stage "check" checks code without building it: a run names those that passed by Label
	// (JobOutcome.Checks).
	Stage string `json:"stage,omitempty"`
	// Early says actions of this kind may run while the resolve that feeds them still runs:
	// planned from a member's early resolution (ResolveParams.Early, PlanParams.Early) and keyed
	// as the final plan keys them. jkd asks a pack for early resolutions only when it declares
	// such a kind, and runs early only actions of such kinds.
	Early bool `json:"early,omitempty"`
	// Verbs are the verbs whose plans may hold actions of this kind; none: any verb's. jkd reads
	// it to skip work no action of the plan would use: it asks for early resolutions only for a
	// verb some early kind names (jk format and audit, say, compile nothing). A verb left out
	// that does plan the kind loses that speed only.
	Verbs []string `json:"verbs,omitempty"`
	// CheckDefault says the check verb plans actions of this kind (of stage check) for every
	// member of the pack unless its configuration turns them off: a refactoring's proof whose
	// build did not run one says so (a kind a project may not plan at all, a script it may lack,
	// is not declared so).
	CheckDefault bool `json:"checkDefault,omitempty"`
	// CheckKey is the key of the pack's own table that, set false, keeps a CheckDefault kind out
	// of a member's check ([go] vet = false); "" for none.
	CheckKey string `json:"checkKey,omitempty"`
}

// GraphSupport says which graph tiers a pack extracts.
type GraphSupport struct {
	Syntactic bool     `json:"syntactic,omitempty"`
	Exact     bool     `json:"exact,omitempty"`
	Languages []string `json:"languages,omitempty"`
	// Suffixes are the file name endings (".x") of the sources the pack's builds compile and its
	// exact tier reads; none: any file of the members it builds. A file is read by the exact pass
	// of the nearest member holding it that has a pack taking its name (a file of another
	// language inside a member, as a server's embed of the UI it serves, goes to the member
	// around it that builds that language), and a code file no member holding it takes, each of
	// their packs saying what it takes, is one no build compiles.
	Suffixes []string `json:"suffixes,omitempty"`
	// SkipDirs are directory names that hold no sources of the members this pack builds
	// (vendored dependencies, say): the graph does not walk them there. The core skips no
	// directory by name besides hidden ones and its own output directory.
	SkipDirs []string `json:"skipDirs,omitempty"`
	// AsideDirs are directory names the pack's builds pass over but for the sources something
	// they compile imports (the go command's testdata). The graph does not walk them either: the
	// exact tier covers, unasked, the files there that a build compiles (ExtractParams.Files),
	// and answers name the others where they write the name asked about.
	AsideDirs []string `json:"asideDirs,omitempty"`
	// Installed are files that say which tools the exact pass reads a member with, where the graph
	// does not walk: paths relative to the member's directory or one above it, up to the
	// workspace's root (the nearest there is counts). When the content of one changes, as a package
	// manager installs another version, jkd reads the member's exact facts again.
	Installed []string `json:"installed,omitempty"`
	// Env names the variables of the asker's environment graph/extract receives
	// (ExtractParams.Env), in PlanEnv's patterns; none: the pass is handed no environment, for
	// facts no asker's environment changes. They are the identity of the pack's exact facts (a
	// pass under other values replaces them), so a pack names what changes its answer, not
	// everything its tool might read.
	Env []string `json:"env,omitempty"`
	// EnvIdentity says the pack answers graph/extract with Identity set: the identity of the exact
	// facts a pass under the call's Env would read (ExtractResult.Identity). jkd then keys the
	// facts on that, not on the variables' values, so two environments the pack's tools resolve
	// alike (PATH or HOME differ, the settings found through them do not) share one set of facts.
	EnvIdentity bool `json:"envIdentity,omitempty"`
	// Refactor is what jkd's refactorings need to know of the language beyond its exact facts;
	// nil: the core renames by the facts alone (no companions, no file renames, any name).
	Refactor *RefactorRules `json:"refactor,omitempty"`
	// Unextracted are sources the pack compiles in its members that no syntactic tier of the graph
	// reads (a language its compiler joins in beside its own): the graph counts each such file as
	// unread unless a compile's report (ReportGraph) holds exact facts for its current content,
	// and an answer about a symbol of their schemes counts them, since they can use one.
	Unextracted *UnextractedSources `json:"unextracted,omitempty"`
	// Embedded says how code of the pack's language is known in a file of another format that no
	// tier of the graph reads for it (a page's script, a framework's component, a document that
	// imports what it shows): an answer about a symbol says where such code writes its name, and no
	// answer it could be missing from is complete.
	Embedded *EmbeddedSources `json:"embedded,omitempty"`
	// Worker says a worker pool of the pack answers its exact tier instead of its host: jkd sends
	// worker/extract to a worker of the pool (with Exact set; the host need
	// not serve graph/extract). The pool's warm state (a compiler's program) then serves the
	// graph and the builds alike.
	Worker *GraphWorker `json:"worker,omitempty"`
}

// GraphWorker is the pool that answers a pack's exact tier (GraphSupport.Worker). jkd runs the
// pass on a worker of the pool as it runs an execution: on the member's toolchain of the pool's
// kind (the one the member's last plan bound, else an install of the kind), under the pool's
// memory lease, scope and learning; a death of memory runs it again on twice the ceiling, any
// other death once on a fresh worker; a cancelled pass sends $/cancel.
type GraphWorker struct {
	Pool string `json:"pool"`
	// ReserveBytes and PerFileBytes are a pass's first reservation for a worker it starts while
	// nothing of the pool's memory is remembered: ReserveBytes plus PerFileBytes for each file
	// asked (as an action's cost.reserveBytes). Zero: the pool's defaultBytes.
	ReserveBytes int64 `json:"reserveBytes,omitempty"`
	PerFileBytes int64 `json:"perFileBytes,omitempty"`
}

// UnextractedSources are a pack's sources no syntactic graph tier reads (GraphSupport.Unextracted).
type UnextractedSources struct {
	// Suffixes are the file name endings of those sources (".x").
	Suffixes []string `json:"suffixes"`
	// Schemes are the symbol schemes whose symbols they can use (a symbol id's first field).
	Schemes []string `json:"schemes,omitempty"`
	// Roots are the member-relative directories (slash-separated) its compile reads them from: a
	// file counts only beneath one (a fixture of the same suffix under resources is not compiled).
	// Empty: anywhere in the member.
	Roots []string `json:"roots,omitempty"`
}

// EmbeddedSources says which files of other formats hold code of a pack's language
// (GraphSupport.Embedded).
type EmbeddedSources struct {
	// Words are literal texts, one of which is on the first line of whatever Pattern finds: most
	// files hold none, and are read no further.
	Words []string `json:"words"`
	// Pattern is an RE2 pattern found in the text of a file that holds such code (what imports, or
	// opens a script), within 1 KiB of the start of its line.
	Pattern string `json:"pattern"`
	// Except are the file name endings of other languages that import in the same words, whose
	// files hold none.
	Except []string `json:"except,omitempty"`
	// Schemes are the symbol schemes whose symbols it can use (a symbol id's first field).
	Schemes []string `json:"schemes"`
}

// RefactorRules are a language's rules for refactoring, as data: jkd plans every edit from the
// exact facts and these, with no round trip to the pack.
type RefactorRules struct {
	// Schemes are the symbol schemes the rules are for (a symbol id's first field).
	Schemes []string `json:"schemes"`
	// Identifier is the RE2 pattern a new name must match whole; empty takes any non-empty name
	// without spaces.
	Identifier string `json:"identifier,omitempty"`
	// Reserved are the words a new name may not be.
	Reserved []string `json:"reserved,omitempty"`
	// Companions are declarations renamed with another one (a field's accessors).
	Companions []RefactorCompanion `json:"companions,omitempty"`
	// FileNamedAfter are the declaration kinds whose outermost declaration names its file (the
	// base name before the extension): renaming such a declaration renames the file.
	FileNamedAfter []string `json:"fileNamedAfter,omitempty"`
	// Entry are name patterns (a * matches any run) of functions and methods a runtime or tool
	// calls by name, which a safe delete refuses although nothing in the workspace uses them.
	Entry []string `json:"entry,omitempty"`
	// InertAnnotations are the qualified names of annotations that make no declaration reachable
	// (an override check, a deprecation); any other annotation from outside the workspace on a
	// declaration makes a safe delete refuse it (a framework may call it).
	InertAnnotations []string `json:"inertAnnotations,omitempty"`
	// Comments are the prefixes of the comment lines above a declaration that belong to it (its
	// documentation): a safe delete removes them with it.
	Comments []string `json:"comments,omitempty"`
	// UsesSpellName says every use of a declaration that a rename must edit or could change the
	// meaning of spells its name in the source (a call, a reference, an override, an import): a
	// rename then compiles, to see every use and to check its edits, only the members whose files
	// spell the old or the new name, not the whole workspace.
	UsesSpellName bool `json:"usesSpellName,omitempty"`
	// Hyphenated says a use may spell a name in lower case, each capital after the first letter as a
	// hyphen and its small letter (a markup's sub-title for subTitle): a rename writes the new name
	// there in the same form.
	Hyphenated bool `json:"hyphenated,omitempty"`
	// Signatures says jkd changes the parameters of the language's functions and methods (the
	// signature refactoring): its syntactic tier reads their parameter and argument lists.
	Signatures bool `json:"signatures,omitempty"`
	// ImplicitInterfaces says a type implements an interface by its methods alone, naming none,
	// and may be checked against one only at run time (a type assertion, a library's reflection):
	// the facts do not show a method implements none, so a change of parameters threads no new
	// parameter through a method.
	ImplicitInterfaces bool `json:"implicitInterfaces,omitempty"`
	// LooseCalls are the file name endings (".x") of the language's sources whose calls no type
	// checker binds: a call made there through a value of no known type is not in the facts, so a
	// change of parameters threads no new parameter through a function declared in one.
	LooseCalls []string `json:"looseCalls,omitempty"`
	// Placeholders are the values a change of parameters passes for a new parameter of a type at
	// a call whose caller has no value of that type in scope: what the call did before, the
	// parameter not yet threaded through its caller.
	Placeholders []RefactorPlaceholder `json:"placeholders,omitempty"`
	// Moves says how the language spells what moving a member between types edits (the move
	// refactoring); absent, jkd moves none of its members.
	Moves *RefactorMoves `json:"moves,omitempty"`
	// FileMoves says what moving one of the language's source files means (a rename of a file:
	// address); absent, jkd moves none of its files.
	FileMoves *RefactorFileMoves `json:"fileMoves,omitempty"`
	// TypeMoves says a rename of a type to a qualified name in another namespace (another
	// package) moves the type there, and the pack's exact tier answers the change
	// (ExtractParams.MoveType); absent, jkd refuses such a rename.
	TypeMoves bool `json:"typeMoves,omitempty"`
	// Proves says the pack's exact tier proves a refactoring's change of one member's files once
	// written (ExtractParams.Prove): a change it proves is kept with no build of the member and no
	// tests, one it refutes is restored, and one it cannot tell is proven by the member's build.
	Proves bool `json:"proves,omitempty"`
	// Projects are the names of files that make their directory, below a member's, a project of
	// its own, which the member's build does not cover (Go's nested go.mod): a refactoring that
	// reaches such a project is proven there by the exact facts alone, and says where it is not.
	Projects []string `json:"projects,omitempty"`
	// StandIns is an RE2 pattern, over a file's path, a line break and its text, of the files that put
	// something in a module's place by its names (a test's mocks). In one that the exact tier did not
	// read, an old name that a rename left may be such a name: the answer says to look.
	StandIns string `json:"standIns,omitempty"`
	// Manifest says where a manifest (jk.toml) names the language's types: a rename, a move or a
	// delete of one takes such a place for a use. Absent: nowhere.
	Manifest *RefactorManifest `json:"manifest,omitempty"`
}

// RefactorManifest is where the strings of a manifest name a language's types, and how. A key is
// dotted, with * for any one part; an array's elements have the array's key.
type RefactorManifest struct {
	// Tables are the tables in whose strings, however deep, a type's qualified name is that type.
	Tables []string `json:"tables"`
	// Entry are the keys whose whole string is the name of a type run by its entry function
	// (RefactorRules.Entry): a name without a namespace is one there, and the key follows that
	// function to another type.
	Entry []string `json:"entry,omitempty"`
	// Simple are the keys whose strings name a type by its name alone too, after the last ":" when
	// they hold one.
	Simple []string `json:"simple,omitempty"`
	// Names are the ways a qualified name is written.
	Names []RefactorTypeName `json:"names"`
	// FileTypes are the types that hold what a source file declares outside any type.
	FileTypes []RefactorFileType `json:"fileTypes,omitempty"`
}

// RefactorTypeName is a way to write a type's qualified name: Namespace separates the parts of its
// namespace and the type, Nested a type and one declared in it.
type RefactorTypeName struct {
	Namespace string `json:"namespace"`
	Nested    string `json:"nested"`
}

// RefactorFileType names the type that holds the declarations outside any type of a file whose name
// ends in Suffix: Name, with {Name} for the file's name without the suffix, its first letter
// upper-cased and each character no name may have an underscore. A file may give the type another
// name, which a move of the file then keeps.
type RefactorFileType struct {
	Suffix string `json:"suffix"`
	Name   string `json:"name"`
}

// RefactorPlaceholder is the value a call passes for a new parameter of Type (written with its
// package's path for a qualifier: "context.Context") when its caller has none (Go's
// "context.TODO()").
type RefactorPlaceholder struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// RefactorFileMoves is what moving a language's source file means.
type RefactorFileMoves struct {
	// Edits: the pack's exact tier answers the edits a move needs (ExtractParams.Moves): the
	// specifiers that name the file in the files importing it, and the moved file's own.
	Edits bool `json:"edits,omitempty"`
	// Directories: a directory moves too, with everything under it (with Edits).
	Directories bool `json:"directories,omitempty"`
	// Names are the parts of a file's base name that give it meaning (a build constraint, a test
	// file): a move whose new name matches one of them other than the old name does is refused.
	Names []RefactorFileName `json:"names,omitempty"`
	// Namespace, where the language keeps one directory per namespace (a package), is the
	// separator of a namespace's name as the language writes it: a move whose destination is
	// such a name ("." for a.b.c, "/" for an import path a.b/c) moves the file into that
	// namespace's directory, keeping its name. The directory is read off the moved file's own
	// namespace (its declarations' symbols): its name's last parts are the directories its
	// directory ends with, so the parts before are a prefix every name of the member starts with,
	// and a name without it is refused. Empty: a destination is a path.
	Namespace string `json:"namespace,omitempty"`
}

// RefactorFileName is a part of a file's base name with a meaning: Pattern (RE2) finds it, What
// says what it means ("a test file").
type RefactorFileName struct {
	Pattern string `json:"pattern"`
	What    string `json:"what"`
}

// RefactorMoves is a language's spelling of qualified uses and imports, for moving members.
type RefactorMoves struct {
	// Separator joins a qualifier and a member's name in a use ("."); DocSeparator does in a
	// documentation link ("#"), when the language has another.
	Separator    string `json:"separator"`
	DocSeparator string `json:"docSeparator,omitempty"`
	// Static is the modifier word that makes a member belong to its type; only such members move.
	Static string `json:"static"`
	// Public is the modifier word of a member seen everywhere: a move writes it before Static on a
	// member that is public without it, as its old type implies (an interface's in Java).
	Public string `json:"public,omitempty"`
	// Import is the line importing a type, {name} its qualified name ("import {name};");
	// StaticImport the line importing a type's member ({name}: the type's qualified name, the
	// separator, the member's name).
	Import       string `json:"import"`
	StaticImport string `json:"staticImport,omitempty"`
	// Package is how the line naming a file's namespace starts ("package "): imports go after it
	// when a file has none.
	Package string `json:"package,omitempty"`
	// Implicit are the namespaces every file sees without an import.
	Implicit []string `json:"implicit,omitempty"`
}

// RefactorCompanion is a sibling declaration (the same parent) renamed with a declaration of kind
// Of: its name is Name with "{name}" standing for the declaration's name and "{Name}" for it with
// its first letter upper-cased.
type RefactorCompanion struct {
	Of   string `json:"of"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	// ParentSubkind, when set, limits the companion to parents of that subkind.
	ParentSubkind string `json:"parentSubkind,omitempty"`
	// Assigned makes the companion not a sibling but a parameter or local (Kind "parameter",
	// "variable") declared within the parent whose whole value is assigned to the declaration
	// (a constructor's or a setter's this.owner = owner): on one line, a write of the declaration,
	// then text this RE2 pattern matches whole (`\s*=\s*`), then a read of the local that ends the
	// expression (nothing, or ; , ) } after it). One whose new name is declared in its scope
	// already, or not so assigned, is left as it is and named in the answer.
	Assigned string `json:"assigned,omitempty"`
}

// PackEventParams: pack/event (pack → jkd), progress of the request that passed Token.
type PackEventParams struct {
	Token      string      `json:"token"`
	Type       string      `json:"type"` // progress, label, output, diagnostic, early (PackEventEarly)
	Done       *int64      `json:"done,omitempty"`
	Total      int64       `json:"total,omitempty"`
	Text       string      `json:"text,omitempty"`
	Diagnostic *Diagnostic `json:"diagnostic,omitempty"`
	// Member and Packages are an early event's (PackEventEarly): the member whose early
	// resolution is kept, and the packages it lists, fetched and verified.
	Member   string            `json:"member,omitempty"`
	Packages []ResolvedPackage `json:"packages,omitempty"`
}

// PackEventEarly is the pack/event type a deps/resolve asked for early resolutions
// (ResolveParams.Early) sends when one member's early resolution is kept: the packages the
// member's early actions read are decided, fetched and verified, while the rest of the resolve
// goes on. It is advisory: the resolve's answer stays the truth, and jkd may ignore it.
const PackEventEarly = "early"

// MethodWorkspaceHold is the notification that a workspace a host serves is held, or no longer.
const MethodWorkspaceHold = "workspace/hold"

// WorkspaceHoldParams: workspace/hold. Work that asks a host about a workspace more than once holds
// it from before its first request until it ends; holds of one workspace overlap, and each held is
// followed by one that is not. While a workspace has a hold the host keeps what it was told of it.
type WorkspaceHoldParams struct {
	Root string `json:"root"`
	Held bool   `json:"held"`
}

// PackShutdownParams: pack/shutdown.
type PackShutdownParams struct{}

// PackShutdownResult answers pack/shutdown.
type PackShutdownResult struct{}

// ---- toolchains ----

// DiscoverParams: toolchain/discover.
type DiscoverParams struct {
	Kind     string   `json:"kind"`
	Platform Platform `json:"platform"`
}

// DiscoverResult says where installs of a kind may be.
type DiscoverResult struct {
	Globs   []string `json:"globs,omitempty"`
	EnvVars []string `json:"envVars,omitempty"`
	OnPath  []string `json:"onPath,omitempty"`
}

// CatalogParams: toolchain/catalog (jkd → pack), for a kind whose catalog says fromPack.
type CatalogParams struct {
	Kind     string   `json:"kind"`
	Platform Platform `json:"platform"`
	// Token (jkd → pack) names the request in what the pack asks jkd while it answers.
	Token string `json:"token,omitempty"`
	// Proxies are the proxy variables of whoever asked (HTTPS_PROXY, NO_PROXY…, in both spellings),
	// which a pack that reads the network itself goes by. A value may hold a login: it is in no
	// message, log or answer.
	Proxies map[string]string `json:"proxies,omitempty"`
}

// CatalogResult is the kind's downloadable builds in jkd's catalog format: every platform the pack
// knows, or only the asked one. TTLMs, when set, overrides the descriptor's for this answer. Reads
// are the files, absolute paths, the answer was made from (the settings that name a mirror): jkd asks
// again once one of them changed, appeared or went, however fresh its copy.
type CatalogResult struct {
	Entries []ToolchainCatalogEntry `json:"entries,omitempty"`
	TTLMs   int64                   `json:"ttlMs,omitempty"`
	Reads   []string                `json:"reads,omitempty"`
}

// InspectParams: toolchain/inspect.
type InspectParams struct {
	Kind  string   `json:"kind"`
	Homes []string `json:"homes,omitempty"`
}

// InspectResult lists the homes that are installs.
type InspectResult struct {
	Installs []Install `json:"installs,omitempty"`
}

// Install is one identified toolchain install.
type Install struct {
	Home      string    `json:"home"`
	Toolchain string    `json:"toolchain"`
	Version   string    `json:"version"`
	Vendor    string    `json:"vendor,omitempty"`
	Platform  *Platform `json:"platform,omitempty"`
	Features  []string  `json:"features,omitempty"`
}

// SelectParams: toolchain/select.
type SelectParams struct {
	Kind      string        `json:"kind"`
	Request   string        `json:"request,omitempty"`
	Pin       *ToolchainPin `json:"pin,omitempty"`
	Installed []Install     `json:"installed,omitempty"`
	Platform  Platform      `json:"platform"`
	Offline   bool          `json:"offline"`
	// Proxies are the asker's, as CatalogParams.Proxies.
	Proxies map[string]string `json:"proxies,omitempty"`
}

// SelectResult is the pin: an install that satisfies it, or a download.
type SelectResult struct {
	Toolchain string    `json:"toolchain"`
	Home      string    `json:"home,omitempty"`
	Download  *Download `json:"download,omitempty"`
	// Exact says the pin binds: only this identity builds.
	Exact bool `json:"exact,omitempty"`
}

// Download is a toolchain archive jkd fetches and verifies: against Digest, or against the digest
// the file at ChecksumURL lists (whose Signature, when given, is checked first).
type Download struct {
	URL             string     `json:"url"`
	Digest          string     `json:"digest,omitempty"`
	ChecksumURL     string     `json:"checksumUrl,omitempty"`
	Signature       *Signature `json:"signature,omitempty"`
	SizeBytes       int64      `json:"sizeBytes,omitempty"`
	Archive         string     `json:"archive"` // tar.gz, tar.xz, tar, zip, none
	StripComponents int        `json:"stripComponents,omitempty"`
	HomeSubdir      string     `json:"homeSubdir,omitempty"`
	// Platform is what the archive runs on; default the select's platform.
	Platform *Platform `json:"platform,omitempty"`
	// FileName names the installed file of an archive "none" (default: the URL's last segment).
	FileName string `json:"fileName,omitempty"`
}

// ---- members and dependencies ----

// MemberReadParams: member/read.
type MemberReadParams struct {
	// Root is the root directory of the workspace the request is about, absolute. One host serves
	// every workspace whose plan needs it (a host is the daemon's, not a workspace's), so what it
	// keeps about a workspace it keeps under this root.
	Root   string `json:"root"`
	Member string `json:"member"`
	Dir    string `json:"dir"`
	// Name, Version and Description are the member's core fields as jkd read them from its
	// jk.toml (the version inherited from the workspace root when the member writes none). The
	// core owns these keys, so they are never among Tables.
	Name        string `json:"name,omitempty"`
	Version     string `json:"version,omitempty"`
	Description string `json:"description,omitempty"`
	// Tables are the member's jk.toml subtrees for this pack, keyed by dotted name: the pack's
	// own table and its subtrees under core tables (java, workspace.java, profiles.ci.java), and
	// the neutral halves of what packs run (test, publish, format, image).
	Tables json.RawMessage `json:"tables,omitempty"`
	// RootTables are the same tables of the workspace root's jk.toml (members other than the
	// root), for inheritance.
	RootTables  json.RawMessage `json:"rootTables,omitempty"`
	NativeFiles []string        `json:"nativeFiles,omitempty"`
	// Workspace is every member of the workspace, this one included, so a pack can turn a
	// manifest's reference to a sibling (by name) into a member id for DependsOn.
	Workspace []WorkspaceMember `json:"workspace,omitempty"`
	// Round names the pass over the workspace's members this read is one of: the reads of one pass
	// name the same, so a pack may keep under it what it reads of the other members (their names).
	// Empty for a read of its own.
	Round string `json:"round,omitempty"`
	// Offline: the job asked for no network. A pack that fetches what reading a manifest needs
	// (the Java pack's library registry) sends nothing, and jkd refuses its fetch/get meanwhile.
	Offline bool `json:"offline,omitempty"`
	// Token (jkd → pack) names the request in what the pack asks jkd while it answers.
	Token string `json:"token,omitempty"`
}

// WorkspaceMember is one member of the workspace as jkd knows it.
type WorkspaceMember struct {
	Member string   `json:"member"`
	Name   string   `json:"name,omitempty"`
	Dir    string   `json:"dir"`
	Packs  []string `json:"packs,omitempty"`
	// Included marks a member from outside the workspace that a member builds from source
	// (MemberReadResult.Includes): its id starts with "@" and it is never selected or tested on
	// its own; its actions run when a member consumes them.
	Included bool `json:"included,omitempty"`
}

// WorkspaceMembersParams: workspace/members. jkd asks it of the pack whose native workspace file
// (a NativeFile of role workspace: go.work, a package.json with workspaces, a Cargo.toml with
// [workspace]) is in a directory with no jk.toml that holds the directory a client works in.
type WorkspaceMembersParams struct {
	// Root is the absolute directory holding the file: the workspace the request is about.
	Root string `json:"root"`
	// File is the native workspace file's name in Root.
	File string `json:"file"`
}

// WorkspaceMembersResult is the members the native workspace file names.
type WorkspaceMembersResult struct {
	// Members are member directories relative to Root, "/"-separated, "." for Root itself, in the
	// file's order. A directory outside Root is left out (the native tool still reads it).
	Members []string `json:"members,omitempty"`
	// Diagnostics are what the pack found wrong with the file; an error makes the directory no
	// workspace.
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

// ToolResolveParams: tool/resolve, a tool named by what the user wrote (jkx <spec>, jk tool run
// <spec>), resolved to a program. The client asks jkd; jkd asks each pack that serves the method,
// in turn, until one claims the spec.
type ToolResolveParams struct {
	// Spec is the tool as written: a package coordinate, a name, a URL.
	Spec string `json:"spec"`
	// With are extra packages on the tool's path, as written.
	With []string `json:"with,omitempty"`
	// Main overrides the tool's entry point.
	Main string `json:"main,omitempty"`
	// Dir is the client's working directory.
	Dir     string `json:"dir,omitempty"`
	Offline bool   `json:"offline,omitempty"`
	// Env (client → jkd) is the asker's environment, as ImportParams.Env.
	Env map[string]string `json:"env,omitempty"`
	// Token (jkd → pack) names the request in what the pack asks jkd while it answers.
	Token string `json:"token,omitempty"`
}

// ToolResolveResult is the program a spec names. A pack that does not know the spec answers
// with no argv and no error, and jkd asks the next one.
type ToolResolveResult struct {
	// Pack is the pack that resolved it (set by jkd).
	Pack string `json:"pack,omitempty"`
	// Name is the tool's launcher name (what jk tool install calls it).
	Name string `json:"name,omitempty"`
	// Identity is the exact package resolved, in the pack's package id form.
	Identity string `json:"identity,omitempty"`
	// Argv starts the tool: absolute paths, the user's arguments appended after it.
	Argv []string `json:"argv,omitempty"`
	// Env are variables the program needs set over the caller's environment (its toolchain's
	// home, a PATH with that toolchain first).
	Env map[string]string `json:"env,omitempty"`
	// EnvDefault are variables the program gets only where the caller's environment leaves them
	// unset (the tool's user home under the caller's HOME). "${NAME}" in a value is the caller's
	// NAME; a default naming a variable the caller has not set is left out. Env wins over it.
	EnvDefault map[string]string `json:"envDefault,omitempty"`
	// ArgvDefault are arguments put between Argv and the user's, for what the program takes by no
	// variable; "${NAME}" in one is EnvDefault's, and so is the rule for a NAME that is not set.
	ArgvDefault []string     `json:"argvDefault,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

// MemberReadResult is a member's neutral facts as the pack reads them.
type MemberReadResult struct {
	Name       string             `json:"name"`
	Version    string             `json:"version,omitempty"`
	DependsOn  []string           `json:"dependsOn,omitempty"`
	Toolchains []ToolchainRequest `json:"toolchains,omitempty"`
	Section    json.RawMessage    `json:"section,omitempty"`
	// SourceRoots are the directories whose files the member's builds compile, relative to the
	// member's directory and slash-separated (one may climb out of it: "../shared/src"). A code
	// file of the member under none of them is one no build compiles (a resource that happens to
	// be source text): the graph grades it from its syntactic facts for good and does not wait
	// for exact ones. Absent: the pack does not say, and every code file of the member counts as
	// one a build may compile.
	SourceRoots []string `json:"sourceRoots,omitempty"`
	// SourceFilters narrow source roots: a file of the member under a root that its filters
	// leave out (and that no other root takes) is one no build compiles, as one under no root is,
	// whoever built the member and whenever (a build's declared source excludes). Read only
	// beside SourceRoots.
	SourceFilters []SourceFilter `json:"sourceFilters,omitempty"`
	// Builds are the directories of its own tree the member's build writes, when it has a build:
	// how jkd tells that a file another member reads there is one that build makes.
	Builds []BuiltDir `json:"builds,omitempty"`
	// Includes are projects outside the workspace that the member builds from source. jkd loads
	// each as included members of this workspace (a workspace's every member), lists them in the
	// next member/read's Workspace with Included set, and reads the member again; the pack then
	// names them in DependsOn as it names a sibling.
	Includes    []Include    `json:"includes,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	// Reads is what the answer read beyond its request, for the plan cache.
	Reads *PlanReads `json:"reads,omitempty"`
}

// BuiltDir is a directory a member's build writes in the member's own tree.
type BuiltDir struct {
	// Dir is relative to the member's directory and slash-separated ("dist").
	Dir string `json:"dir"`
	// By is what makes it, in the project's words, to follow "made by" (`the "build" script of
	// package.json`).
	By string `json:"by"`
}

// Include is a project outside the workspace that a member builds from source.
type Include struct {
	// Name is the included members' id stem: the project's root is "@<name>", a member of an
	// included workspace "@<name>/<its id>". Two includes of one name and different directories
	// are an error.
	Name string `json:"name"`
	// Dir is the project's absolute directory, holding a jk.toml: a project or a workspace. Set
	// for a project on disk; empty for one in a git repository (Git).
	Dir string `json:"dir,omitempty"`
	// Git is a git repository's URL, as the manifest writes it: jkd fetches it with the system git
	// (none of the account's configuration, no credentials of jk's), pins Ref to a full commit in
	// the lock's [[source]] rows, and includes that commit's tree (Path below its root, if set),
	// fetched once per commit under its cache.
	Git string `json:"git,omitempty"`
	// Ref is what Git's commit is: "tag:<name>", "branch:<name>" or "rev:<commit>".
	Ref string `json:"ref,omitempty"`
	// Path is the project's directory in the repository, relative and slash-separated; empty is
	// its root.
	Path string `json:"path,omitempty"`
}

// SourceFilter is which files of one source root a member's builds compile. Root is one of
// SourceRoots, as written there. Ext are the file extensions it governs (".java"); a file of
// another extension under the root is not narrowed by it (empty: every file). A governed file
// compiles when it matches one of Include (when there is any) and none of Exclude: globs over
// its slash-separated path under Root, "*" and "?" within one segment, a "**" segment any
// number of segments (none too, so "**/X*" matches at the root).
type SourceFilter struct {
	Root    string   `json:"root"`
	Ext     []string `json:"ext,omitempty"`
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

// ToolchainRequest is what a member asks for of one toolchain kind.
type ToolchainRequest struct {
	Kind    string `json:"kind"`
	Request string `json:"request,omitempty"`
	Level   string `json:"level,omitempty"`
	// Features are the kind's features (ToolchainInspection.Features) the install must have.
	Features []string `json:"features,omitempty"`
	// Role names one use of the member that wants a toolchain of the kind of its own, beside the
	// member's (a pack's tests on the level they were written for: "test"). jkd binds it as it
	// binds the member's, installing a download when nothing installed satisfies it, but from
	// Request alone: the member's manifest request and the lock's pin are the member's, not the
	// role's. A role jkd cannot bind (offline, or nothing in the catalog) is left out of the
	// bindings with a note, and the pack falls back to the member's own. Empty: the member's.
	Role string `json:"role,omitempty"`
	// Stage, on a role's request, is the stage of the actions the role serves (the tests' "test").
	// jkd binds it from what is installed, and downloads one only for a member whose plan holds
	// actions of that stage, planning the job again with it bound: a job that runs none (a build
	// that skips the tests) never fetches it. Empty: bound as any role, a download included.
	Stage string `json:"stage,omitempty"`
}

// Resolution modes of deps/resolve.
const (
	// ResolveFrozen: the lock is the truth. Packages come from Lock alone; a member the lock does
	// not cover, or whose manifest the lock no longer satisfies, is an error diagnostic (and the
	// job fails with exit 6), never a new resolution. jkd asks frozen when the lock's recorded
	// inputs still match the manifests, except for jk lock, which always asks ResolveLock.
	ResolveFrozen = "frozen"
	// ResolveLock: keep what the lock holds where it still satisfies the manifests, resolve the
	// rest, and answer the new lock section (jkd writes it). Without a lock, a fresh resolution.
	ResolveLock = "lock"
	// ResolveUpdate: resolve again, moving Update (or every package when empty) to the newest
	// versions the selectors admit.
	ResolveUpdate = "update"
)

// ResolveParams: deps/resolve.
type ResolveParams struct {
	// Root is the root directory of the workspace the request is about, absolute. As member/read's.
	Root    string   `json:"root"`
	Token   string   `json:"token,omitempty"`
	Mode    string   `json:"mode"` // ResolveFrozen, ResolveLock, ResolveUpdate
	Members []string `json:"members,omitempty"`
	// Workspace are all the members of the workspace the pack builds, those of Members among them:
	// what Lock holds for any other goes, its member being renamed or taken out. An included member
	// (WorkspaceMember.Included) is among them only when a member of the request includes it, so its
	// part goes only from a request about the whole workspace. Empty: not known, everything stays.
	Workspace []string `json:"workspace,omitempty"`
	Update    []string `json:"update,omitempty"`
	// Hold are those of Members that ResolveUpdate does not move: each is resolved as ResolveLock
	// resolves it.
	Hold []string `json:"hold,omitempty"`
	// Lock is the pack's own section of the lock, handed back unread.
	Lock json.RawMessage `json:"lock,omitempty"`
	// Repair is that the request writes the lock itself (jk lock): a section the pack cannot use, a
	// merge or an edit having broken it, is resolved and written again with a warning, what of it
	// still reads kept as preferences. Without it
	// such a section is an error diagnostic in every mode, and nothing is resolved in its place.
	Repair bool `json:"repair,omitempty"`
	// Builds is that the request goes on to plan actions from the answer. A resolution this machine
	// cannot build from is then an error diagnostic in every mode, beside the section it was made
	// with; without it (a question about the project, a lock made and nothing more) it is at most a
	// warning.
	Builds  bool `json:"builds,omitempty"`
	Offline bool `json:"offline"`
	// Force (jk -F) is that no list of versions the pack kept from before the request is believed.
	Force bool `json:"force,omitempty"`
	// Early asks the pack to keep, per member, the resolution of what the member's early actions
	// read (StepKindDecl.Early) as soon as it is decided, fetch and verify those packages first,
	// and say so with a PackEventEarly event. jkd asks only in lock mode, online; a pack may send
	// none. Not part of the request's identity: the
	// answer is the same with or without it.
	Early bool `json:"early,omitempty"`
}

// ResolveResult is the resolved packages and the pack's lock section. Beside an error diagnostic the
// section is there only where it is whole, resolved for every member asked for: jkd writes it then
// too, though the request fails.
type ResolveResult struct {
	Packages    []ResolvedPackage `json:"packages,omitempty"`
	Lock        json.RawMessage   `json:"lock,omitempty"`
	Changes     []LockChange      `json:"changes,omitempty"`
	Diagnostics []Diagnostic      `json:"diagnostics,omitempty"`
	// Reads is what the answer read beyond its request, for the plan cache.
	Reads *PlanReads `json:"reads,omitempty"`
}

// ResolvedPackage is one package of the resolution.
type ResolvedPackage struct {
	Package string        `json:"package"`
	Version string        `json:"version"`
	Source  string        `json:"source,omitempty"`
	Files   []PackageFile `json:"files,omitempty"`
	Deps    []string      `json:"deps,omitempty"`
	Members []string      `json:"members,omitempty"`
}

// PackageFile is one file of a resolved package. jkd fetches it (Digest first: a file the CAS
// already holds is never fetched again): URL is where it lives, a repository's https URL or a
// file: URL of a copy already on this machine. Digest is "<algorithm>:<lower-case hex>" with
// algorithm sha256, sha512 or sha1, or a Subresource Integrity string ("sha512-<base64>", npm's
// integrity), which jkd verifies the download against. Realm names the credentials a download
// needs (a repository id): jkd looks a credential up in its own store by the realm, else by the
// URL's origin, and sends it only to an origin it was stored for; the pack never handles a
// secret, and no credential reaches a key, a log or the journal.
//
// Mirrors are other URLs serving the same bytes (a public registry's mirror), asked first in
// order: the digest vouches for what they answer, the realm's login is not sent to them, and URL
// is asked when none answers.
//
// Unavailable is why a file with no URL has none, for a person (the registry it is locked to is
// blocked here); without it the pack plans offline.
type PackageFile struct {
	Name      string   `json:"name"`
	URL       string   `json:"url,omitempty"`
	Digest    string   `json:"digest"`
	SizeBytes int64    `json:"sizeBytes,omitempty"`
	Realm     string   `json:"realm,omitempty"`
	Mirrors   []string `json:"mirrors,omitempty"`

	Unavailable string `json:"unavailable,omitempty"`
}

// FetchParams: fetch/get (pack → jkd). A pack that resolves against a package registry asks jkd
// for each document the resolution reads (an index, metadata, a package manifest, a file whose
// digest a lock records) instead of fetching it itself, so jkd's credentials (by Realm, as for
// PackageFile.realm: the realm's login when it is bound to the URL's origin, else the host's),
// its proxies and the job's offline setting apply, and no secret reaches the pack. Token is the
// request (deps/resolve, deps/*) the fetch serves, when the pack has one, or the execution (its
// exec): a worker serves every workspace, so jkd answers for the one that execution runs for, and
// refuses a fetch whose workspace it cannot tell.
//
// Method POST (with BodyPath, a file the sender owns, and ContentType) is a registry's query API
// that takes a body, such as an advisory database's batch query; GET is the default.
//
// Signed are the headers (Authorization and X-…, nothing else) of a GET the pack signed itself, for
// a store whose every request carries a signature over it instead of a login (an object store): jkd
// sends them as they are, adds no login of its own, follows no redirect with them, and says them in
// no error and no log.
type FetchParams struct {
	URL   string `json:"url"`
	Realm string `json:"realm,omitempty"`
	Token string `json:"token,omitempty"`
	// Root is the root of the workspace of the request the fetch serves (its params' root), when
	// it serves one: jkd answers it for that workspace (the logins its pack's creds/lookup finds
	// there), since one host serves many.
	Root        string `json:"root,omitempty"`
	Method      string `json:"method,omitempty"`
	BodyPath    string `json:"bodyPath,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	// IfNoneMatch is the ETag of the copy the pack holds: a GET answers NotModified for it.
	IfNoneMatch string            `json:"ifNoneMatch,omitempty"`
	Signed      map[string]string `json:"signed,omitempty"`
}

// FetchResult is where jkd put the body: a file under the pack's cache directory, which the
// pack owns from then on (it removes it). NotFound is the registry saying it has no such
// document (HTTP 404 or 410), so the pack may ask the next one; any other failure is an error,
// whose data is a FetchErrorData when the registry answered.
type FetchResult struct {
	Path      string `json:"path,omitempty"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
	NotFound  bool   `json:"notFound,omitempty"`
	// NotModified is that the copy FetchParams.IfNoneMatch names is still the document (HTTP 304):
	// there is no file.
	NotModified bool `json:"notModified,omitempty"`
	// ETag is the document's, when the registry sends one.
	ETag string `json:"etag,omitempty"`
	// Headers are the X-… headers of the answer to a signed GET: a store may name the copy it sent
	// by one of its own, which the pack states when it replaces that copy.
	Headers map[string]string `json:"headers,omitempty"`
}

// FetchErrorData is the error.data of a fetch/get or fetch/put the registry refused: the HTTP status
// it answered (a 429 also for a request jkd did not send because the host is cooling down). An error
// without it is one no registry answered: no connection, silence, an offline request.
//
// Login is, for a 401 or 403, which login jkd sent or why it sent none, never the login itself.
// Code is a store's own word for refusing a signed request, as PutResult.code.
type FetchErrorData struct {
	Status int    `json:"status"`
	Login  string `json:"login,omitempty"`
	Code   string `json:"code,omitempty"`
}

// PutParams: fetch/put (pack or worker → jkd). A pack that publishes asks jkd to send each file
// (an artifact, its signature, a checksum, repository metadata) to a registry instead of sending
// it itself, so jkd's credentials (by Realm, as for fetch/get), proxies and the job's offline
// setting apply, and no secret reaches the pack. Path is a file the sender owns; jkd reads it and
// leaves it. Token (the request or execution, exec) and Root say whose upload it is, as for fetch/get: jkd
// looks the login up with that job's environment. A registry that redirects an upload has not
// taken it: jkd sends the file again where a 307 or 308 points (the login only within its origin),
// and any other redirect fails the request, naming where it led.
//
// Signed are the headers of a PUT the pack signed itself, as FetchParams.signed, and with them the
// condition it holds under (If-Match, If-None-Match). jkd sends it once, as it is: a signature is
// for one moment, so the pack signs again to send again. Whatever the store answers is the result,
// a refusal and a redirect too.
type PutParams struct {
	URL         string `json:"url"`
	Realm       string `json:"realm,omitempty"`
	Token       string `json:"token,omitempty"`
	Root        string `json:"root,omitempty"`
	Path        string `json:"path"`
	ContentType string `json:"contentType,omitempty"`
	// Method is PUT (the default) or POST, a registry API's call (an upload that answers an id, a
	// status read, a release). A POST is sent once: it may have taken effect before a 5xx.
	Method string `json:"method,omitempty"`
	// Auth "bearer" sends the login as a bearer token: a token as stored, a username and
	// password as the base64 of user:password (the form some registries' user tokens take).
	Auth   string            `json:"auth,omitempty"`
	Signed map[string]string `json:"signed,omitempty"`
}

// TrustPluginsParams: trust/plugins (pack or worker → jkd). Before a pack runs a third-party build
// plugin it asks jkd for the user's plugin trust list instead of reading the file itself: jkd
// checks that no other account could have written it (its owner and mode, or its owner and ACL on
// Windows, which a pack's runtime may not be able to read) and answers with the entries it read
// from the file it checked. A pack trusts what the answer lists and never re-reads the path.
type TrustPluginsParams struct{}

// TrustPluginsResult is the plugin trust list as jkd read it. File is where it lives (for a
// message, and for a pack to name as a plan-cache read). Refused, when set, is why the list trusts
// nothing (it is a link, or another account may write it, naming the file and that account, with
// the fix); Entries is then empty. No file is an empty list, not a refusal.
type TrustPluginsResult struct {
	File    string   `json:"file"`
	Entries []string `json:"entries,omitempty"`
	Refused string   `json:"refused,omitempty"`
}

// CredsLookupParams: creds/lookup (jkd → pack; optional, the descriptor lists it). When jkd's own
// store holds no login for a request to URL under Realm, jkd asks the pack whose request it is:
// the pack knows where its ecosystem keeps logins (its tool's settings file, variables by its
// naming) and answers only for an origin it may send that login to. Env is the job's environment
// when jkd knows the job. Token names the request in a creds/forge the pack sends to answer it.
type CredsLookupParams struct {
	Token string `json:"token,omitempty"`
	// Root is the root of the workspace whose request needs the login (its settings name logins
	// too).
	Root  string            `json:"root"`
	Realm string            `json:"realm,omitempty"`
	URL   string            `json:"url"`
	Env   map[string]string `json:"env,omitempty"`
	// Refused says the registry refused (401, 403) the login the pack last answered: one a helper
	// command prints is printed anew. The same answer again is the end of it.
	Refused bool `json:"refused,omitempty"`
}

// CredsLookupResult is the login (Scheme "basic": Username and Secret; "bearer": Secret), or an
// empty Scheme for none. jkd sends it to URL's origin only, for that request, and keeps it in no
// key, log, event or file; String prints the scheme alone.
type CredsLookupResult struct {
	Scheme   string `json:"scheme,omitempty"`
	Username string `json:"username,omitempty"`
	Secret   string `json:"secret,omitempty"`
	// Unsent is, with no Scheme, the login the pack found and did not answer with: which, why, and
	// what sends it, never the login. The registry's refusal then says it (creds/lookup).
	Unsent string `json:"unsent,omitempty"`
	// Files are the absolute paths of the files the answer comes from (creds/lookup), those that are not
	// there and would change it included: jkd keeps an answer while none of them changes.
	Files []string `json:"files,omitempty"`
}

// String names the scheme only, so a login printed by mistake leaks nothing.
func (r CredsLookupResult) String() string { return "login(" + r.Scheme + ")" }

// GoString is String, for %#v.
func (r CredsLookupResult) GoString() string { return r.String() }

// CredsLoginParams: creds/login (pack → jkd). The login a request to URL under Realm is sent with
// (jkd's store, then the pack's own creds/lookup), for a client of the pack's that opens the
// registry itself while the pack plans; a step that runs asks worker/logins. jkd's store is read by
// jkd alone: a pack never opens its files. Token and Root are the request it serves, as for
// fetch/get. The answer is a CredsLookupResult; a login that is stored and may not be used (its file
// is open to others) is an error naming the file.
type CredsLoginParams struct {
	Realm string `json:"realm,omitempty"`
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
	Root  string `json:"root,omitempty"`
}

// JobEnvParams: job/env (pack → jkd). Variables of the environment of the job or request that Token
// names (Root as for fetch/get), which the pack's own process does not have: it was started for
// whoever asked first, and answers each request in the environment of the one that asks it. No secret
// jkd keeps from packs is among them.
type JobEnvParams struct {
	Names []string `json:"names,omitempty"`
	// All asks for every variable in place of Names.
	All   bool   `json:"all,omitempty"`
	Token string `json:"token,omitempty"`
	Root  string `json:"root,omitempty"`
}

// JobEnvResult answers job/env: the Names that are set. Unknown says jkd holds no environment for the
// call (its asker sent none, or it is jkd's own background work): to All, Vars are then the proxies
// jkd's own requests for the call go through, which the pack's environment does not name.
type JobEnvResult struct {
	Vars    map[string]string `json:"vars,omitempty"`
	Unknown bool              `json:"unknown,omitempty"`
}

// String says no value: a variable may be a secret.
func (r JobEnvResult) String() string { return "env(" + strconv.Itoa(len(r.Vars)) + " variables)" }

// GoString is String, for %#v.
func (r JobEnvResult) GoString() string { return r.String() }

// CredsForgeParams: creds/forge (pack → jkd). The token jkd holds for a git forge (Forge, its id:
// "github", "gitlab", "gitea", "bitbucket") at Host, for a package registry the forge runs: from the
// job's environment, the forge's own command, then jk auth login's store. Token and Root are the
// request it serves (a creds/lookup's). The answer is a CredsLookupResult of scheme "bearer".
type CredsForgeParams struct {
	Forge string `json:"forge"`
	Host  string `json:"host"`
	Token string `json:"token,omitempty"`
	Root  string `json:"root,omitempty"`
}

// PutResult is the registry's answer to an upload, for the sender to judge (a 409 says the
// repository holds other bytes); 401 and 403 (but of a signed request) and an unreachable registry are
// errors instead.
type PutResult struct {
	Status int `json:"status"`
	// Body is a POST's answer (up to 64 KiB), for the sender to read: an id, a status document.
	Body string `json:"body,omitempty"`
	// Code is why a store refused a signed request: the code its XML error names, and nothing more of
	// that document, which may repeat the request with what signed it.
	Code string `json:"code,omitempty"`
}

// LockChange is one package the resolution added, removed or moved.
type LockChange struct {
	Package string `json:"package"`
	Change  string `json:"change"` // added, removed, upgraded, downgraded
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
}

// ---- planning ----

// PlanParams: plan/actions.
type PlanParams struct {
	// Root is the root of the workspace planned, absolute (as member/read's).
	Root       string           `json:"root"`
	Token      string           `json:"token,omitempty"`
	Verb       string           `json:"verb"`
	Members    []PlanInput      `json:"members"`
	Request    *BuildRequest    `json:"request,omitempty"`
	Toolchains []BoundToolchain `json:"toolchains,omitempty"`
	Platform   Platform         `json:"platform"`
	Upstream   []UpstreamOutput `json:"upstream,omitempty"`
	// Env is the job's environment (the submitting client's) as far as the descriptor's planEnv
	// asks for it.
	Env map[string]string `json:"env,omitempty"`
	// Later is this pack's members that a later plan/actions call of the same plan plans: jkd
	// plans a pack's members in one call unless they interleave with another pack's (a member
	// here depends on another pack's member that depends on one here). An action over the whole
	// workspace planned now sees only part of it.
	Later []string `json:"later,omitempty"`
	// Early plans the members from their early resolutions (PackEventEarly) while the resolve
	// that sent them still runs. The pack answers only the actions that may run early, keyed as
	// the final plan will key them, or none; it never resolves for it, and refuses a member it
	// keeps no early resolution for. jkd shows none of its diagnostics.
	Early bool `json:"early,omitempty"`
}

// PlanInput is a member to plan.
type PlanInput struct {
	Member string `json:"member"`
	Dir    string `json:"dir"`
	// Image is the member's [image] settings with the request's over them, for a verb that makes
	// images: what a pack needs to choose its files (the platforms, a base of the project's own).
	Image *ImageSettings `json:"image,omitempty"`
}

// ImageSettings is a member's [image] table, with what it takes from the root's and the request.
type ImageSettings struct {
	Base string `json:"base,omitempty"`
	Name string `json:"name,omitempty"`
	User string `json:"user,omitempty"`
	// Platforms are the image's, "os/arch"; at least one.
	Platforms []string          `json:"platforms,omitempty"`
	Ports     []int             `json:"ports,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
	// Asked says the member is to have an image whatever ships what it makes: its own manifest has
	// an [image] table, or the request names it.
	Asked bool `json:"asked,omitempty"`
}

// ImagePlan is a container image a pack describes and jkd makes (docs/design/images.md). jkd puts
// the project's [image] settings and the request's over it.
type ImagePlan struct {
	Member string `json:"member"`
	// Program tells a member's images apart, as Program.Name does its programs; empty for its only
	// one.
	Program string `json:"program,omitempty"`
	// Base is the pack's default base image. {name} in it, or in the project's own, stands for
	// Vars[name] (the major version of the runtime).
	Base string            `json:"base,omitempty"`
	Vars map[string]string `json:"vars,omitempty"`
	// Layers go over the base in this order: what changes least comes first. With none, and no Base,
	// the member has no image and only offers its Output to others'.
	Layers []ImageLayer `json:"layers,omitempty"`
	// Entrypoint starts the program; none keeps the base's.
	Entrypoint []string          `json:"entrypoint,omitempty"`
	WorkingDir string            `json:"workingDir,omitempty"`
	User       string            `json:"user,omitempty"` // none keeps the base's
	Ports      []int             `json:"ports,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	// Output is what the image of another member takes when its [image.files] names this one.
	Output *Input `json:"output,omitempty"`
	// Rides says what the member makes may ship inside another member's program (a front end): jkd
	// makes no image of it when another member's action takes it in, unless Asked.
	Rides bool `json:"rides,omitempty"`
	// OnBase are the pack's actions, planned beside this image, that read its base image (one that
	// records something of the very runtime the image has, say). jkd gives each an input of the role
	// RoleImageBase, a directory, and leaves the action out of the plan when it makes no image of
	// this.
	OnBase []ImageBaseUse `json:"onBase,omitempty"`
	// Attach are documents about what the image holds, which jkd attaches to it in the registry a
	// push goes to, beside its own statement of how the image was built. An action only a document
	// needs is left out of the plan when the image is not pushed.
	Attach []ImageDocument `json:"attach,omitempty"`
}

// RoleImageBase is the role, and the name, of the input jkd adds to an action of ImagePlan.OnBase: a
// directory with ImageBaseFile, and the base's files below ImageBaseRoot where this machine runs
// programs of that platform.
const (
	RoleImageBase = "image-base"
	// ImageBaseFile holds {"image": …, "platform": …}: the base named by its digest, host included,
	// as any container engine takes it.
	ImageBaseFile = "base.json"
	ImageBaseRoot = "root"
)

// ImageBaseUse is an action that reads an image's base.
type ImageBaseUse struct {
	Action string `json:"action"`
	// Platform is which of the image's ("os/arch").
	Platform string `json:"platform"`
}

// ImageDocument is a document attached to a pushed image (an OCI referrer).
type ImageDocument struct {
	// Type is its media type ("application/vnd.cyclonedx+json"). The components of a CycloneDX bill
	// of materials are also named in jkd's own statement, as what the image was built from.
	Type  string `json:"type"`
	Input Input  `json:"input"`
}

// ImageLayer is one layer of an image.
type ImageLayer struct {
	Name string `json:"name"`
	// Platform is the one platform the layer is of ("os/arch"); empty for any.
	Platform string       `json:"platform,omitempty"`
	Entries  []ImageEntry `json:"entries"`
}

// ImageEntry puts one source at To, an absolute path in the image. The source is Input (a path, a
// glob, an action's output or a package) or Text. A file lands at To, or in it when To ends in "/";
// a directory's files land below To, and so do a glob's matches, by their paths under the
// directories the glob names before its first wildcard.
type ImageEntry struct {
	Input *Input `json:"input,omitempty"`
	// Text is the file's content itself, for a file the pack writes.
	Text string `json:"text,omitempty"`
	To   string `json:"to"`
	// Sub takes only this file or directory of a source that is a directory; Exclude leaves out of
	// it what matches these patterns (a glob's syntax, relative to what is taken).
	Sub     string   `json:"sub,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
	// Served marks files a web server sends: each one's time comes from its content, since a server
	// makes a file's ETag of its time and size.
	Served bool `json:"served,omitempty"`
}

// BoundToolchain is the toolchain a member builds with (or one of its roles uses), installed.
type BoundToolchain struct {
	Member    string `json:"member"`
	Toolchain string `json:"toolchain"`
	Home      string `json:"home"`
	// Role is the request's role (ToolchainRequest.Role); empty for the member's own toolchain.
	Role string `json:"role,omitempty"`
}

// UpstreamOutput is another pack's action output this pack's members use.
type UpstreamOutput struct {
	Action string `json:"action"`
	Output string `json:"output"`
	Member string `json:"member"`
	Kind   string `json:"kind,omitempty"`
}

// ToolchainNeed is a role's toolchain a member's plan found it needs and was not given.
type ToolchainNeed struct {
	Member  string           `json:"member"`
	Request ToolchainRequest `json:"request"`
}

// PlanResult is the pack's actions.
type PlanResult struct {
	Actions []Action `json:"actions,omitempty"`
	// Images are the container images of the members planned, for jkd to make, for a verb that
	// makes them.
	Images      []ImagePlan  `json:"images,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	// Needs are toolchains (each with a Role) that member/read could not ask for, because only this
	// verb needs them or only the resolved packages say so. jkd binds each, in place of what it
	// bound for the role, installing a download when nothing installed satisfies it, and plans
	// again with it among Toolchains. The answer stands, errors and all, when jkd cannot bind one.
	Needs []ToolchainNeed `json:"needs,omitempty"`
	// Reads is what the answer read beyond its request, for the plan cache.
	Reads *PlanReads `json:"reads,omitempty"`
	// AppliedTests names the parts of request.tests the plan honoured (the TestSelection* names).
	// jkd fails a job whose selection sets a part that a pack planning test actions did not list,
	// rather than run every test.
	AppliedTests []string `json:"appliedTests,omitempty"`
	// UnmatchedTests are the request's test containers (request.tests.containers, as written)
	// that name no test of the members planned. jkd refuses a job when every pack it asked lists
	// one, naming it, rather than run the rest and answer for a selector that matched nothing. A
	// pack that cannot tell lists none.
	UnmatchedTests []string `json:"unmatchedTests,omitempty"`
	// UnknownSuites are the request's suites (request.tests.suites, as written) that no member
	// planned has. jkd refuses a job when every pack it asked lists one, naming it and the suites
	// the members have (Suites), rather than run no test. A pack that cannot tell lists none.
	UnknownSuites []string `json:"unknownSuites,omitempty"`
	// Suites are the test suites the members planned have, said when a suite is unknown.
	Suites []string `json:"suites,omitempty"`
}

// The parts of a TestSelection a plan can honour (PlanResult.AppliedTests).
const (
	TestSelectionSuites      = "suites"
	TestSelectionAllSuites   = "allSuites"
	TestSelectionIncludeTags = "includeTags"
	TestSelectionExcludeTags = "excludeTags"
	TestSelectionContainers  = "containers"
	TestSelectionCases       = "cases"
	TestSelectionGuard       = "guard"
	// TestSelectionCoverage: the run measures coverage and reports it as a diagnostic of code
	// "coverage" (Finding). A pack planning tests that does not list it has the tests run without,
	// and the person told so.
	TestSelectionCoverage = "coverage"
)

// Action is one unit of work with declared inputs and outputs.
type Action struct {
	ID        string       `json:"id"`
	Member    string       `json:"member"`
	Kind      string       `json:"kind"`
	Label     string       `json:"label,omitempty"`
	Stage     string       `json:"stage,omitempty"`
	Inputs    []Input      `json:"inputs,omitempty"`
	Outputs   []OutputDecl `json:"outputs,omitempty"`
	Deps      []string     `json:"deps,omitempty"`
	Toolchain string       `json:"toolchain,omitempty"`
	// ToolchainSoft lets any install of the toolchain's kind that the pack's key material admits
	// build the action and take its cache hits (a compile whose output the pack vouches for across
	// patch releases); by default the key holds the exact identity, and on a worker with a
	// toolchain of its own the worker's identity too.
	ToolchainSoft bool `json:"toolchainSoft,omitempty"`
	// Tools are further toolchains the action runs ("toolchain:node:22.11.0" beside a JDK). Each
	// is keyed by its exact identity, and every one, Toolchain first, contributes its kind's
	// activation (PATH entries, variables) to the action's processes: an exec's environment, and
	// ExecuteParams.activate for a worker.
	Tools     []string       `json:"tools,omitempty"`
	Target    *Platform      `json:"target,omitempty"`
	Key       KeyMaterial    `json:"key"`
	Run       Run            `json:"run"`
	Cacheable *bool          `json:"cacheable,omitempty"`
	Cost      *Cost          `json:"cost,omitempty"`
	Reports   []Report       `json:"reports,omitempty"`
	Tests     *TestReporting `json:"tests,omitempty"`
	// State asks for a directory kept for this member and action across runs (an incremental
	// compiler's analysis). It is not an input or an output: it is never keyed, cached or
	// restored, and a cache hit leaves it as it was. jkd hands it to the worker (stateDir) or the
	// exec (${state}); the action must build correctly from an empty one.
	State bool `json:"state,omitempty"`
	// JobEnv hands a worker execution the job's environment (the submitting client's, else jkd's
	// minimal one) in worker/execute's jobEnv, for the processes it starts. It is not keyed: the
	// pack keys what the execution reads of it (env inputs) and reports a run that read what its
	// key does not hold as uncacheable.
	JobEnv bool `json:"jobEnv,omitempty"`
	// Secrets names the jk secrets this step reads from its environment or jobEnv (the signing
	// passphrase, JK_GPG_PASSPHRASE, for a step that signs what it publishes). jkd takes every
	// one of jk's own secrets (SECURITY.md) out of each action's processes and jobEnv; one named
	// here is left in only when the job's verb publishes (publish, release).
	Secrets []string `json:"secrets,omitempty"`
	// Logins are the registries whose logins a worker execution of this action may ask jkd for
	// while it runs (worker/logins), for a client of the step's own that opens them (a framework's
	// resolver): never a secret, never keyed. A plan is cached, logged and shown, so the login
	// itself travels only at run time, from jkd to the worker that asked, for these registries
	// alone.
	Logins []LoginRef `json:"logins,omitempty"`
	// Program marks an action whose output is a program `jk run` can start (planned for the
	// verb run): jkd builds it, then hands the client the command, which runs it with the
	// terminal attached and the user's arguments appended.
	Program *Program `json:"program,omitempty"`
	// Delivers marks an action that makes, or sends away, what the request's verb exists for: the
	// image of image, the executable of native, the bundle of assemble, the documentation archive
	// of docs, the install and the publish of those verbs. jkd refuses such a verb's job when no
	// member it was asked for has one, rather than build what leads up to it and say it succeeded.
	// It means nothing under any other verb.
	Delivers bool `json:"delivers,omitempty"`
	// OnDemand marks an action that runs only for another: one of the plan that runs whatever is
	// asked names it (Deps, an input), lies in a tree it writes into, or is a member's that depends on
	// this one's. jkd leaves it out of a plan where none does: under test, the build of a package that
	// has no tests, and that no tested package uses.
	OnDemand bool `json:"onDemand,omitempty"`
}

// LoginRef is one registry an action's execution may ask jkd for the login of: the realm jkd
// keeps it under (a repository's id) and the URL the step's client opens (no user information).
// Withheld: the step runs code its user did not vouch for with a login, so jkd says only whether a
// login exists (the worker refuses the step naming the registry) and never hands it.
type LoginRef struct {
	Realm    string `json:"realm"`
	URL      string `json:"url"`
	Withheld bool   `json:"withheld,omitempty"`
}

// Program is how to start what an action built.
type Program struct {
	// Name tells a member's programs apart: what `jk run -m <member>/<name>` selects (a Go main
	// package's directory below the member, "." for the member's own).
	Name string `json:"name"`
	// Output is the action's output holding the program.
	Output string `json:"output"`
	// Argv starts it; ${output:<name>} (this action's outputs) and ${toolchain} expand. Default:
	// the output alone.
	Argv []string `json:"argv,omitempty"`
	// Hint is what may be why, should the program end with a failure: one line of at most 70
	// columns, which the client shows then and never otherwise.
	Hint string `json:"hint,omitempty"`
	// CapturedArgs stand right after Argv's first word where jk reads what the program prints (jk dev, an
	// agent's run) and does not hand it the caller's own streams: what has its runtime write UTF-8.
	CapturedArgs []string `json:"capturedArgs,omitempty"`
}

// ReportJSONL is the neutral report format jkd reads itself (no test/collect): a file of JSON
// lines, each a ReportLine. An action's report in this format is also read while it runs, so its
// results reach the client live. Its writer therefore only appends to it: a file truncated or
// replaced meanwhile draws a warning and is read again whole when the action ends (its results
// may be reported twice), and so does a complete line that does not parse, which is left out.
const ReportJSONL = "jk:jsonl"

// ReportGraph is the neutral report format of a pack's exact graph facts, which jkd reads itself
// (no test/collect): one graph fragment per line (graph-fragment.schema.json), tier exact, each
// file path relative to the member's directory (a fragment's unit is ignored). A build tool that
// type-checks emits it from the compile the build already runs, so the facts cost no second
// pass. jkd keeps the report apart from the action's other outputs: it takes the file out of the
// output tree after the run and caches it in a record of its own, which a cache hit of the action
// neither fetches nor lays down; the graph service reads the report of an action's last build
// from there when it changes (from a remote cache only for a question, or a workspace that has a
// graph). Before a run of an action with state (Action.State), jkd lays the report of its last
// run at the output's path when it still holds it, so an incremental compile can keep the facts
// of the sources it does not compile again; a run that finds none there should compile in full.
// A file whose content differs from the digest its fragment records keeps its syntactic facts.
const ReportGraph = "jk:graph"

// ReportLine is one line of a jk:jsonl report: a worker/event payload without its exec token.
// Type is "test-case" or "test-container" (with result), or "diagnostic" (with diagnostic); a
// reader skips a type it does not know.
type ReportLine = WorkerEvent

// Report is a declared output holding a report. jkd keeps it whether the action succeeds or
// fails, reads it after the action ends and again when the action is served from the cache: a
// report in ReportJSONL itself, any other format through the pack's test/collect (grouped by
// format), except ReportGraph, which the graph service reads.
type Report struct {
	Output string `json:"output"`
	Format string `json:"format"`
	// Kept, on an exec action, leaves the report's output in place before a run, for a tool
	// that keeps its own reports current between runs: a test task it finds up to date runs
	// nothing and keeps the report it wrote before (KeptReport).
	Kept *KeptReport `json:"kept,omitempty"`
}

// KeptReport is how jkd tells, after a run, a kept report the run wrote, or one the tool found
// current, from one an earlier run left behind (a compile error stopped the run before its
// tests). A file of the output is the run's when the run wrote it: it is new, or its size or
// modification time moved. The whole output is the run's when a line of the exec's output
// matches Current, the tool's word that it found the report current; its results are then
// stamped replayed from when the tool wrote them, as an earlier run's. Every other file there is
// removed before the report is read or stored. A forced run, or a test action under jk test
// --rerun, clears the output as for any other report, so the tool runs again.
type KeptReport struct {
	// Current is an RE2 regular expression over one line of the exec's output.
	Current string `json:"current,omitempty"`
}

// Bases a path or glob input, or an output, is relative to.
const (
	// BaseMember is the member's directory (the default of inputs).
	BaseMember = "member"
	// BaseWorkspace is the workspace root: a root lock file, a shared configuration file.
	BaseWorkspace = "workspace"
	// BaseOut is the member's output directory under jkd's output root (the default of outputs).
	BaseOut = "out"
)

// RoleEmbed is the role of an input that goes into what the action makes as it is, and that another
// build may have to make first (a web page's bundle in a program). The other roles are the packs' own.
const RoleEmbed = "embed"

// Input is one action input with its role; exactly one source field is set.
type Input struct {
	Role string `json:"role"`
	Name string `json:"name,omitempty"`
	Path string `json:"path,omitempty"`
	Glob string `json:"glob,omitempty"`
	// Base is what Path or Glob is relative to: "member" (default) or "workspace". An input
	// under the workspace is keyed by its workspace-relative path ("//pnpm-lock.yaml").
	Base string `json:"base,omitempty"`
	// Exclude drops a glob's (or a Names input's) matches that match one of these patterns (same
	// syntax, same base);
	// a directory a pattern matches, or one whose pattern ends in "/**", is not walked. A glob
	// never walks into a declared output that lies in the tree (base member or workspace).
	Exclude []string `json:"exclude,omitempty"`
	// Tree, with Path, keys the directory at Path whole, as a test runner's own result cache
	// checks what a test read: every entry by path, type, mode, size and content
	// (internal/treekey), .git directories left out. Each declared in-tree output of
	// another action under it is keyed as that output instead (and orders this action after its
	// writer). It is digested when the action is about to run, after the actions it follows, and
	// not handed to the run; it is digested again after it, and a result whose tree moved meanwhile
	// (an edit, or a file the run itself left or changed there) is not cached. Nor is one of a tree
	// of more than 100,000 entries.
	Tree bool `json:"tree,omitempty"`
	// Names, with Path, keys the names under the directory at Path: every entry by its relative
	// path and kind (file, directory, a symbolic link with its target), never a size, a time or
	// content, so a file made, removed or renamed anywhere under it moves the key, whatever a test
	// would have used to find it missing. .git directories are left out, as are Exclude's matches
	// (as a glob's: same syntax, same base) and the plan's in-tree outputs and jkd's output
	// root. It is taken when the action is about to run and neither handed to the run nor checked
	// after it; a tree of more than 1,000,000 entries keeps the action's result out of the cache.
	Names bool `json:"names,omitempty"`
	// Written, with Glob, says that the run may write among the matches itself (a script of the
	// person's, which writes where it likes). A result whose matches moved while it ran is not kept,
	// as any glob's; the next run, which finds them as this one left them, is. That is then no
	// warning: nobody edited anything.
	Written   bool   `json:"written,omitempty"`
	Action    string `json:"action,omitempty"`
	Output    string `json:"output,omitempty"`
	Interface bool   `json:"interface,omitempty"`
	// State, with Action and no Output, is that action's state directory (an action that asks
	// for State) as a hint: it is not keyed, it is absent while the action has none, and the pack
	// must check whatever it reads there against its keyed inputs (an incremental compiler reads
	// the analysis its producer left, and trusts it only where it describes the classes it was
	// given). It orders this action after that one, as any action input does.
	State   bool   `json:"state,omitempty"`
	Package string `json:"package,omitempty"`
	Version string `json:"version,omitempty"`
	Env     string `json:"env,omitempty"`
	Digest  string `json:"digest,omitempty"`
}

// How an output is kept in the cache (OutputDecl.Store).
const (
	// StoreFiles: every file is a blob of its own (the default), and a tree's symbolic links a
	// list beside them, made after the files on restore.
	StoreFiles = "files"
	// StorePacked: the whole tree is one archive blob (files, links, executable bits), restored
	// in one piece: what a tree of many small files restores fastest from.
	StorePacked = "packed"
	// StoreDigest: only the output's digest is recorded. A hit needs the output on disk to have
	// it still; otherwise the action runs. jkd never clears such an output before a run, so the
	// tool that owns it updates it in place (an installer, an incremental compiler). A directory
	// in the source tree may name a marker (OutputDecl.Marker): its digest is then the marker's,
	// and the tools' later writes under it (a test runner's cache in node_modules) are not a
	// change of it, to it or to a tree input holding it.
	StoreDigest = "digest"
	// StoreMarked: a directory kept whole, its small files in bundles, with its links, directory
	// junctions and empty directories, and judged by one marker file (OutputDecl.Marker) rather than by its whole
	// content. A hit whose marker is on disk with the digest it had when stored leaves the tree as
	// it is (the tools' own later writes under it stay); a hit without it, or with another one,
	// removes the tree and lays the stored one down, the marker last, so a restore cut short is
	// never taken for a whole tree. Files are copied or cloned, never hard-linked: a write in the
	// tree never reaches the cache. A link may lead out of the tree, not out of its base. jkd never
	// clears it before a run: the tool that owns it (an installer) updates it in place.
	StoreMarked = "marked"
)

// OutputDecl is one declared action output.
type OutputDecl struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"` // file, dir
	// Base is what Path is relative to: "out" (default: the member's output directory), or, for
	// a pack at intercept, delegate or observe depth, "member" or "workspace" (an output the
	// ecosystem puts in the source tree: node_modules, dist, obj). No two outputs of a plan may
	// be, or lie under, the same path, and an in-tree output may not lie under jkd's output root.
	Base string `json:"base,omitempty"`
	// Store is how the cache keeps it: "files" (default), "packed", "digest" or "marked"
	// (StoreFiles…).
	Store string `json:"store,omitempty"`
	// Marker is the file a store marked output, or a store digest directory in the source tree,
	// is judged by, relative to the output's base as Path is; it lies in one output of the action
	// of the same store. Outputs naming one marker are judged (and, marked, cleared and restored)
	// together.
	Marker    string         `json:"marker,omitempty"`
	Optional  bool           `json:"optional,omitempty"`
	Interface *InterfaceDecl `json:"interface,omitempty"`
	// KeepTimes: a restore lays the output's files down with the modification times they had
	// when it was stored, for a consumer that checks a file's time against a record of it (a
	// JVM's startup cache refuses a jar whose time moved). Store packed only.
	KeepTimes bool `json:"keepTimes,omitempty"`
	// Scratch are paths below a directory output that its tool keeps for itself (a bundler's cache):
	// jkd removes them after the run, so they are neither digested nor stored. jkd clears the
	// output before a run, so no later one would have read them. Not of an output its tool updates
	// in place (store digest or marked).
	Scratch []string `json:"scratch,omitempty"`
}

// InterfaceDecl declares an output's interface digest.
type InterfaceDecl struct {
	From   string `json:"from"` // self, output, reported
	Output string `json:"output,omitempty"`
}

// KeyMaterial is what besides inputs and toolchain decides an action's outputs.
type KeyMaterial struct {
	Version  string    `json:"version"`
	Material []KeyItem `json:"material,omitempty"`
	// Readable is material the action's key holds only when an execution reports reading it
	// (ExecuteResult.Reads.Material): a value the plan knows, such as a digest of the names the
	// job's environment holds, that only some runs depend on.
	Readable []KeyItem `json:"readable,omitempty"`
}

// KeyItem is one named key value, or the digest standing for it.
type KeyItem struct {
	Name   string  `json:"name"`
	Value  *string `json:"value,omitempty"`
	Digest string  `json:"digest,omitempty"`
	// Env names the variables of the job's environment (or of a .env file) whose values the item
	// took, or its digest covers. jkd keys such an item as it keys an env input: under the team's
	// key seed, or by a digest that stays on this machine with the result, and never records the
	// value. A pack must name them: jkd cannot tell a value that came from the environment.
	Env []string `json:"env,omitempty"`
	// Personal says the item covers a file of the person's own, outside the workspace, that may
	// hold a login (a package manager's user configuration): jkd keys it as one with Env, for a
	// plain digest of it could be searched for a short password.
	Personal bool `json:"personal,omitempty"`
}

// Run says how an action executes: on a worker pool or as a plain process.
type Run struct {
	Worker *WorkerRun `json:"worker,omitempty"`
	Exec   *Exec      `json:"exec,omitempty"`
}

// WorkerRun runs an action on a worker of Pool with the pack's own Spec.
type WorkerRun struct {
	Pool string          `json:"pool"`
	Spec json.RawMessage `json:"spec"`
}

// Exec runs an action as a plain process. argv and env take ${toolchain}, ${pack}, ${memoryBytes},
// ${memoryMiB}, ${output:<name>}, ${input:<name>}, ${env:<name>} (the job's value of a variable the
// action takes as an input, empty when it has none; a variable of env that places its own so holds
// what env says, and otherwise the job's value wins), for an action that asks for state, ${state},
// and for an action that runs tests, ${testTimes}: the path of a TestTimes file of what the
// member's test containers took before, written for the run and removed after it, for the pack's
// runner to bound a hung test with (Go: jk gotest).
type Exec struct {
	Argv        []string          `json:"argv"`
	Env         map[string]string `json:"env,omitempty"`
	Cwd         string            `json:"cwd,omitempty"`
	MemoryBytes int64             `json:"memoryBytes,omitempty"`
	// Stdout and Stderr name a declared file output the stream is written to instead of reaching
	// the client; the same name for both interleaves them.
	Stdout string `json:"stdout,omitempty"`
	Stderr string `json:"stderr,omitempty"`
	// OutOfMemory says how the process dies of memory: jkd then runs it again with twice the
	// memory (${memoryBytes}), a bounded number of times, each a warning on the step.
	OutOfMemory *OutOfMemory `json:"outOfMemory,omitempty"`
	// Problems turn lines of the process's output into located diagnostics, where the tool
	// locates them (a compiler's "file:[line,col] message"): the first pattern a line matches
	// makes one. The line is still output.
	Problems []ProblemPattern `json:"problems,omitempty"`
	// Chatter are regular expressions (RE2) of the lines the tool that starts the real command (a
	// script runner) writes about it: its header, and that the command failed. They are output like
	// any other, but no reason the action failed while the command said something itself.
	Chatter []string `json:"chatter,omitempty"`
}

// ProblemPattern is a regular expression (RE2) over one output line, whose named groups make a
// diagnostic: file (absolute, or relative to the exec's directory), line, col and message (the
// whole line when absent). Severity is the diagnostic's (default error), Code its code. Message is
// what the diagnostic says instead, where the pack knows better than the line.
type ProblemPattern struct {
	Regexp   string   `json:"regexp"`
	Message  string   `json:"message,omitempty"`
	Severity Severity `json:"severity,omitempty"`
	Code     string   `json:"code,omitempty"`
}

// Cost is what an action is expected to take.
type Cost struct {
	Weight      int64 `json:"weight,omitempty"`
	MemoryBytes int64 `json:"memoryBytes,omitempty"`
	Threads     int   `json:"threads,omitempty"`
	// ChildBytes is what the processes a worker execution starts hold together (a test action's
	// test processes). jkd leases it for the execution, apart from the worker, which is sized from
	// its pool's memory alone, so one worker can run several such executions at once; the
	// worker's resident tree is charged less what its executions' children lease.
	ChildBytes int64 `json:"childBytes,omitempty"`
	// ChildReserveBytes is what jkd sets aside for those processes while it remembers nothing of
	// them: ChildBytes is the ceiling they may grow to, this what they are expected to hold (at
	// most ChildBytes; absent: ChildBytes). Once a run's peak is remembered, the peak decides.
	ChildReserveBytes int64 `json:"childReserveBytes,omitempty"`
	// ReserveBytes, with a worker run, is what jkd sets aside for a worker it starts for this
	// execution while it remembers nothing of the pool's process: the pool's size is the ceiling
	// the worker may grow to, this what it is expected to hold (the pack's estimate from the
	// action's size; at most the ceiling; absent: the pool's defaultBytes). Once a peak is
	// remembered, the peak decides; a warm worker keeps the reservation it started with.
	ReserveBytes int64 `json:"reserveBytes,omitempty"`
	// Scale is a number the action's memory grows with, in the pack's own unit (source bytes for a
	// compile, test classes for a suite): jkd predicts a run's peak from a remembered one by it.
	Scale int64 `json:"scale,omitempty"`
	// ChildSize is a number what one of those processes needs grows with, in the pack's own unit
	// (a suite's test classes): jkd predicts a changed run's demand from a remembered one by it
	// (ExecuteParams.childDemandBytes). Absent: no growth is predicted.
	ChildSize int64 `json:"childSize,omitempty"`
	// ChildBasis names what a remembered demand of those processes holds under, in the pack's own
	// words (the runtime's line, the flags that shape its memory): a demand remembered under
	// another basis is not handed back. Absent is a basis of its own.
	ChildBasis string `json:"childBasis,omitempty"`
	// Locks are names the action holds exclusively while it runs: two actions naming one lock,
	// in any job, never run at once (a pack's memory-heavy tools kept one at a time where they
	// are not on the job's critical path). Waiting for one is said as such; it is not keyed.
	Locks []string `json:"locks,omitempty"`
}

// TestReporting says how an action reports test results: neutral (its worker streams them) or
// native (its Reports carry them).
type TestReporting struct {
	Results string `json:"results"` // neutral, native
	// FreshEnv is environment an exec's process gets over its own when its tests must run
	// whatever the tool's own result cache holds: jk test --rerun, -F, and a run under a key
	// whose last run went red after running so (the tool's cache may still hold an older pass of
	// what failed). It is not key material: such a run is the action's own, kept under its key.
	FreshEnv map[string]string `json:"freshEnv,omitempty"`
	// Whole is set when the action runs a selection of its member's tests (a container, a case, a
	// tag): the action the same request plans for the whole suite the selection is of (same id,
	// no tests of its own). jkd keys it and never runs it: the selection is answered from the
	// cache only while the whole suite's last run on these inputs is not red, and a red run of the
	// selection holds that key red until a run of the whole suite passes.
	Whole *Action `json:"whole,omitempty"`
}

// TestTimes is the file ${testTimes} names: what each of the member's outermost test containers
// took in its remembered runs, by container. A pack's runner takes a test for hung when its
// container runs far longer than that, stops it, and reports what was still running as cut
// (TestResult.Cut).
type TestTimes struct {
	Containers map[string]ContainerTimes `json:"containers,omitempty"`
}

// ContainerTimes is what one container took: the walls of its last timed runs, newest last, and
// whether it was cut before any run of it was timed (a cut run is not timed).
type ContainerTimes struct {
	WallsMs []int64 `json:"wallsMs,omitempty"`
	Cut     bool    `json:"cut,omitempty"`
}

// ---- tests ----

// CollectParams: test/collect.
type CollectParams struct {
	// Root is the root of the workspace whose action wrote the reports (as member/read's).
	Root    string   `json:"root"`
	Action  string   `json:"action"`
	Member  string   `json:"member"`
	Format  string   `json:"format,omitempty"`
	Reports []string `json:"reports"`
	// Failed says the run that wrote the reports failed (a non-zero exit, say): it is no pass,
	// whatever its reports show. Never set for a stored result's.
	Failed bool `json:"failed,omitempty"`
}

// CollectResult is native reports translated into the neutral model.
type CollectResult struct {
	Cases       []TestResult          `json:"cases,omitempty"`
	Containers  []TestContainerResult `json:"containers,omitempty"`
	Diagnostics []Diagnostic          `json:"diagnostics,omitempty"`
	// Uncacheable says why the action's result must not be stored, as its reports show (the tool
	// it ran declined to reuse its own answer, say): jkd stores nothing for that run; the result
	// still counts. Read after the action ran, not when a stored result replays.
	Uncacheable string `json:"uncacheable,omitempty"`
}

// ---- graph ----

// ExtractParams: graph/extract.
type ExtractParams struct {
	// Root is the root of the workspace the files belong to (as member/read's).
	Root   string `json:"root"`
	Token  string `json:"token,omitempty"`
	Tier   string `json:"tier"` // syntactic, exact
	Member string `json:"member,omitempty"`
	// Files are the files to answer for. An exact answer may also cover files its compile reads
	// that are not among them (the project's ignore files name them, or they are in a directory
	// jkd does not walk). With facts, jkd holds the file from then on, and asks about it, for as
	// long as the answers give it facts; with a fragment of no facts, it counts it as unread.
	Files []string `json:"files"`
	// Env is the asker's environment (the client that asked, or the build after which the
	// graph refreshes) as far as the descriptor's GraphSupport.Env (else PlanEnv) asks for it:
	// the pack runs its tools in it, as a plan does in the job's.
	Env map[string]string `json:"env,omitempty"`
	// Quick asks for the facts the pack can give soonest (exact tier: those of the files a build
	// on this machine compiles, whose compiled state it can read), leaving the rest for a later
	// call without it; the result says Partial when it left files. A pack may ignore it.
	Quick bool `json:"quick,omitempty"`
	// Background: no question asked for this call (jkd's refresh after a build). The pack answers
	// from what the builds compiled and may leave out what only a cold compile would read (exact
	// tier: modules nested in the member's tree that are not members, which no build compiles),
	// saying Partial; a call without it answers them. A pack may ignore it.
	Background bool `json:"background,omitempty"`
	// Held are the digests (SHA-256 of the bytes, hex) of the fragments of the member's last
	// answer from this pack that jkd holds, each still current for every file it covers: the pack
	// may answer such a fragment, when its own is the same bytes, by its digest (ExtractResult's
	// Same) rather than the bytes. A pack may ignore it.
	Held []string `json:"held,omitempty"`
	// HeldBases are the fragments of Held whose files the pack's answers said what they were read
	// from (ExtractResult.Bases), by that basis: the pack may answer one by its digest without
	// reading the file again where it can show that the file's facts are the same now as under the
	// basis (nothing they depend on changed since). jkd leaves out a file it holds problems for (a
	// diagnostic located in it), whose problems an answer by digest would drop. A pack may ignore it.
	HeldBases []HeldBasis `json:"heldBases,omitempty"`
	// Tables and RootTables are the member's and the workspace root's manifest tables for this
	// pack, as member/read's: the pack reads the files the way the member's builds do (build
	// tags, flags), whether or not a plan read the member first.
	Tables     json.RawMessage `json:"tables,omitempty"`
	RootTables json.RawMessage `json:"rootTables,omitempty"`
	// Moves, when set, asks no facts: the pack answers the edits moving each From to its To needs
	// in the member's files (ExtractResult.Edits), from the compiler state its exact tier reads;
	// Files are then the paths moved. A pack whose rules say nothing of file moves
	// (RefactorRules.FileMoves) is not asked.
	Moves []PathMove `json:"moves,omitempty"`
	// MoveType, when set, asks no facts: the pack answers the change that moving a type to
	// another namespace needs (ExtractResult's Edits, Moves, Creates and Deletes), from the
	// compiler state its exact tier reads; Files are then the type's file. Only a pack whose
	// rules say typeMoves is asked.
	MoveType *TypeMove `json:"moveType,omitempty"`
	// Prove, when set, asks no facts: a refactoring wrote this change to the member's files, and
	// the pack answers whether the tree after it holds as the tree before did (ExtractResult.Proof),
	// comparing with the compiler state of its last answer for the member, which was the tree
	// before; Files are the paths the change edited and moved. Only a pack whose rules say it
	// proves (RefactorRules.Proves) is asked.
	Prove *Change `json:"prove,omitempty"`
	// Identity, when set, asks no facts: the pack answers the identity of the exact facts a pass
	// under Env would read (ExtractResult.Identity): equal for two environments its tools resolve
	// to the same settings. Files may be empty. Sent only to a pack whose descriptor says
	// envIdentity.
	Identity bool `json:"identity,omitempty"`
}

// FactBasis is what the facts of some files of an answer were read from (ExtractResult.Bases).
type FactBasis struct {
	// ID is the pack's identity of the basis: opaque to jkd, equal only for equal inputs.
	ID string `json:"id"`
	// Files are the answer's files read under it (workspace-relative, slash-separated).
	Files []string `json:"files"`
}

// HeldBasis is fragments jkd holds that an answer read under one basis (ExtractParams.HeldBases).
type HeldBasis struct {
	// ID is the basis's identity, as the pack named it (FactBasis.ID).
	ID string `json:"id"`
	// Files are the files held under it: each file's path to the digest of the fragment holding
	// its facts (SHA-256 of the bytes, hex; one of Held).
	Files map[string]string `json:"files"`
}

// Change is what a refactoring wrote: its edits (by the path each file had before any move) and
// its file moves.
type Change struct {
	Edits []SpanEdit `json:"edits,omitempty"`
	Moves []PathMove `json:"moves,omitempty"`
}

// Proof is a pack's answer to a call with Prove.
type Proof struct {
	// Verdict is "proven" (the tree after the change holds as the tree before did), "refuted" (it
	// does not: Why says where) or "unknown" (the pack cannot tell: Why says why; jkd proves the
	// change another way).
	Verdict string `json:"verdict"`
	// Said is what a proven change was proven by, one clause for the answer ("the project
	// type-checks: 99 files checked again, no new error").
	Said string `json:"said,omitempty"`
	Why  string `json:"why,omitempty"`
	// Errors are a refuted change's new errors, each at its place in the tree after the change
	// (Location.File workspace-relative, a 1-based byte column): jkd edits a use it knows by name
	// only where one of them points at it.
	Errors []Diagnostic `json:"errors,omitempty"`
}

// Proof verdicts.
const (
	ProofProven  = "proven"
	ProofRefuted = "refuted"
	ProofUnknown = "unknown"
)

// TypeMove asks the change that moves the type Symbol (its graph id; declared in File, a
// workspace-relative path) to To, the qualified name the rename gave ("stock.Inventory"), which
// the pack reads in its language's terms.
type TypeMove struct {
	Symbol string `json:"symbol"`
	File   string `json:"file"`
	To     string `json:"to"`
}

// Spelling is a name as text writes it, before and after a change.
type Spelling struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// NewFile is a file a change writes new: its workspace-relative, slash-separated path and text.
type NewFile struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

// PathMove is a file or directory moved: workspace-relative, slash-separated paths.
type PathMove struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// SpanEdit replaces Old, from Line:Col up to EndLine:EndCol (1-based; columns count bytes) of
// the file at Path (workspace-relative, slash-separated, as it is before any move), with New.
type SpanEdit struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	EndLine int    `json:"endLine"`
	EndCol  int    `json:"endCol"`
	Old     string `json:"old"`
	New     string `json:"new"`
}

// ExtractResult carries graph fact fragments. Each fragment is one extractor's facts for one file
// or compilation unit, in graph-fragment.schema.json's form (a copy of internal/graph's schema);
// it travels raw so this package does not depend on the graph model. Package protocol/graphwire
// decodes it into internal/graph's Fragment, validating it.
type ExtractResult struct {
	Fragments   []json.RawMessage `json:"fragments,omitempty"`
	Diagnostics []Diagnostic      `json:"diagnostics,omitempty"`
	// Partial: a Quick or Background call left files out; a call without them answers them.
	Partial bool `json:"partial,omitempty"`
	// Same are digests of the call's Held: fragments of this answer that are, byte for byte, ones
	// jkd holds, not sent again.
	Same []string `json:"same,omitempty"`
	// Bases say what the facts of the files this answer covers (by fragment or by digest) were read
	// from, where the pack can name it: an identity the pack makes of everything those facts
	// depend on (every file its compiler read, with its content, its settings, the compiler and the
	// pack's own extractor), so that equal identities mean equal facts. jkd hands each file's back
	// with its fragment (ExtractParams.HeldBases). A pack may leave it out.
	Bases []FactBasis `json:"bases,omitempty"`
	// Beside are the workspace files this answer was read from that no source tree holds, though a
	// change of one changes the facts: what a build of another member writes and this member's
	// compiler reads (declarations of a sibling package), there or yet to be written. jkd asks for
	// the member's facts again once one of them changes, comes or goes.
	Beside []string `json:"beside,omitempty"`
	// Edits answer a call with Moves or MoveType: every edit the change needs, none for a file
	// that needs none.
	Edits []SpanEdit `json:"edits,omitempty"`
	// Moves, Creates and Deletes answer a call with MoveType, beside its Edits (which name each
	// file by its path before any move): the files it moves whole, the files it writes new, and
	// the files it leaves with nothing to declare, deleted.
	Moves   []PathMove `json:"moves,omitempty"`
	Creates []NewFile  `json:"creates,omitempty"`
	Deletes []string   `json:"deletes,omitempty"`
	// Notes answer a call with MoveType: lines for the answer, saying what moved with the type. To one
	// with Moves they are what names a moved file and was not edited, each a clause that begins with
	// its place (file:line): the answer lists them as not done.
	Notes []string `json:"notes,omitempty"`
	// Spellings answer a call with MoveType: the moved type's name as text may write it where no
	// compiler reads it (a qualified name in a string, a configuration file, a resource's path),
	// each old spelling with its new one. jkd lists every one left in the workspace's files after
	// the change as a candidate, applied with also, as a rename lists the name's other uses.
	Spellings []Spelling `json:"spellings,omitempty"`
	// Proof answers a call with Prove.
	Proof *Proof `json:"proof,omitempty"`
	// Retire, from a worker (worker/extract): it answered nothing, for a tool it had loaded was
	// replaced on disk since and it cannot load another in its place. jkd ends it and asks a fresh
	// one.
	Retire bool `json:"retire,omitempty"`
	// Identity answers a call with Identity: an opaque string, equal exactly when the exact facts
	// read under the two environments would be.
	Identity string `json:"identity,omitempty"`
}
