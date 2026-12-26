package protocol

import "fmt"

// ---- the workspace's and the machine's housekeeping (client → jkd) ----
//
// These methods answer what a user asks of jkd around a build, in any language: clean a
// workspace's outputs, see and clear the caches, manage toolchains, say why a step ran, and name
// what a change affects. None names a language: a toolchain is a kind and an identity, a step a
// member and a step id, a test a member and a container.

// CleanParams: workspace/clean removes a workspace's build outputs.
type CleanParams struct {
	// Dir is the project; Members narrows it (empty: the whole workspace's output tree).
	Dir     string   `json:"dir"`
	Members []string `json:"members,omitempty"`
	// DryRun names what would go and removes nothing.
	DryRun bool `json:"dryRun,omitempty"`
}

// CleanResult is what went (or, dry, would go).
type CleanResult struct {
	Root    string        `json:"root"`
	Removed []CleanedPath `json:"removed,omitempty"`
	Bytes   int64         `json:"bytes"`
	// Note says what was kept, or why nothing was removed.
	Note string `json:"note,omitempty"`
}

// CleanedPath is one directory or file removed.
type CleanedPath struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Files int64  `json:"files"`
}

// StorageParams: storage/usage measures jkd's state under the jk home.
type StorageParams struct {
	// Parts limits the answer to these parts (empty: all).
	Parts []string `json:"parts,omitempty"`
}

// StorageResult is each part of the jk home with its size, and the cache's account.
type StorageResult struct {
	Home  string        `json:"home"`
	Parts []StoragePart `json:"parts"`
	Bytes int64         `json:"bytes"`
	Cache CacheAccount  `json:"cache"`
}

// StoragePart is one part of the jk home: cache, actions, packages, toolchains, journal, …
type StoragePart struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Files int64  `json:"files"`
	// What the part holds, in a few words.
	What string `json:"what,omitempty"`
	// Cache: the part is cache (jk can build or download it again): it counts against the
	// limit and the retention pass may take it. A file linked into two parts counts in the first.
	Cache bool `json:"cache,omitempty"`
	// ReclaimableBytes is what of the git dependencies' part the limit may take now: not used within
	// a day. The other parts do not say.
	ReclaimableBytes int64 `json:"reclaimableBytes,omitempty"`
}

// CacheAccount is the cache against its limit: what the cache parts hold, the limit and where it
// came from, the volume holding the home, and the last retention pass.
type CacheAccount struct {
	// Bytes is the files' sizes, which the limit bounds; DiskBytes the space they take on the
	// volume (allocated blocks, on unix: more than Bytes for many small files).
	Bytes      int64 `json:"bytes"`
	DiskBytes  int64 `json:"diskBytes"`
	LimitBytes int64 `json:"limitBytes"`
	// LimitSource is env (JK_MAX_CACHE_SIZE_GB), config ([cache] max-size-gb), volume (2% of
	// it, within 4–16 GiB) or floor (the volume could not be read); LimitFrom says it in words.
	LimitSource string `json:"limitSource"`
	LimitFrom   string `json:"limitFrom"`
	// LimitProblem says a setting that was not a positive number of GiB, ignored for the next
	// source in line.
	LimitProblem string `json:"limitProblem,omitempty"`
	// The volume holding the home, as its user sees it (0: it could not be read); LowSpace when
	// its free space is under LowBelowBytes, and the cache is kept under half the limit.
	VolumeBytes   int64 `json:"volumeBytes,omitempty"`
	FreeBytes     int64 `json:"freeBytes,omitempty"`
	LowBelowBytes int64 `json:"lowBelowBytes,omitempty"`
	LowSpace      bool  `json:"lowSpace,omitempty"`
	// Unmanaged are cache parts a link takes out of the home: not counted, never pruned.
	Unmanaged []string `json:"unmanaged,omitempty"`
	// LastPass is the last retention pass (absent: none yet).
	LastPass *CachePass `json:"lastPass,omitempty"`
}

// CachePass is what one retention pass did.
type CachePass struct {
	At     int64 `json:"at"` // Unix ms
	TookMs int64 `json:"tookMs"`
	// Why: daily, size (the cache grew a quarter past its limit), low-space or asked.
	Why        string `json:"why"`
	FreedBytes int64  `json:"freedBytes"`
	// CacheBytes is what the cache held after it; TargetBytes what it pruned to (the limit, or
	// half of it on a low volume).
	CacheBytes  int64       `json:"cacheBytes"`
	TargetBytes int64       `json:"targetBytes"`
	Tiers       []CacheTier `json:"tiers,omitempty"`
	// Unmet says why the pass left the cache over its target (what it could not take); absent
	// when it met it.
	Unmet string `json:"unmet,omitempty"`
}

// CacheTier is what the limit took from one tier (heavy, actions, go, packages, plan, git, graph,
// toolchains, in that order); the windows' removals are not in it.
type CacheTier struct {
	Name    string `json:"name"`
	Entries int    `json:"entries"`
	Bytes   int64  `json:"bytes"`
}

// StorageCleanParams: storage/clean runs the cache's retention pass now: what no record, index or
// laid-down package still holds goes, the windows run, and the cache is pruned to its limit. It is
// safe beside running jobs. Emptying the caches outright is the client's (it stops the daemon
// first).
type StorageCleanParams struct {
	// OlderThanDays evicts action records unused for this many days (0: the default window).
	OlderThanDays int  `json:"olderThanDays,omitempty"`
	DryRun        bool `json:"dryRun,omitempty"`
}

// StorageCleanResult is the space before and after, and what the pass did.
type StorageCleanResult struct {
	Before int64    `json:"before"`
	After  int64    `json:"after"`
	Freed  int64    `json:"freed"`
	Notes  []string `json:"notes,omitempty"`
}

// ToolchainsParams: toolchains/list, toolchains/install, toolchains/uninstall,
// toolchains/verify and toolchains/pin.
type ToolchainsParams struct {
	// Kind is a toolchain kind a pack declares (empty on list: every kind).
	Kind string `json:"kind,omitempty"`
	// Request is what to install, pin or uninstall: a version or range the kind's requirement
	// syntax reads (25, 1.25, lts, >=21), or an identity (temurin-25.0.1).
	Request string `json:"request,omitempty"`
	// Dir is the project: pin writes its lock; list shows its pins and what its members bind.
	Dir string `json:"dir,omitempty"`
	// Discover lists the installs found on the machine as well as jk's store.
	Discover bool `json:"discover,omitempty"`
	// Exact: a pin that binds (the identity, nothing else; else a preference); an install of the
	// request as written, for which a newer install does not serve.
	Exact bool `json:"exact,omitempty"`
	// Members the pin is for (empty: every member asking for the kind).
	Members []string `json:"members,omitempty"`
	// Remove: toolchains/pin drops the kind's pins instead.
	Remove bool `json:"remove,omitempty"`
	// Activate: toolchains/list also answers the environment the project's toolchains give a
	// shell (installed ones only, its pins honoured; the member at Dir first).
	Activate bool `json:"activate,omitempty"`
	Offline  bool `json:"offline,omitempty"`
	// Env is the asker's environment (jk sends its own): discovery reads the kinds' home
	// variables (JAVA_HOME, say) from it as from a job's, so an install only the caller's shell
	// names is listed, installed-already, pinned and activated as the build that used it saw it.
	// Without one, only jkd's minimal environment is read.
	Env map[string]string `json:"env,omitempty"`
}

// ToolchainsResult answers each toolchains/* call.
type ToolchainsResult struct {
	Kinds    []string           `json:"kinds,omitempty"`
	Installs []ToolchainInstall `json:"installs,omitempty"`
	// Refused are the homes the kinds' variables name that are no install (list with discover).
	Refused []ToolchainRefused `json:"refused,omitempty"`
	// Pins are the project's lock pins (list, pin).
	Pins []ToolchainPinRow `json:"pins,omitempty"`
	// Changed: install placed a new install, uninstall removed one, pin rewrote the lock.
	Changed bool     `json:"changed,omitempty"`
	Notes   []string `json:"notes,omitempty"`
	// Env is the activation asked for (list with activate).
	Env *ToolchainEnv `json:"env,omitempty"`
}

// ToolchainEnv is what a project's toolchains give a shell: directories in front of PATH,
// variables set and removed.
type ToolchainEnv struct {
	Path  []string          `json:"path,omitempty"`
	Set   map[string]string `json:"set,omitempty"`
	Unset []string          `json:"unset,omitempty"`
	// Toolchains are the installs it activates.
	Toolchains []string `json:"toolchains,omitempty"`
}

// ToolchainInstall is one install jkd knows.
type ToolchainInstall struct {
	Toolchain string `json:"toolchain"`
	Kind      string `json:"kind"`
	Identity  string `json:"identity"`
	Version   string `json:"version"`
	Vendor    string `json:"vendor,omitempty"`
	Home      string `json:"home"`
	// Features are the kind's features it has.
	Features []string `json:"features,omitempty"`
	// Managed: in jk's store (installable, uninstallable); else found on the machine.
	Managed bool   `json:"managed"`
	Source  string `json:"source,omitempty"`
	// Problem is what verify found wrong ("" fine).
	Problem string `json:"problem,omitempty"`
	// Verified is set by verify on an install it checked.
	Verified bool `json:"verified,omitempty"`
}

// ToolchainRefused is a home a variable of the asker's or jkd's environment names for a kind that
// discovery passed over, and why.
type ToolchainRefused struct {
	Kind     string `json:"kind"`
	Variable string `json:"variable"`
	Home     string `json:"home"`
	Reason   string `json:"reason"`
}

func (r ToolchainRefused) String() string {
	return fmt.Sprintf("%s is %s, not a %s jk can use (%s)", r.Variable, r.Home, r.Kind, r.Reason)
}

// ToolchainPinRow is one lock pin.
type ToolchainPinRow struct {
	Kind      string   `json:"kind"`
	Toolchain string   `json:"toolchain"`
	Version   string   `json:"version,omitempty"`
	Vendor    string   `json:"vendor,omitempty"`
	Request   string   `json:"request,omitempty"`
	Exact     bool     `json:"exact,omitempty"`
	Members   []string `json:"members,omitempty"`
	// Problem is what verify found wrong with it.
	Problem string `json:"problem,omitempty"`
}

// ExplainParams: build/explain says why each step of a run ran or was a cache hit.
type ExplainParams struct {
	Dir string `json:"dir"`
	// Build is the run (0: the newest); Member and Step narrow the answer.
	Build  int64  `json:"build,omitempty"`
	Member string `json:"member,omitempty"`
	Step   string `json:"step,omitempty"`
	// All lists cache hits too (default: the steps that ran).
	All bool `json:"all,omitempty"`
	// Outputs lists every step (as All) with its stage and the outputs its record holds, each
	// by digest: what a rebuild is compared against (jk verify).
	Outputs bool `json:"outputs,omitempty"`
}

// ExplainResult is one run's steps with the reason each ran.
type ExplainResult struct {
	Build int64          `json:"build"`
	Verb  string         `json:"verb,omitempty"`
	Steps []ExplainedRun `json:"steps,omitempty"`
	// Counts by status: ran, cached, failed, skipped.
	Counts map[string]int `json:"counts,omitempty"`
	Note   string         `json:"note,omitempty"`
}

// ExplainedRun is one step and why it had to run.
type ExplainedRun struct {
	Member string `json:"member"`
	Step   string `json:"step"`
	Kind   string `json:"kind,omitempty"`
	Status string `json:"status"`
	Key    string `json:"key,omitempty"`
	// Reason is one line: "cache hit", "first run", "inputs changed", "not cacheable", …
	Reason string `json:"reason"`
	// Since is the earlier run compared against (0: none).
	Since int64 `json:"since,omitempty"`
	// Changes are the keyed tokens that differ from that run's record, each "name: was → now".
	Changes []KeyChange `json:"changes,omitempty"`
	// More counts changes past the answer's cap.
	More       int   `json:"more,omitempty"`
	DurationMs int64 `json:"durationMs,omitempty"`
	// Stage is the step kind's stage as its pack declares it (with Outputs).
	Stage string `json:"stage,omitempty"`
	// Outputs are the step's outputs from its record, by name (with Outputs).
	Outputs []StepOutput `json:"outputs,omitempty"`
}

// StepOutput is one output of a step's record: a blob's digest and size, or a marker's value.
type StepOutput struct {
	Name   string `json:"name"`
	Digest string `json:"digest,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Marker string `json:"marker,omitempty"`
}

// KeyChange is one keyed token that moved: an input, a value, an environment variable, the
// toolchain or the producer. Was or Now is empty when the token was added or removed.
type KeyChange struct {
	Name string `json:"name"`
	Was  string `json:"was,omitempty"`
	Now  string `json:"now,omitempty"`
}

// AffectedParams: build/affected names what a change touches.
type AffectedParams struct {
	Dir string `json:"dir"`
	// Since is a revision of the project's version control (main, HEAD~1, a commit): the change
	// is what differs from it, committed or not. Files names the changed files instead.
	Since string   `json:"since,omitempty"`
	Files []string `json:"files,omitempty"`
}

// AffectedResult is the changed files, the members that hold them or depend on them, and the
// tests the code graph says reach the changed code.
type AffectedResult struct {
	Root    string           `json:"root"`
	Files   []string         `json:"files,omitempty"`
	Members []AffectedMember `json:"members,omitempty"`
	Tests   []AffectedTest   `json:"tests,omitempty"`
	// Everything: a change no member holds (the workspace manifest, the lock) affects every
	// member.
	Everything bool   `json:"everything,omitempty"`
	Note       string `json:"note,omitempty"`
	// Diagnostics warn of each member that could not be read: what it uses is not known, so any
	// change selects it.
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

// AffectedMember is one member a change reaches.
type AffectedMember struct {
	Member string `json:"member"`
	// Changed: the member holds changed files; else it depends on one that does (Via).
	Changed bool   `json:"changed,omitempty"`
	Via     string `json:"via,omitempty"`
}

// AffectedTest is one test file or container the graph links to the changed code.
type AffectedTest struct {
	Member string `json:"member,omitempty"`
	// Container is the test's container as test selection takes it (a class, a package, a file).
	Container string `json:"container"`
	File      string `json:"file,omitempty"`
	// Hops from the changed code (0: the test file itself changed).
	Hops int `json:"hops"`
}

// GroupParams: workspace/group reads the group root at Dir (a jk.toml with [workspaces]): the
// members a root verb runs, in the order the root lists them, and the excluded ones it leaves out.
type GroupParams struct {
	Dir string `json:"dir"`
	// Profile is the -p the user gave ("": none). One of the root's profiles adds the members its
	// include names back; any other is the members' own, passed on to each.
	Profile string `json:"profile,omitempty"`
	// Members are the -m names, member paths or names (empty: the default run).
	Members []string `json:"members,omitempty"`
}

// GroupResult is what a root verb runs.
type GroupResult struct {
	Root string `json:"root"`
	// RootProfile: Profile is one of the root's profiles, spent on the selection; the members'
	// jobs do not get it.
	RootProfile bool `json:"rootProfile,omitempty"`
	// Run is the members to run, each its own job, in this order.
	Run []GroupMember `json:"run,omitempty"`
	// Skipped is the excluded members the selection leaves out, each with its reason.
	Skipped []GroupMember `json:"skipped,omitempty"`
}

// GroupMember is one member of a group root.
type GroupMember struct {
	// Path is the member's directory relative to the root, "/"-separated; Dir is it absolute.
	Path string `json:"path"`
	Dir  string `json:"dir"`
	// Name is the name its jk.toml gives ("": none).
	Name string `json:"name,omitempty"`
	// ExcludedBecause is the reason the root's exclude gives ("": the default run includes it);
	// IncludedBy is the root profile whose include adds it back ("": none).
	ExcludedBecause string `json:"excludedBecause,omitempty"`
	IncludedBy      string `json:"includedBy,omitempty"`
}
