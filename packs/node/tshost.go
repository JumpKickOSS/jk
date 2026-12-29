package nodepack

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/protocol"
)

// The TypeScript host: a Node process per workspace, on the member's bound Node, holding each
// tsconfig project's compiler and last program so the next check after an edit is incremental
// (tshost/host.cjs; docs/design/typescript.md, section 4). jkd runs it as the pool PoolTS: it
// starts it on the first check, leases, trims and idles it out, runs a check again on twice the
// heap when it dies of its heap limit, and once on a fresh process when it dies otherwise.

// PoolTS is the TypeScript host's worker pool.
const PoolTS = "ts"

// tsHostCeiling is the most the host's ceiling is (--max-old-space-size, GOMEMLIMIT for a native
// compiler it starts): generous, since it reserves nothing by itself (the reservation is the
// remembered peak, or on a first run the check's estimate, tsCheckEstimate); on a machine whose
// budget is less than twice that, half the budget (tsCeiling). Measured: nest's 1,841 files peak
// at 2.0-2.5 GiB.
const tsHostCeiling = 4 << 30

// tsCeiling is the host's ceiling under a daemon whose workers may use budget bytes: tsHostCeiling,
// or half the budget when that is less (the ledger refuses a ceiling past twice its budget, and
// holds every ceiling together under that), never under tsHostMin. A death of the heap limit
// doubles it from there.
func tsCeiling(budget int64) int64 {
	if budget <= 0 {
		return tsHostCeiling
	}
	return max(tsHostMin, min(tsHostCeiling, budget/2))
}

// tsHostMin is the least it is started at: Node and the compiler's default library alone.
const tsHostMin = 256 << 20

// tsHostIdle is how long an idle host stays up: the Java host's, as the design says; a restart
// costs a program (0.5 s on a small project, seconds on nest), not a JVM's planning.
const tsHostIdle = 10 * 60 * 1000

// tsHostSlots are the checks one host accepts at once; it runs them one after another on its one
// thread (worker threads would hold a program each), so a workspace's checks queue in one process
// rather than starting a second.
const tsHostSlots = 4

//go:embed tshost/host.cjs
var tsHostSource string

//go:embed tshost/facts.cjs
var tsFactsSource string

//go:embed tshost/mocks.cjs
var tsMocksSource string

//go:embed tshost/contextual.cjs
var tsContextualSource string

//go:embed tshost/sources.cjs
var tsSourcesSource string

//go:embed tshost/native.cjs
var tsNativeSource string

//go:embed tshost/components.cjs
var tsComponentsSource string

//go:embed tshost/conventions.cjs
var tsConventionsSource string

//go:embed tshost/vue.cjs
var tsVueSource string

//go:embed tshost/move.cjs
var tsMoveSource string

//go:embed tshost/places.cjs
var tsPlacesSource string

//go:embed tshost/entries.cjs
var tsEntriesSource string

//go:embed tshost/proof.cjs
var tsProofSource string

// tsHostFiles are the host's program as it is written: its main file (the contract it speaks
// filled in) first, then the files it requires, by name.
func tsHostFiles() [][2]string {
	return [][2]string{
		{"host.cjs", strings.ReplaceAll(tsHostSource, "__JK_CONTRACT__", protocol.ContractVersion)},
		{"facts.cjs", tsFactsSource},
		{"contextual.cjs", tsContextualSource},
		{"mocks.cjs", tsMocksSource},
		{"sources.cjs", tsSourcesSource},
		{"native.cjs", tsNativeSource},
		{"components.cjs", tsComponentsSource},
		{"conventions.cjs", tsConventionsSource},
		{"vue.cjs", tsVueSource},
		{"move.cjs", tsMoveSource},
		{"entries.cjs", tsEntriesSource},
		{"places.cjs", tsPlacesSource},
		{"proof.cjs", tsProofSource},
	}
}

// tsHostScript is the host's digest over its files, which names their directory and keys the
// checks it answers.
func tsHostScript() (files [][2]string, digest string) {
	files = tsHostFiles()
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%s\x00%d\x00%s", f[0], len(f[1]), f[1])
	}
	return files, hex.EncodeToString(h.Sum(nil)[:8])
}

// writeTSHost writes the host's program under the pack's cache directory, where every daemon of
// this release finds the same files: <cache>/tshost/<digest>/host.cjs and the files beside it. It
// returns the main file's path.
func writeTSHost(cacheDir string) (string, error) {
	files, digest := tsHostScript()
	dir := filepath.Join(cacheDir, "tshost", digest)
	for _, f := range files {
		if err := writeIfChanged(dir, f[0], []byte(f[1])); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, files[0][0]), nil
}

// writeIfChanged writes body to dir/name unless it holds body already.
func writeIfChanged(dir, name string, body []byte) error {
	path := filepath.Join(dir, name)
	if b, err := os.ReadFile(path); err == nil && string(b) == string(body) {
		return nil
	}
	return cas.WriteFileAtomic(path, body, 0o600)
}

// tsHostLaunch is the pool's launch: the member's bound Node running the host's program at path,
// its heap capped at the ceiling jkd sizes it at, collections callable (worker/trim).
func tsHostLaunch(plat protocol.Platform, path string, budget int64) protocol.WorkerLaunch {
	return protocol.WorkerLaunch{
		Pool:      PoolTS,
		Argv:      []string{tool(plat, "node"), "--max-old-space-size=${memoryMiB}", "--expose-gc", path},
		Env:       map[string]string{"GOMEMLIMIT": "${memoryMiB}MiB"},
		Toolchain: Kind,
		Memory: protocol.MemorySpec{DefaultBytes: tsCeiling(budget), MinBytes: tsHostMin,
			OutOfMemory: &protocol.OutOfMemory{Lines: []string{"JavaScript heap out of memory"}, Signals: []string{"aborted", "killed"}}},
		Concurrency: tsHostSlots,
		Reuse:       "warm",
		IdleMs:      tsHostIdle,
		Scope:       protocol.ScopeWorkspace,
	}
}

// tsGraph is the graph's exact tier for TypeScript and JavaScript members: the TypeScript host
// answers it (worker/extract) from the program its checks keep warm, the first reservation of a
// host a pass starts the check's estimate (tsCheckEstimate) over the files asked. Its facts
// depend on nothing of the asker's environment, so it names none (Env) and they are keyed on
// none: the host runs on the member's bound Node in jkd's own environment, whoever asks; an
// extraction reads the call's files, tables and held digests, never its env; and the compiler's
// module resolution reads tsconfig.json and node_modules, not NODE_PATH. An agent's session
// whose PATH or HOME differ from the shell that built the project answers from that shell's
// facts.
//
// The descriptor jkd reads before describing the pack (an in-process pack's static one) declares
// it too: a pack that could not write its host answers a pass with the pool it does not have.
// node_modules holds no member's own sources: the graph does not walk it. A file of another
// language in a member (a Go server's embed.go beside the UI it serves) is not the pack's: the
// member around it that builds that language reads it.
var tsGraph = &protocol.GraphSupport{
	Exact: true, Languages: []string{"typescript", "javascript"}, SkipDirs: []string{"node_modules"},
	Installed: []string{"node_modules/typescript/package.json"},
	Suffixes:  tsSuffixes,
	Worker:    &protocol.GraphWorker{Pool: PoolTS, ReserveBytes: 512 << 20, PerFileBytes: 1 << 20},
	Refactor:  tsRefactor,
	Embedded:  tsEmbedded,
}

// tsEmbedded is how TypeScript or JavaScript is known in a file no compiler of the pack's reads: a
// Svelte or an Astro component, an MDX page, an HTML page. An import with a quoted module, a
// re-export, a dynamic import, a require, or a script element.
var tsEmbedded = &protocol.EmbeddedSources{
	Words:   []string{"<script", "import", "export", "require"},
	Pattern: `<script\b|(?m:^\s*)(?:import\s*['"]|(?:import|export)\b[^;'"()]*\bfrom\s*['"])|\b(?:import|require)\s*\(\s*['"]`,
	Except:  []string{".dart", ".sol", ".lua", ".luau", ".rb", ".php", ".pl", ".pm", ".py", ".r", ".swift", ".nim", ".groovy", ".kt", ".kts", ".scala"},
	Schemes: []string{"ts"},
}

// tsRefactor are TypeScript's and JavaScript's rules for jkd's refactorings: an identifier (a
// class's private name with its #), not a reserved word; a property's companions are the
// parameters and locals of its name assigned whole to it (a constructor's this.owner = owner), no
// accessor is named after it by convention; no file named after what
// it declares (a module is its path, not a type's name). Every use a rename edits spells the name:
// a default import, a renamed import and a destructuring use another name, and are left as they
// are; a Vue template may spell it as HTML has it, sub-title for subTitle. A file or a directory moves anywhere in its member, the host saying what that edits
// (tshost/move.cjs). The host proves a change once written (tshost/proof.cjs), from the program
// its last check or pass kept.
var tsRefactor = &protocol.RefactorRules{
	// As mocks.cjs has them, which follows them in the files the compiler reads.
	StandIns:   `^(?:.*/)?__mocks__/[^/\n]+\.[cm]?[jt]sx?\n|\b(?:vi|vitest|jest)\s*\.\s*(?:mock|doMock|unstable_mockModule)\s*\(`,
	Schemes:    []string{"ts"},
	Identifier: `#?[\p{L}\p{Nl}_$][\p{L}\p{Nl}\p{Mn}\p{Mc}\p{Nd}\p{Pc}_$]*`,
	Reserved: []string{"break", "case", "catch", "class", "const", "continue", "debugger", "default", "delete", "do", "else", "enum",
		"export", "extends", "false", "finally", "for", "function", "if", "import", "in", "instanceof", "new", "null", "return", "super",
		"switch", "this", "throw", "true", "try", "typeof", "var", "void", "while", "with", "implements", "interface", "let", "package",
		"private", "protected", "public", "static", "yield", "await", "arguments", "eval", "undefined"},
	Companions: []protocol.RefactorCompanion{
		{Of: "property", Kind: "parameter", Name: "{name}", Assigned: `\s*=\s*`},
		{Of: "property", Kind: "variable", Name: "{name}", Assigned: `\s*=\s*`},
		{Of: "property", Kind: "constant", Name: "{name}", Assigned: `\s*=\s*`},
	},
	Comments:      []string{"//", "/*", "*"},
	UsesSpellName: true,
	Hyphenated:    true,
	Signatures:    true,
	// A JavaScript file's calls through a value of no known type (any, an untyped parameter) are
	// bound by no checker, and the facts do not say every call of a function there is known.
	LooseCalls: []string{".js", ".jsx", ".mjs", ".cjs"},
	FileMoves:  &protocol.RefactorFileMoves{Edits: true, Directories: true},
	Proves:     true,
}

// tsCheckSpec is the host's request for a check.
type tsCheckSpec struct {
	Op string `json:"op"`
	// Project is the tsconfig file or its directory, member-relative; empty is tsconfig.json.
	Project string `json:"project,omitempty"`
}

// hostCheck is the host's check for a type-check script, when the script is exactly
// `tsc --noEmit` with at most a project (-p, --project) and nothing else: what the host answers
// the same as the script. Anything else (another tool, a build mode, other flags, a chain of
// commands) runs as the script.
func hostCheck(script string) (tsCheckSpec, bool) {
	f := strings.Fields(script)
	if len(f) < 2 || f[0] != "tsc" {
		return tsCheckSpec{}, false
	}
	spec := tsCheckSpec{Op: "check"}
	noEmit := false
	for i := 1; i < len(f); i++ {
		switch a := f[i]; {
		case a == "--noEmit" || a == "--noEmit=true":
			noEmit = true
		case (a == "-p" || a == "--project") && i+1 < len(f) && spec.Project == "":
			i++
			spec.Project = f[i]
		case strings.HasPrefix(a, "--project=") && spec.Project == "":
			spec.Project = strings.TrimPrefix(a, "--project=")
		default:
			return tsCheckSpec{}, false
		}
	}
	if !noEmit || strings.ContainsAny(spec.Project, "$`'\"|&;<>") {
		return tsCheckSpec{}, false
	}
	return spec, true
}

func (s tsCheckSpec) raw() json.RawMessage {
	b, err := json.Marshal(s)
	if err != nil {
		panic(fmt.Sprintf("nodepack: %v", err))
	}
	return b
}

// tsCheckEstimate is what a host started for a check of the member at dir is expected to hold
// while nothing of it is remembered: 512 MiB and 1 MiB per source file (two points measured:
// ky's 98 files at 0.6 GiB, nest's 1,841 at 2.4 GiB). The files are counted as far as
// tsEstimateFiles; hidden directories, the installed and generated trees (neverInput) and the
// member's output directory out (member-relative) are left out.
func tsCheckEstimate(dir, out string) int64 {
	skip := filepath.Join(dir, filepath.FromSlash(out))
	n := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if p != dir && (strings.HasPrefix(name, ".") || slices.Contains(neverInput, name) || out != "" && p == skip) {
				return filepath.SkipDir
			}
			return nil
		}
		if slices.Contains(tsSuffixes, filepath.Ext(d.Name())) {
			n++
		}
		if n >= tsEstimateFiles {
			return filepath.SkipAll
		}
		return nil
	})
	return 512<<20 + int64(n)<<20
}

// tsSuffixes are the endings of the sources the TypeScript host reads (a declaration file's .d.ts
// ends .ts).
var tsSuffixes = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".vue"}

// tsEstimateFiles bounds the count behind tsCheckEstimate.
const tsEstimateFiles = 20000
