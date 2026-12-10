package front

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// mcpOps is tools.Ops over the pipeline's housekeeping (daemon.OpsService): the same answers as
// jk explain, jk cache usage/clean and jk selective, and the health and host rows.
type mcpOps struct {
	m   *mcpBackends
	ops daemon.OpsService
}

var _ tools.Ops = mcpOps{}

// opsErr makes a refusal about the request an InvalidError the agent corrects.
func opsErr(err error) error {
	var re *rpc.Error
	if errors.As(err, &re) && (re.Code == rpc.CodeInvalidParams || re.Code == rpc.CodeInvalidRequest) {
		return tools.Invalid(re.Message)
	}
	return err
}

func (o mcpOps) Explain(ctx context.Context, dir string, build int64, member string, all bool) (map[string]any, error) {
	r, err := o.ops.Explain(ctx, protocol.ExplainParams{Dir: dir, Build: build, Member: member, All: all})
	if err != nil {
		return nil, opsErr(err)
	}
	steps := make([]map[string]any, 0, len(r.Steps))
	for _, s := range r.Steps {
		row := map[string]any{"member": s.Member, "step": s.Step, "status": s.Status, "reason": s.Reason}
		if len(s.Changes) > 0 {
			var ch []string
			for _, c := range s.Changes {
				ch = append(ch, c.Name+": "+orDash(c.Was)+" → "+orDash(c.Now))
			}
			row["changes"] = ch
		}
		if s.More > 0 {
			row["more"] = s.More
		}
		steps = append(steps, row)
	}
	return map[string]any{"build": r.Build, "verb": r.Verb, "counts": r.Counts, "steps": steps, "note": r.Note}, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func (o mcpOps) Disk(ctx context.Context, action string, days int, dry bool) (map[string]any, error) {
	if action == "clean" {
		r, err := o.ops.StorageClean(ctx, protocol.StorageCleanParams{OlderThanDays: days, DryRun: dry})
		if err != nil {
			return nil, opsErr(err)
		}
		out := map[string]any{"beforeBytes": r.Before, "afterBytes": r.After, "freedBytes": r.Freed, "notes": r.Notes}
		if dry {
			out["preview"] = true
			out["then"] = "call again with confirm=true to prune"
		}
		return out, nil
	}
	r, err := o.ops.StorageUsage(ctx, protocol.StorageParams{})
	if err != nil {
		return nil, opsErr(err)
	}
	parts := map[string]any{}
	for _, p := range r.Parts {
		parts[p.Name] = p.Bytes
	}
	return map[string]any{"home": r.Home, "bytes": r.Bytes, "parts": parts, "budgetBytes": r.BudgetBytes}, nil
}

func (o mcpOps) AffectedTests(ctx context.Context, dir, since string, limit int) (map[string]any, error) {
	var impact daemon.ImpactFunc
	if g := o.m.f.graphs; g != nil {
		impact = func(ctx context.Context, dir string, files []string) (protocol.GraphImpactResult, error) {
			q := make([]string, len(files))
			for i, f := range files {
				q[i] = "file:" + f
			}
			return g.reader().GraphImpact(ctx, protocol.GraphImpactParams{Dir: dir, Query: q, MaxHops: 6, Budget: 32000})
		}
	}
	r, err := o.ops.Affected(ctx, protocol.AffectedParams{Dir: dir, Since: since}, impact)
	if err != nil {
		return nil, opsErr(err)
	}
	var tests []map[string]any
	for i, t := range r.Tests {
		if i == limit {
			break
		}
		tests = append(tests, map[string]any{"member": t.Member, "test": t.Container, "file": t.File, "hops": t.Hops})
	}
	var members []string
	for _, m := range r.Members {
		members = append(members, m.Member)
	}
	out := map[string]any{"files": len(r.Files), "members": members, "tests": tests, "note": r.Note}
	if len(r.Tests) > limit {
		out["more"] = len(r.Tests) - limit
	}
	return out, nil
}

// Doctor is the rows an agent needs to tell a broken setup from a broken build.
func (o mcpOps) Doctor(ctx context.Context, dir string) (map[string]any, error) {
	var rows []map[string]any
	problems := 0
	row := func(check, status, detail string) {
		if status != "ok" {
			problems++
		}
		rows = append(rows, map[string]any{"check": check, "status": status, "detail": detail})
	}
	st := o.m.d().Status()
	row("daemon", "ok", "jkd "+st.Version+", pid "+itoa(st.PID)+", "+mib(st.Memory.RSSBytes)+" resident")
	if home := o.m.f.cfg.Home; home != "" {
		// A name of its own: another daemon of the home (Windows: an elevated jk's beside the
		// unelevated one's) may probe at the same moment.
		if f, err := os.CreateTemp(filepath.Join(home, "daemon"), ".doctor-probe-*"); err != nil {
			row("home", "fail", home+" is not writable: "+err.Error())
		} else {
			f.Close()
			_ = os.Remove(f.Name())
			row("home", "ok", home)
		}
	}
	if p, ok := o.m.f.cfg.Pipeline.(interface{ Packs() []string }); ok {
		row("packs", "ok", strings.Join(p.Packs(), ", "))
	}
	for _, k := range o.m.f.cfg.Pipeline.ToolchainKinds() {
		xs, err := o.m.f.cfg.Pipeline.Toolchains(ctx, k, true)
		switch {
		case err != nil:
			row("toolchain "+k, "warn", err.Error())
		case len(xs) == 0:
			row("toolchain "+k, "warn", "none found: a build downloads one unless offline")
		default:
			row("toolchain "+k, "ok", itoa(len(xs))+" found, newest "+xs[0].Version)
		}
	}
	if u, err := o.ops.StorageUsage(ctx, protocol.StorageParams{}); err == nil {
		var cache int64
		for _, p := range u.Parts {
			if strings.HasPrefix(p.Name, "cache/") {
				cache += p.Bytes
			}
		}
		status := "ok"
		if u.BudgetBytes > 0 && cache > 2*u.BudgetBytes {
			status = "warn"
		}
		row("cache", status, mib(cache)+" of a "+mib(u.BudgetBytes)+" action budget")
	}
	if dir != "" {
		c, err := o.m.Card(ctx, dir)
		switch {
		case err != nil:
			row("project", "fail", err.Error())
		case c.LockStale:
			row("project", "warn", c.Dir+": the lock is stale; the next build relocks")
		default:
			row("project", "ok", c.Dir+", "+itoa(len(c.Members))+" members")
		}
	}
	return map[string]any{"rows": rows, "problems": problems}, nil
}

// Machine is the host, and the WSL distributions a Windows host has (wsl.exe -l -q, which writes
// UTF-16).
func (o mcpOps) Machine(ctx context.Context) (map[string]any, error) {
	host, _ := os.Hostname()
	out := map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH, "cpus": runtime.NumCPU(), "host": host}
	if m := proc.ReadHostMemory(); m.Total > 0 {
		out["memoryBytes"] = m.Total
	}
	if d := os.Getenv("WSL_DISTRO_NAME"); d != "" {
		out["wsl"] = d
	}
	if runtime.GOOS == "windows" {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		b, err := exec.CommandContext(ctx, "wsl.exe", "-l", "-q").Output()
		if err == nil {
			out["distros"] = wslNames(b)
		} else {
			out["distros"] = []string{}
			out["note"] = "wsl.exe did not answer: " + err.Error()
		}
	}
	return out, nil
}

// wslNames decodes wsl.exe's UTF-16LE listing.
func wslNames(b []byte) []string {
	if len(b) >= 2 && b[0] == 0xff && b[1] == 0xfe {
		b = b[2:]
	}
	u := make([]uint16, len(b)/2)
	_ = binary.Read(bytes.NewReader(b[:len(u)*2]), binary.LittleEndian, u)
	var names []string
	for _, l := range strings.Split(string(utf16.Decode(u)), "\n") {
		if l = strings.TrimSpace(strings.Trim(l, "\x00\r")); l != "" {
			names = append(names, l)
		}
	}
	return names
}

func itoa(n int) string { return strconv.Itoa(n) }

func mib(b int64) string { return strconv.FormatInt(b>>20, 10) + " MiB" }
