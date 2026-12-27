package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestManagerCost compares npm, pnpm and Bun on one project's equivalent locks, each alone and under
// jk (JK-93539); e2e/BENCH.md has the seed's making and the results.
//
//	TMPDIR=/var/tmp/<yours>/tmp JK_E2E_MANAGERS=5 JK_E2E_MANAGERS_SEED=/var/tmp/<yours>/seed \
//	  go test ./e2e -run 'TestManagerCost$' -v -count=1 -timeout 120m
//
// The seed holds proj/<manager> (package.json without scripts, the lock and the settings, dependency
// scripts off), next/<manager> (the same with one package at another version) and tools/<os>/plainpnpm and
// plainbun, the managers' own programs under names no virus scanner's exclusion covers; npm is
// PATH's. The stores (seed/stores/<os>/<manager>) are filled from the registry once, when they are missing;
// everything after that is offline: npm and pnpm told so, and a proxy that does not answer named to all
// three, for Bun has no such setting.
// JK_E2E_MANAGERS_ONLY=download measures that filling instead, from an empty store each time.
// JK_E2E_INSTALL_JK names jk's file, as TestInstallCost says.
//
// Each round, the managers in rotation, in a home of its own:
//
//	clean      the frozen install, no node_modules
//	again      the same over the tree it wrote
//	change     the same after the lock's one package changed
//	jk first   no node_modules, a new jk home; then jk no-op, jk checkout (another copy of the
//	           project), and jk change
func TestManagerCost(t *testing.T) {
	rounds, _ := strconv.Atoi(os.Getenv("JK_E2E_MANAGERS"))
	seed := os.Getenv("JK_E2E_MANAGERS_SEED")
	if rounds <= 0 || seed == "" {
		t.Skip("JK_E2E_MANAGERS=<rounds> and JK_E2E_MANAGERS_SEED run it")
	}
	alone(t)
	work := shortTempDir(t)
	t.Logf("machine: %s", installMachine(work))
	var rows installRows
	b := &managerBench{installBench: installBench{t: t, rows: &rows, dir: filepath.Join(work, "m")}, seed: seed, trees: map[string][]string{}}
	b.shims()
	t.Cleanup(func() {
		if t.Failed() {
			rows.print(t) // what was measured before it stopped
		}
	})
	names := []string{"npm", "pnpm", "bun"}
	download := os.Getenv("JK_E2E_MANAGERS_ONLY") == "download"
	for _, m := range names {
		if !download {
			b.fill(m)
		}
	}
	for round := range rounds {
		var order []string
		for i := range names {
			m := names[(i+round)%len(names)]
			order = append(order, m)
			if download {
				b.download(m)
			} else {
				b.round(m)
			}
			b.remove(b.dir)
		}
		t.Logf("round %d done, in the order %s, load %s", round+1, strings.Join(order, ", "), loadNow())
		rows.print(t)
	}
	for _, m := range names {
		if ds := b.trees[m]; len(ds) > 0 {
			t.Logf("%s wrote %d different trees in %d clean installs", m, len(slices.Compact(slices.Sorted(slices.Values(ds)))), len(ds))
		}
	}
}

type managerBench struct {
	installBench
	seed, bin string
	trees     map[string][]string // each clean install's digest, by manager
}

func (b *managerBench) tools() string { return filepath.Join(b.seed, "tools", runtime.GOOS) }
func (b *managerBench) store(m string) string {
	return filepath.Join(b.seed, "stores", runtime.GOOS, m)
}

// shims makes the directory jk finds pnpm and bun in, by their own names. On Windows jk cannot start a
// bun.cmd (JK-JV1K0), so the seed holds a bun.exe that starts the plainbun.exe beside it: the scanner may
// leave the first out by its name, and scans what the second writes.
func (b *managerBench) shims() {
	b.bin = b.t.TempDir()
	for _, m := range []string{"pnpm", "bun"} {
		tool := filepath.Join(b.tools(), exe("plain"+m))
		if runtime.GOOS == "windows" && m == "bun" {
			b.bin += string(os.PathListSeparator) + b.tools()
		} else if runtime.GOOS == "windows" {
			writeFile(b.t, filepath.Join(b.bin, m+".cmd"), "@\""+tool+"\" %*\r\n")
		} else if err := os.Symlink(tool, filepath.Join(b.bin, m)); err != nil {
			b.t.Fatal(err)
		}
	}
}

func (b *managerBench) env(m, store string, online bool) *env {
	e := newEnv(b.t)
	e.vars = append(e.vars, "npm_config_cache="+store, "BUN_INSTALL_CACHE_DIR="+store, "CI=1",
		// pnpm remembers here that a lock passed its check of each package's age, which asks the registry.
		"pnpm_config_store_dir="+filepath.Join(store, "store"), "pnpm_config_cache_dir="+filepath.Join(store, "cache"),
		"npm_config_update_notifier=false", "PATH="+b.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if !online {
		// The registry keeps its name, which Bun's cache is kept by; nothing answers for it.
		dead := "http://127.0.0.1:9/"
		e.vars = append(e.vars, "npm_config_offline=true", "pnpm_config_offline=true", "HTTPS_PROXY="+dead, "HTTP_PROXY="+dead)
	}
	return e
}

// checkout is a copy of the manager's project under name.
func (b *managerBench) checkout(m, name string) string {
	root := filepath.Join(b.dir, name)
	b.remove(root)
	copyTree(b.t, filepath.Join(b.seed, "proj", m), root)
	writeFile(b.t, filepath.Join(root, "jk.toml"), "name = \"front\"\npack = \"node\"\n")
	return root
}

// change gives root the lock with one package at another version.
func (b *managerBench) change(m, root string) {
	copyTree(b.t, filepath.Join(b.seed, "next", m), root)
}

// holds fails unless the tree at root has the changed package at next's version.
func (b *managerBench) holds(m, root string) {
	version := func(p, key string) string {
		_, rest, _ := strings.Cut(readFile(b.t, p), `"`+key+`": "`)
		v, _, _ := strings.Cut(rest, `"`)
		return v
	}
	want := version(filepath.Join(b.seed, "next", m, "package.json"), "prettier")
	if got := version(filepath.Join(root, "node_modules/prettier/package.json"), "version"); got != want || got == "" {
		b.t.Fatalf("%s: prettier is %q after the change, want %q", m, got, want)
	}
}

// install is the command jk runs for the manager (packs/node/manager.go), run alone.
func (b *managerBench) install(row, m string, e *env, dir string) {
	name, args := filepath.Join(b.tools(), exe("plain"+m)), []string{"install", "--frozen-lockfile"}
	switch m {
	case "npm":
		name, args = "npm", []string{"ci", "--no-audit", "--no-fund", "--prefer-offline"}
	case "pnpm":
		args = append(args, "--prefer-offline")
	}
	r := e.run(dir, nil, name, args...)
	if r.code != 0 {
		b.t.Fatalf("%s: %s", row, r)
	}
	if row != "" {
		b.rows.add(row, r.wall)
	}
}

// fill fills the manager's store with both locks' packages, once.
func (b *managerBench) fill(m string) {
	if _, err := os.Stat(b.store(m)); err == nil {
		return
	}
	e, dir := b.env(m, b.store(m), true), b.checkout(m, "fill")
	b.install("", m, e, dir)
	b.change(m, dir)
	b.install("", m, e, dir)
	b.done(e)
	b.remove(b.dir)
}

func (b *managerBench) download(m string) {
	store := filepath.Join(b.dir, "store")
	e := b.env(m, store, true)
	b.install(m+": download", m, e, b.checkout(m, "a"))
	files, size := treeUsage(b.t, store)
	b.rows.figure(m+": its store after one lock, MiB", float64(size)/(1<<20))
	b.rows.figure(m+": its store after one lock, files", float64(files))
	b.done(e)
}

func (b *managerBench) round(m string) {
	e, dir := b.env(m, b.store(m), false), b.checkout(m, "a")
	b.install(m+": clean", m, e, dir)
	files, size := treeUsage(b.t, filepath.Join(dir, "node_modules"))
	b.rows.figure(m+": the tree, files", float64(files))
	b.rows.figure(m+": the tree, MiB", float64(size)/(1<<20))
	b.trees[m] = append(b.trees[m], b.digest(filepath.Join(dir, "node_modules")))
	b.install(m+": again", m, e, dir)
	b.change(m, dir)
	b.install(m+": change", m, e, dir)
	b.holds(m, dir)
	b.done(e)
	b.remove(b.dir)

	e, dir = b.env(m, b.store(m), false), b.checkout(m, "a")
	e.vars = append(e.vars, "JK_PHASES="+filepath.Join(b.dir, "phases"))
	b.runJk(bin, m+": jk first", e, dir, "succeeded")
	b.runJk(bin, m+": jk no-op", e, dir, "cached")
	other := "succeeded" // pnpm's and Bun's trees come from their own stores: their install runs
	if m == "npm" {
		other = "cached"
	}
	b.runJk(bin, m+": jk checkout", e, b.checkout(m, "b"), other)
	b.change(m, dir)
	b.runJk(bin, m+": jk change", e, dir, "succeeded")
	b.holds(m, dir)
	_, size = treeUsage(b.t, filepath.Join(e.home, "cache"))
	b.rows.figure(m+": jk's own store after both locks, MiB", float64(size)/(1<<20))
	b.done(e)
}

// digest is of every entry of a tree but the managers' records of the install itself (.modules.yaml,
// .package-lock.json, .pnpm-workspace-state): paths, links' targets and bytes.
func (b *managerBench) digest(root string) string {
	h := sha256.New()
	err := filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if n := de.Name(); n == ".modules.yaml" || n == ".package-lock.json" || strings.HasPrefix(n, ".pnpm-workspace-state") {
			return nil
		}
		text := []byte(de.Type().String())
		if target, err := os.Readlink(p); err == nil {
			if r, err := filepath.Rel(b.dir, target); err == nil && filepath.IsAbs(target) {
				target = r
			}
			text = []byte(target)
		} else if de.Type().IsRegular() {
			if text, err = os.ReadFile(p); err != nil {
				return err
			}
		}
		fmt.Fprintf(h, "%s %d\n", rel, len(text))
		h.Write(text)
		return nil
	})
	if err != nil {
		b.t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}
