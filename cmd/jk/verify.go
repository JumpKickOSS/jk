package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// jk verify rebuilds the project from a scratch copy of its sources with every action redone
// (none is a cache hit) and compares what the package steps made with what the newest finished
// run made, output by output and digest by digest, as the Java engine's VerifyBuildCommand did
// with its jars: a reproducible build makes the same bytes again. The steps compared are the
// ones whose kind its pack puts in the package stage; the outputs are the digests their action
// records hold (build/explain with outputs). That run may have been another verb's or of some
// members (jk run packages less than a build and lays down what it starts): a step only one of the
// two runs had is not compared, and is named. The scratch copy leaves version control and the
// output trees behind and is removed afterwards.

const verifyTitle = "Verify"

// exitNoInput is sysexits' EX_NOINPUT: there is no build to compare against.
const exitNoInput = 66

func (c *client) verifyCommand() *args.Command {
	return &args.Command{
		Name: "verify", Help: "Rebuild from scratch and compare the packaged outputs with the last build's", OutputFormats: machineFormats,
		Run: c.cmdVerify,
	}
}

// verifyRow is one output compared.
type verifyRow struct {
	Member   string `json:"member"`
	Step     string `json:"step"`
	Output   string `json:"output"`
	Existing string `json:"existing,omitempty"`
	Rebuilt  string `json:"rebuilt,omitempty"`
	Match    bool   `json:"match"`
}

// packaged is a run's package-stage outputs: member, step, output name → digest (or marker).
func packaged(r protocol.ExplainResult) map[[3]string]string {
	out := map[[3]string]string{}
	for _, s := range r.Steps {
		if s.Stage != "package" || (s.Status != "succeeded" && s.Status != "cached") {
			continue
		}
		for _, o := range s.Outputs {
			v := o.Digest
			if v == "" {
				v = "marker:" + o.Marker
			}
			out[[3]string{s.Member, s.Step, o.Name}] = v
		}
	}
	return out
}

// comparable is the outputs of the steps both runs had, and the steps only one of them had.
func comparable(existing, rebuilt map[[3]string]string) (a, b map[[3]string]string, left []string) {
	steps := func(m map[[3]string]string) map[[2]string]bool {
		out := map[[2]string]bool{}
		for k := range m {
			out[[2]string{k[0], k[1]}] = true
		}
		return out
	}
	was, is := steps(existing), steps(rebuilt)
	both := func(m map[[3]string]string) map[[3]string]string {
		out := map[[3]string]string{}
		for k, v := range m {
			if s := [2]string{k[0], k[1]}; was[s] && is[s] {
				out[k] = v
			} else if name := stepLabel(k[0], k[1]); !slices.Contains(left, name) {
				left = append(left, name)
			}
		}
		return out
	}
	a, b = both(existing), both(rebuilt)
	slices.Sort(left)
	return a, b, left
}

// stepLabel is a step's name with its member, unless the step's own name starts with it.
func stepLabel(member, step string) string {
	if member == "" || member == "." || strings.HasPrefix(step, member) {
		return step
	}
	return member + ": " + step
}

func compareOutputs(existing, rebuilt map[[3]string]string) []verifyRow {
	var rows []verifyRow
	for k, v := range existing {
		rows = append(rows, verifyRow{Member: k[0], Step: k[1], Output: k[2], Existing: v, Rebuilt: rebuilt[k], Match: v == rebuilt[k]})
	}
	for k, v := range rebuilt {
		if _, ok := existing[k]; !ok {
			rows = append(rows, verifyRow{Member: k[0], Step: k[1], Output: k[2], Rebuilt: v})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Member != b.Member {
			return a.Member < b.Member
		}
		if a.Step != b.Step {
			return a.Step < b.Step
		}
		return a.Output < b.Output
	})
	return rows
}

func (c *client) cmdVerify(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	dir, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, verifyTitle, err.Error())
	}
	if _, err := os.Stat(filepath.Join(dir, "jk.toml")); err != nil {
		con.Fail(verifyTitle, "no jk.toml in "+dir)
		return tui.ExitConfig
	}
	outputsOf := func(at string) (protocol.ExplainResult, error) {
		var r protocol.ExplainResult
		conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
		if err != nil {
			return r, err
		}
		defer conn.Close()
		err = conn.Call(ctx, "build/explain", protocol.ExplainParams{Dir: at, Outputs: true}, &r)
		return r, err
	}
	// What the newest finished run made, read before the rebuild (the rebuild redoes the same
	// actions, and may store its records under the same keys).
	before, err := outputsOf(dir)
	if err != nil {
		con.Fail(verifyTitle, journalError("build/explain", err)+"; run `jk build` first")
		return exitNoInput
	}
	existing := packaged(before)
	if len(existing) == 0 {
		con.Fail(verifyTitle,
			fmt.Sprintf("run %d (%s) packaged nothing to compare; run `jk build` first", before.Build, before.Verb))
		return exitNoInput
	}
	// The run is the workspace's: copy from its root, rebuild where the client stands in it.
	root := dir
	var info protocol.ProjectInfo
	if conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true}); err == nil {
		if conn.Call(ctx, "project/info", protocol.ProjectInfoParams{Dir: dir}, &info) == nil && info.WorkspaceRoot != "" {
			root = info.WorkspaceRoot
		}
		conn.Close()
	}
	cache := filepath.Join(c.jkHome(), "cache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return c.fail(con, verifyTitle, err.Error())
	}
	scratch, err := os.MkdirTemp(cache, "verify-")
	if err != nil {
		return c.fail(con, verifyTitle, err.Error())
	}
	defer os.RemoveAll(scratch)
	tree := filepath.Join(scratch, filepath.Base(root))
	if err := copySourceTree(root, tree); err != nil {
		return c.fail(con, verifyTitle, "copy "+root+": "+err.Error())
	}
	rel, ok := osfile.BelowReal(root, dir)
	if !ok {
		rel = "."
	}
	req := c.buildRequest(inv)
	req.SkipTests, req.Force, req.FreshenLock, req.Update = true, true, false, nil
	if code := c.runJobAt(ctx, inv, "build", "Rebuild", filepath.Join(tree, rel), req); code != tui.ExitOK {
		return c.fail(con, verifyTitle, "the scratch rebuild failed")
	}
	after, err := outputsOf(filepath.Join(tree, rel))
	if err != nil {
		return c.fail(con, verifyTitle, journalError("build/explain", err))
	}
	was, is, left := comparable(existing, packaged(after))
	if len(was) == 0 {
		con.Fail(verifyTitle,
			fmt.Sprintf("run %d (%s) packaged nothing a build makes too; run `jk build` first", before.Build, before.Verb))
		return exitNoInput
	}
	rows := compareOutputs(was, is)
	bad := 0
	for _, r := range rows {
		if !r.Match {
			bad++
		}
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, r := range rows {
			_ = p.EmitObject("verify-output", r)
		}
		_ = p.Emit("verify", output.F("build", before.Build), output.F("compared", len(rows)), output.F("mismatches", bad), output.F("notCompared", left))
	} else {
		t := con.OutTheme()
		for _, r := range rows {
			name := stepLabel(r.Member, r.Step) + " " + r.Output
			if r.Match {
				con.Out("ok        " + name + "  " + t.Dim(r.Existing))
				continue
			}
			con.Out("MISMATCH  "+name, "  existing: "+orMissing(r.Existing), "  rebuilt : "+orMissing(r.Rebuilt))
		}
	}
	if len(left) > 0 && !d.Machine {
		con.Out(fmt.Sprintf("not compared (not in both run %d, jk %s, and the rebuild): %s", before.Build, before.Verb, strings.Join(left, ", ")))
	}
	if bad == 0 {
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, verifyTitle, fmt.Sprintf("Reproducible: %d outputs of run %d made again byte for byte", len(rows), before.Build)))
		return tui.ExitOK
	}
	con.Fail(verifyTitle, fmt.Sprintf("not reproducible: %d of %d outputs differ", bad, len(rows)))
	return tui.ExitFailure
}

func orMissing(s string) string {
	if s == "" {
		return "(missing)"
	}
	return s
}

// copySourceTree copies root to dst without version control (.git) and without the output tree
// of any manifest's directory (a target beside a jk.toml), keeping modes and modification times.
func copySourceTree(root, dst string) error {
	return filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		fi, err := de.Info()
		if err != nil {
			return err
		}
		switch {
		case de.IsDir():
			if de.Name() == ".git" && p != root {
				return filepath.SkipDir
			}
			if de.Name() == "target" {
				if _, err := os.Stat(filepath.Join(filepath.Dir(p), "jk.toml")); err == nil {
					return filepath.SkipDir
				}
			}
			return os.MkdirAll(to, fi.Mode().Perm()|0o700)
		case de.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		case de.Name() == ".git":
			return nil // a worktree's .git file names the real repository: never carried
		case de.Type().IsRegular():
			if err := copyFile(p, to, fi.Mode().Perm()); err != nil {
				return err
			}
			return os.Chtimes(to, fi.ModTime(), fi.ModTime())
		}
		return nil
	})
}

func copyFile(from, to string, perm fs.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
