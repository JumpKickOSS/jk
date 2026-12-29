package protocol

// The graph family of the client contract (schema/client-graph.schema.json): questions about the
// code graph jkd keeps per workspace (internal/graph, internal/graphsvc). Each answer is
// structured (symbols, sites, coverage, an honest complete flag) and carries the same text
// rendering the MCP tools give, cut to the caller's token budget. Package protocol does not
// import the graph model; these are its wire form.

// GraphSymbol is a node of the graph as an answer names it: a symbol, an anchor or a file.
type GraphSymbol struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Kind is a declaration's kind (function, type, method, …), or the node type for anchors
	// ("anchor") and files ("file"); absent for a symbol no workspace file declares.
	Kind string `json:"kind,omitempty"`
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
}

// GraphSite is one use, at a location.
type GraphSite struct {
	File   string `json:"file"`
	Line   int    `json:"line,omitempty"`
	Col    int    `json:"col,omitempty"`
	Target string `json:"target"`           // the id of the symbol or anchor used
	Holder string `json:"holder,omitempty"` // the id of the declaration the use is in
	Rel    string `json:"rel"`
	Grade  string `json:"grade"` // bound, declared, inferred, ambiguous
	// How is how a use that does not write the name makes it: positional, converted, promoted,
	// counted, repeated.
	How string `json:"how,omitempty"`
}

// GraphStringUse is a place in a string literal that names a symbol.
type GraphStringUse struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Col    int    `json:"col"`
	Target string `json:"target"` // the id of the symbol named
}

// GraphPlace is a line of a file.
type GraphPlace struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

// GraphCoverage is how the files an answer depends on were read.
type GraphCoverage struct {
	Files     int `json:"files"`
	Syntactic int `json:"syntactic,omitempty"` // read by a parser only, no type checker
	Partial   int `json:"partial,omitempty"`   // not read to the end, or the type checker reported problems
	// Unread files could hold an answer's edges but nothing read them: the graph's walk left them
	// out (a .gitignore names them, they are over the size bound). Counted in Files.
	Unread int `json:"unread,omitempty"`
	// Unsearched text files of the tree the answer did not search, which are no code: no graph
	// extractor reads their kind, or they are over the size bound. Not counted in Files.
	Unsearched int `json:"unsearched,omitempty"`
	// NoBuild files are code no build compiles (outside every source root their member's pack
	// named: resources that are source text), read by a parser only and never to be exact.
	// Counted in Files, not in Syntactic: they do not keep an answer from being complete.
	NoBuild int `json:"noBuild,omitempty"`
	// Outline files are those the answer rests on that only the outline tier read (declarations
	// and structure with line ranges, read by a file format's scanner, no references). Counted in
	// Files.
	Outline int `json:"outline,omitempty"`
}

// GraphTally counts the edges an answer rests on by grade.
type GraphTally struct {
	Bound     int `json:"bound,omitempty"`
	Declared  int `json:"declared,omitempty"`
	Inferred  int `json:"inferred,omitempty"`
	Ambiguous int `json:"ambiguous,omitempty"`
}

// GraphPass is an exact pass that has not landed yet: until it does, the files it will read
// answer from syntactic facts.
type GraphPass struct {
	Member string `json:"member"`
	// Running: started (else queued behind another member's pass).
	Running   bool  `json:"running,omitempty"`
	ElapsedMs int64 `json:"elapsedMs,omitempty"`
	// ExpectedMs is how long it should take, from the member's last pass of the same kind;
	// absent when there is no earlier pass to estimate from.
	ExpectedMs int64 `json:"expectedMs,omitempty"`
	// First: no exact pass of this member ever landed.
	First bool `json:"first,omitempty"`
}

// GraphAnswerTier is what every graph question's answer says about the facts it rests on.
type GraphAnswerTier struct {
	// Tier: exact (type-checked facts for the current content of every member with an exact
	// tier), mixed (some files answer from syntactic or outline facts: changed since the last
	// exact pass, a pass failed, or no code), syntactic (no exact facts: none landed yet, or no
	// pack offers them) or outline (every file the answer rests on was read by a file format's
	// scanner only: declarations and structure, no references).
	Tier string `json:"tier,omitempty"`
	// Passes are the exact passes pending, with their progress.
	Passes []GraphPass `json:"passes,omitempty"`
	// AskAgainMs is when asking again should give the type-checked answer (every pending pass
	// expected to have landed); absent when no pass is pending or one has no estimate.
	AskAgainMs int64 `json:"askAgainMs,omitempty"`
	// MemoryWaitMs is how long the question's refresh waited for its turn under the graphs'
	// memory budget (another workspace's heavy refresh or pass held it); absent when it did not.
	MemoryWaitMs int64 `json:"memoryWaitMs,omitempty"`
	// Lead is said before the answer (its text leads with it): what keeps it from the facts it
	// is about to have, such as a compile still running for its changed files, whose rows match
	// by name until it lands; absent for none.
	Lead string `json:"lead,omitempty"`
}

// GraphUsagesParams: graph/usages (client → jkd).
type GraphUsagesParams struct {
	Dir    string `json:"dir"`
	Query  string `json:"query"`
	Budget int    `json:"budget,omitempty"`
	// Env is the asker's environment (jk sends its own): the exact passes this question starts
	// or needs run in it, as far as each pack asks. Without one, the environment of the
	// workspace's last question or build that sent one, else jkd's minimal one.
	Env map[string]string `json:"env,omitempty"`
	// Fresh false answers from the facts as they are. Absent or true, jkd first compiles the
	// members whose files changed since their build and that the question touches (no tests
	// run), waiting a short budget: inside it the answer is exact and says what was built, past
	// it the answer is the earlier facts' and the compile goes on; a failed compile's errors come
	// with the answer.
	Fresh *bool `json:"fresh,omitempty"`
}

// GraphUsagesResult answers graph/usages.
type GraphUsagesResult struct {
	Query   string        `json:"query"`
	Targets []GraphSymbol `json:"targets,omitempty"`
	// Implements are the methods the targets implement or override, one with no file declared
	// outside the workspace: what calls one of them may run the target, and without the target, or
	// with it renamed, its type no longer satisfies the interface, which a check made at run time
	// does not say.
	Implements []GraphSymbol `json:"implements,omitempty"`
	Sites      []GraphSite   `json:"sites,omitempty"`
	// Strings are, for types no code uses, the strings of the code that name one (at most 40):
	// reflection, configuration or a message, which nothing checks.
	Strings []GraphStringUse `json:"strings,omitempty"`
	// Elsewhere are the lines that write the target's name, or the file's path, in code no
	// extractor reads (a page's script, another format's component): each may be a use, and the
	// answer is not complete.
	Elsewhere []GraphPlace  `json:"elsewhere,omitempty"`
	Closest   []GraphSymbol `json:"closest,omitempty"`
	Tally     GraphTally    `json:"tally"`
	// Verified counts the sites where a use is bound or declared; Unverified those matched by
	// name only (inferred or ambiguous).
	Verified   int           `json:"verified"`
	Unverified int           `json:"unverified"`
	Coverage   GraphCoverage `json:"coverage"`
	Complete   bool          `json:"complete"`
	// Completeness is the answer's completeness line, whatever the budget cut from Text:
	// "Complete: …" or "Not complete: …" with why (the files without type-checked facts, by
	// name; those no build compiles; the matches by name).
	Completeness string `json:"completeness,omitempty"`
	Text         string `json:"text"`
	Note         string `json:"note,omitempty"`
	GraphAnswerTier
}

// GraphCompleteLine begins the completeness line of a graph answer's Text that is complete
// ("Complete: a type checker read every file …"); an incomplete one begins "Not complete: ".
// A person's terminal leaves the complete one out (the client prints it under -v); agents read
// it in Text.
const GraphCompleteLine = "Complete: "

// GraphSearchedLine begins the last line of a graph answer about uses: what it searched and what
// it did not. A person's terminal leaves it out with a complete answer's completeness line.
const GraphSearchedLine = "Searched: "

// GraphFindParams: graph/find (client → jkd).
type GraphFindParams struct {
	Dir     string   `json:"dir"`
	Pattern string   `json:"pattern"`
	Kinds   []string `json:"kinds,omitempty"`
	Budget  int      `json:"budget,omitempty"`
	// Env is the asker's environment (jk sends its own): the exact passes this question starts
	// or needs run in it, as far as each pack asks. Without one, the environment of the
	// workspace's last question or build that sent one, else jkd's minimal one.
	Env map[string]string `json:"env,omitempty"`
	// Fresh false answers from the facts as they are. Absent or true, jkd first compiles the
	// members whose files changed since their build and that the question touches (no tests
	// run), waiting a short budget: inside it the answer is exact and says what was built, past
	// it the answer is the earlier facts' and the compile goes on; a failed compile's errors come
	// with the answer.
	Fresh *bool `json:"fresh,omitempty"`
}

// GraphFindResult answers graph/find.
type GraphFindResult struct {
	Pattern  string        `json:"pattern"`
	Decls    []GraphSymbol `json:"decls,omitempty"`
	Anchors  []GraphSymbol `json:"anchors,omitempty"`
	Coverage GraphCoverage `json:"coverage"`
	Complete bool          `json:"complete"`
	// Completeness is as GraphUsagesResult's.
	Completeness string `json:"completeness,omitempty"`
	Text         string `json:"text"`
	Note         string `json:"note,omitempty"`
	GraphAnswerTier
}

// GraphOutlineParams: graph/outline (client → jkd); File is workspace-relative or absolute.
type GraphOutlineParams struct {
	Dir    string `json:"dir"`
	File   string `json:"file"`
	Budget int    `json:"budget,omitempty"`
	// Env is the asker's environment (jk sends its own): the exact passes this question starts
	// or needs run in it, as far as each pack asks. Without one, the environment of the
	// workspace's last question or build that sent one, else jkd's minimal one.
	Env map[string]string `json:"env,omitempty"`
	// Fresh false answers from the facts as they are. Absent or true, jkd first compiles the
	// members whose files changed since their build and that the question touches (no tests
	// run), waiting a short budget: inside it the answer is exact and says what was built, past
	// it the answer is the earlier facts' and the compile goes on; a failed compile's errors come
	// with the answer.
	Fresh *bool `json:"fresh,omitempty"`
}

// GraphOutlineRow is one declaration of a file's outline.
type GraphOutlineRow struct {
	Symbol GraphSymbol `json:"symbol"`
	Depth  int         `json:"depth,omitempty"`
}

// GraphOutlineResult answers graph/outline.
type GraphOutlineResult struct {
	File     string            `json:"file"`
	Found    bool              `json:"found"`
	Rows     []GraphOutlineRow `json:"rows,omitempty"`
	Anchors  []GraphSymbol     `json:"anchors,omitempty"`
	Coverage GraphCoverage     `json:"coverage"`
	Complete bool              `json:"complete"`
	// Completeness is as GraphUsagesResult's.
	Completeness string `json:"completeness,omitempty"`
	Text         string `json:"text"`
	Note         string `json:"note,omitempty"`
	GraphAnswerTier
}

// GraphImpactParams: graph/impact (client → jkd).
type GraphImpactParams struct {
	Dir     string   `json:"dir"`
	Query   []string `json:"query"`
	MaxHops int      `json:"maxHops,omitempty"`
	Budget  int      `json:"budget,omitempty"`
	// Env is the asker's environment (jk sends its own): the exact passes this question starts
	// or needs run in it, as far as each pack asks. Without one, the environment of the
	// workspace's last question or build that sent one, else jkd's minimal one.
	Env map[string]string `json:"env,omitempty"`
	// Fresh false answers from the facts as they are. Absent or true, jkd first compiles the
	// members whose files changed since their build and that the question touches (no tests
	// run), waiting a short budget: inside it the answer is exact and says what was built, past
	// it the answer is the earlier facts' and the compile goes on; a failed compile's errors come
	// with the answer.
	Fresh *bool `json:"fresh,omitempty"`
}

// GraphDependent is one node a change reaches.
type GraphDependent struct {
	Symbol GraphSymbol `json:"symbol"`
	Hops   int         `json:"hops"`
	Grade  string      `json:"grade"`
	Via    string      `json:"via,omitempty"`
}

// GraphImpactResult answers graph/impact.
type GraphImpactResult struct {
	Seeds      []GraphSymbol    `json:"seeds,omitempty"`
	Dependents []GraphDependent `json:"dependents,omitempty"`
	Cut        bool             `json:"cut,omitempty"`
	Tally      GraphTally       `json:"tally"`
	Coverage   GraphCoverage    `json:"coverage"`
	Complete   bool             `json:"complete"`
	// Completeness is as GraphUsagesResult's.
	Completeness string `json:"completeness,omitempty"`
	Text         string `json:"text"`
	Note         string `json:"note,omitempty"`
	GraphAnswerTier
}

// GraphStatusParams: graph/status (client → jkd).
type GraphStatusParams struct {
	Dir string `json:"dir"`
	// Refresh brings the graph up to date first (indexing it when there is none).
	Refresh bool `json:"refresh,omitempty"`
	// Env is the asker's environment (jk sends its own): the exact passes this question starts
	// or needs run in it, as far as each pack asks. Without one, the environment of the
	// workspace's last question or build that sent one, else jkd's minimal one.
	Env map[string]string `json:"env,omitempty"`
}

// GraphMemberStatus is one member's exact tier.
type GraphMemberStatus struct {
	Member string   `json:"member"`
	Packs  []string `json:"packs,omitempty"`
	// Exact is true when the member's pack supplied exact facts on the last refresh.
	Exact bool   `json:"exact"`
	Note  string `json:"note,omitempty"`
	// Pass is the member's pending exact pass, if any.
	Pass *GraphPass `json:"pass,omitempty"`
}

// GraphStatusResult answers graph/status.
type GraphStatusResult struct {
	Workspace string `json:"workspace"`
	// State: none (never indexed), ready.
	State          string `json:"state"`
	Files          int    `json:"files,omitempty"`
	ExactFiles     int    `json:"exactFiles,omitempty"`
	SyntacticFiles int    `json:"syntacticFiles,omitempty"`
	// OutlineFiles were read by the outline tier only (a file format's scanner: declarations and
	// structure, no references); not in SyntacticFiles.
	OutlineFiles int `json:"outlineFiles,omitempty"`
	PartialFiles int `json:"partialFiles,omitempty"`
	// StoppedFiles are those of PartialFiles whose parse a limit stopped, in path order: what they
	// hold is missing from answers until a later parse reads them whole.
	StoppedFiles []string            `json:"stoppedFiles,omitempty"`
	Nodes        int                 `json:"nodes,omitempty"`
	Edges        int                 `json:"edges,omitempty"`
	Members      []GraphMemberStatus `json:"members,omitempty"`
	IndexedAt    int64               `json:"indexedAt,omitempty"`
	RefreshedAt  int64               `json:"refreshedAt,omitempty"`
	IndexMs      int64               `json:"indexMs,omitempty"`
	RefreshMs    int64               `json:"refreshMs,omitempty"`
	SnapshotPath string              `json:"snapshotPath,omitempty"`
	Note         string              `json:"note,omitempty"`
	// Tier is what the code files' facts are now: exact when every one a type checker here reads
	// has the checker's for its current content and no pass is pending or failed, syntactic when
	// none has, else mixed; absent before the first index. SyntacticFiles beside exact are files no
	// build compiles, or of a language no checker of the workspace reads.
	Tier string `json:"tier,omitempty"`
	// Active says the workspace is graph-active: a graph question, a refactoring or an agent's
	// MCP session used its graph lately. Only then do builds refresh it and name what an edit
	// left stale, and its facts come from a remote cache. ActiveUntil (Unix milliseconds) is when
	// its graph is deleted unless used again.
	Active      bool  `json:"active,omitempty"`
	ActiveUntil int64 `json:"activeUntil,omitempty"`
}
