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

// tsHostScript is the host's program as it is written (the contract it speaks filled in), and its
// digest, which names its file and keys the checks it answers.
func tsHostScript() (body []byte, digest string) {
	s := strings.ReplaceAll(tsHostSource, "__JK_CONTRACT__", protocol.ContractVersion)
	sum := sha256.Sum256([]byte(s))
	return []byte(s), hex.EncodeToString(sum[:8])
}

// writeTSHost writes the host's program under the pack's cache directory, where every daemon of
// this release finds the same file: <cache>/tshost/<digest>/host.cjs. It returns the path.
func writeTSHost(cacheDir string) (string, error) {
	body, digest := tsHostScript()
	dir := filepath.Join(cacheDir, "tshost", digest)
	path := filepath.Join(dir, "host.cjs")
	if b, err := os.ReadFile(path); err == nil && string(b) == string(body) {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, "host-*.tmp")
	if err != nil {
		return "", err
	}
	_, werr := tmp.Write(body)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return "", werr
	}
	return path, nil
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
		switch filepath.Ext(d.Name()) {
		case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
			n++
		}
		if n >= tsEstimateFiles {
			return filepath.SkipAll
		}
		return nil
	})
	return 512<<20 + int64(n)<<20
}

// tsEstimateFiles bounds the count behind tsCheckEstimate.
const tsEstimateFiles = 20000
