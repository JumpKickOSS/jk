package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// ProjectExport answers project/export: the members under the directory (the member it is in,
// else every member) are read and resolved as for the deps family, each pack that lists
// project/export gets its own members and lock section, and jkd writes the files the packs
// answer. A file outside the workspace is refused; a file that is there without Overwrite refuses
// the whole export before anything is written (protocol.ExportExistsCode); a dry run writes nothing.
func (p *Pipeline) ProjectExport(ctx context.Context, in protocol.ExportParams) (protocol.ExportResult, error) {
	env := in.Env
	ctx, in.Env = asked(ctx, in.Env, in.Offline), nil
	ctx, end := pack.HoldHosts(ctx) // the plan's hosts are asked more once it is made
	defer end()
	out := protocol.ExportResult{Format: strings.TrimSpace(in.Format)}
	if out.Format == "" {
		return out, errors.New("project/export: name a format")
	}
	e, loc, err := p.workspace(in.Dir)
	if err != nil {
		return out, err
	}
	w, mgr := e.current()
	asked, members, err := depsMembers(w, loc, nil)
	if err != nil {
		return out, err
	}
	dir := w.Root
	if len(asked) == 1 && loc.Start != w.Root {
		dir = w.Member(asked[0]).Dir
	}
	ls, locks, modes := readLockState(p.cfg.Home, w, false, p.FormFrozen(env))
	if err := ls.refusal(p.cfg.Version); err != nil {
		return out, err
	}
	if d := ls.unreadWarning(); d != nil {
		out.Diagnostics = append(out.Diagnostics, *d)
	}
	ctx, _ = p.questionSecrets(ctx, w, in.Dir, env)
	plan, err := mgr.Plan(ctx, pack.PlanRequest{Verb: "deps", Members: members, Locks: locks, ResolveModes: modes,
		ResolveOnly: true, Request: &protocol.BuildRequest{Offline: in.Offline}})
	var pe *pack.PlanError
	if errors.As(err, &pe) {
		for _, d := range pe.Diagnostics {
			out.Diagnostics = append(out.Diagnostics, d.Diagnostic)
		}
		for _, prob := range pe.Problems {
			out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Message: prob, Code: "core:plan"})
		}
		return out, nil
	}
	if err != nil {
		return out, err
	}
	for _, d := range plan.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, d.Diagnostic)
	}
	byPack := map[string][]string{}
	var packs []string
	for _, m := range members {
		if !slices.Contains(asked, m.ID) {
			continue
		}
		if _, ok := byPack[m.Pack]; !ok {
			packs = append(packs, m.Pack)
		}
		byPack[m.Pack] = append(byPack[m.Pack], m.ID)
	}
	slices.Sort(packs)
	var files []protocol.FileEdit
	var unknown []string
	for _, pk := range packs {
		h, err := mgr.Host(pk)
		if err != nil {
			return out, err
		}
		desc, err := h.Describe(ctx)
		if err != nil {
			return out, err
		}
		if !slices.Contains(desc.Methods, "project/export") {
			unknown = append(unknown, fmt.Sprintf("the %s pack exports nothing (members %s)", pk, strings.Join(byPack[pk], ", ")))
			continue
		}
		lock := plan.Locks[pk]
		if len(lock) == 0 {
			lock = locks[pk]
		}
		var r protocol.ExportResult
		if err := h.Call(ctx, "project/export", protocol.ExportParams{Dir: dir, Format: out.Format, Options: in.Options,
			Offline: in.Offline, Members: byPack[pk], Lock: lock}, &r); err != nil {
			return out, err
		}
		if len(r.Files) == 0 && len(r.Formats) > 0 {
			unknown = append(unknown, fmt.Sprintf("the %s pack exports %s, not %s", pk, strings.Join(r.Formats, ", "), out.Format))
			continue
		}
		if out.Pack == "" {
			out.Pack = pk
		}
		files = append(files, r.Files...)
		out.Diagnostics = append(out.Diagnostics, r.Diagnostics...)
	}
	if len(files) == 0 {
		if len(unknown) == 0 {
			unknown = []string{"no member here belongs to a pack that exports"}
		}
		return out, fmt.Errorf("export %s: %s", out.Format, strings.Join(unknown, "; "))
	}
	return p.writeExport(out, files, w.Root, in.Overwrite, in.DryRun)
}

// writeExport checks every file the packs answered (inside root, whatever links are on the way; there
// only with overwrite),
// then writes them all, or, dry, lists them.
func (p *Pipeline) writeExport(out protocol.ExportResult, files []protocol.FileEdit, root string, overwrite, dry bool) (protocol.ExportResult, error) {
	var refused []string
	for _, f := range files {
		if !filepath.IsAbs(f.File) || !osfile.Within(root, f.File) {
			return out, fmt.Errorf("the %s pack answered %s, outside the workspace %s", out.Pack, f.File, root)
		}
		if _, err := os.Stat(f.File); err == nil && !overwrite && !dry {
			refused = append(refused, f.File)
		}
	}
	for _, f := range files {
		out.Files = append(out.Files, protocol.FileEdit{File: f.File})
	}
	if len(refused) > 0 {
		for _, f := range refused {
			out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Code: protocol.ExportExistsCode,
				Message: "refusing to overwrite " + f + " (pass --overwrite)"})
		}
		return out, nil
	}
	if dry {
		return out, nil
	}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f.File), 0o755); err != nil {
			return out, err
		}
		mode := os.FileMode(0o644)
		if fi, err := os.Stat(f.File); err == nil {
			mode = fi.Mode().Perm()
		}
		if err := cas.WriteFileAtomic(f.File, []byte(f.Text), mode); err != nil {
			return out, err
		}
		out.Wrote = append(out.Wrote, f.File)
	}
	return out, nil
}
