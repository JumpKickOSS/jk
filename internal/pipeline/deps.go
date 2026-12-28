package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// Deps answers deps/tree, deps/why and deps/outdated for a project: its members are read and
// resolved as a build would resolve them (the lock as it stands, in the mode a build would use;
// nothing is written; a lock this jk does not read is a warning, or refuses where a build refuses),
// then each member's pack is asked about the members it owns, with its lock
// section. A pack that does not answer the method is said so in a diagnostic.
func (p *Pipeline) Deps(ctx context.Context, method string, in protocol.DepsParams) (protocol.DepsResult, error) {
	mark := p.net.mark()
	out, err := p.deps(ctx, method, in)
	out.Network = p.net.since(mark)
	for _, line := range trafficNotes(out.Network) {
		out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "core:network", Message: line})
	}
	return out, err
}

func (p *Pipeline) deps(ctx context.Context, method string, in protocol.DepsParams) (protocol.DepsResult, error) {
	env := in.Env
	ctx, in.Env = asked(ctx, in.Env, in.Offline), nil
	ctx, end := pack.HoldHosts(ctx) // the plan's hosts are asked more once it is made
	defer end()
	var out protocol.DepsResult
	e, loc, err := p.workspace(in.Dir)
	if err != nil {
		return out, err
	}
	w, mgr := e.current()
	ctx, grow := p.questionSecrets(ctx, w, in.Dir, env)
	asked, members, err := depsMembers(w, loc, in.Members)
	if err != nil {
		return out, err
	}
	ls, locks, modes := readLockState(p.cfg.Home, w, false, p.FormFrozen(env))
	if err := ls.editable(p.cfg.Version, in.Update); err != nil && (in.Update || ls.foreign == nil) {
		return out, err
	}
	if d := ls.unreadWarning(); d != nil && !in.Update { // jk update's lock job says what it replaced
		out.Diagnostics = append(out.Diagnostics, *d)
	}
	if in.Update {
		// jk update can move a project on from a lock whose builds are refused (an artifact this
		// machine has no version of): the listing reads that lock as jk lock would, never frozen.
		relock(modes)
	}
	req := pack.PlanRequest{Verb: "deps", Members: members, Locks: locks, ResolveModes: modes,
		ResolveOnly: true, Request: &protocol.BuildRequest{Offline: in.Offline}}
	// A git repository a member builds from is fetched at the lock's pin (or its reference's
	// commit now, with none); nothing is written.
	fetch := func(ctx context.Context, incs []protocol.Include) ([]protocol.Include, error) {
		f := &sourceFetch{lock: ls.lock, offline: in.Offline, env: newJobEnv(maps.Clone(pack.JobEnvOf(ctx)), p.cfg.Env()).environ(), note: func(string) {}, warn: func(string) {}}
		return f.fetch(ctx, p.gitStore(), incs)
	}
	plan, err := planWidening(ctx, mgr, w, &req, fetch, grow)
	// The hosts are asked next: one the plan cache answered for must hold what it read.
	if err == nil {
		if err = primeAll(ctx, mgr, plan); errors.Is(err, pack.ErrStalePlan) {
			req.NoCache = true
			plan, err = mgr.Plan(ctx, req)
		}
	}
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
		// What the answer lacks, or what jk update's lock job is about to say itself.
		if d.Severity == protocol.SeverityError || !in.Update {
			out.Diagnostics = append(out.Diagnostics, d.Diagnostic)
		}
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
	unknown := map[string]int{} // the packages asked about, by how many packs know nothing of them
	for _, pk := range packs {
		h, err := mgr.Host(pk)
		if err != nil {
			return out, err
		}
		desc, err := h.Describe(ctx)
		if err != nil {
			return out, err
		}
		if !slices.Contains(desc.Methods, method) {
			out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "core:unsupported",
				Message: fmt.Sprintf("the %s pack does not answer %s (members %s)", pk, method, strings.Join(byPack[pk], ", "))})
			continue
		}
		lock := plan.Locks[pk]
		if len(lock) == 0 {
			lock = locks[pk]
		}
		var r protocol.DepsResult
		if err := h.Call(ctx, method, protocol.DepsParams{Members: byPack[pk], Package: in.Package, Packages: in.Packages, Lock: lock, Offline: in.Offline,
			Features: in.Features, NoDefaultFeatures: in.NoDefaultFeatures}, &r); err != nil {
			out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityError, Code: "core:deps", Message: err.Error()})
			continue
		}
		for _, m := range r.Members {
			if m.Pack == "" {
				m.Pack = pk
			}
			out.Members = append(out.Members, m)
		}
		out.Diagnostics = append(out.Diagnostics, r.Diagnostics...)
		for _, name := range r.Unknown {
			unknown[name]++
		}
	}
	out.Diagnostics = append(out.Diagnostics, unknownPackages(in.Packages, unknown, len(packs))...)
	return out, nil
}

// unknownPackages are the errors of the names asked for that every one of the packs said it knows
// nothing of; a pack that did not answer may know them.
func unknownPackages(names []string, unknown map[string]int, packs int) []protocol.Diagnostic {
	var out []protocol.Diagnostic
	for _, name := range names {
		if packs > 0 && unknown[name] == packs {
			out = append(out, protocol.Diagnostic{Severity: protocol.SeverityError, Code: "core:deps",
				Message: fmt.Sprintf("no dependency here is named `%s`: `jk deps` lists them", name)})
		}
	}
	return out
}

// DepsEdit answers deps/edit: the member's pack (after the workspace's members are read) answers
// the new text of each manifest it edits, and jkd writes it, atomically and keeping the file's
// mode, unless the request is a dry run. A lock that cannot be used refuses it, naming jk lock. Only a
// member's own manifest or the workspace's may be written. An edit of several members writes each one's
// or none.
func (p *Pipeline) DepsEdit(ctx context.Context, in protocol.DepsEditParams) (protocol.DepsEditResult, error) {
	// One edit of a workspace at a time: each is of the manifests as the one before left them.
	if !in.DryRun {
		e, _, err := p.workspace(in.Dir)
		if err != nil {
			return protocol.DepsEditResult{}, err
		}
		select {
		case e.editing <- struct{}{}:
			defer func() { <-e.editing }()
		case <-ctx.Done():
			return protocol.DepsEditResult{}, ctx.Err()
		}
	}
	if len(in.Members) == 0 {
		out, wrote, err := p.editMember(ctx, in)
		out.Undo = p.undo.keep(wrote)
		return out, err
	}
	var all protocol.DepsEditResult
	var wrote []undoFile
	for _, m := range in.Members {
		one := in
		one.Members, one.Member, one.Add, one.Remove = nil, m.Member, m.Add, nil
		r, files, err := p.editMember(ctx, one)
		wrote = append(wrote, files...)
		if failed := slices.ContainsFunc(r.Diagnostics, isError); err != nil || failed {
			_, back := putBack(wrote)
			if back != nil {
				back = fmt.Errorf("the edit could not be taken back: %w", back)
			}
			return protocol.DepsEditResult{Diagnostics: r.Diagnostics}, errors.Join(err, back)
		}
		all.Edits = append(all.Edits, r.Edits...)
		all.Declared = appendNew(all.Declared, r.Declared)
		all.Members = append(all.Members, protocol.MemberDeclared{Member: m.Member, Declared: r.Declared})
		all.Changed = appendNew(all.Changed, r.Changed)
		all.Relock = appendNew(all.Relock, r.Relock)
		all.Diagnostics = append(all.Diagnostics, r.Diagnostics...)
	}
	all.Undo = p.undo.keep(wrote)
	return all, nil
}

func isError(d protocol.Diagnostic) bool { return d.Severity == protocol.SeverityError }

// appendNew is to and what of from it lacks, in order.
func appendNew(to, from []string) []string {
	for _, s := range from {
		if !slices.Contains(to, s) {
			to = append(to, s)
		}
	}
	return to
}

// editMember is DepsEdit of one member, and the files it wrote. The caller holds the workspace's edit.
func (p *Pipeline) editMember(ctx context.Context, in protocol.DepsEditParams) (out protocol.DepsEditResult, wrote []undoFile, err error) {
	env := in.Env
	ctx, in.Env = asked(ctx, in.Env, in.Offline), nil
	ctx, end := pack.HoldHosts(ctx) // the plan's hosts are asked more once it is made
	defer end()
	e, loc, err := p.workspace(in.Dir)
	if err != nil {
		return out, nil, err
	}
	w, mgr := e.current()
	id := in.Member
	if id == "" {
		id = loc.Member
	}
	if id == "" && len(w.IDs()) == 1 {
		id = w.IDs()[0]
	}
	if id == "" {
		return out, nil, fmt.Errorf("deps/edit: name the member to edit (-m); %s is in no one member", in.Dir)
	}
	if ids, err := w.Select(id); err == nil && len(ids) == 1 {
		id = ids[0]
	}
	m := w.Member(id)
	if m == nil {
		return out, nil, fmt.Errorf("deps/edit: no member %s", id)
	}
	if m.Primary == "" {
		return out, nil, fmt.Errorf("deps/edit: member %s belongs to no pack", id)
	}
	// The relock after the edit does not write over a lock that cannot be used: nothing is edited.
	var lock json.RawMessage
	whole := false
	if !in.DryRun {
		ls, locks, modes := readLockState(p.cfg.Home, w, false, p.FormFrozen(env))
		if err := ls.editable(p.cfg.Version, in.Update); err != nil {
			return out, nil, err
		}
		lock, whole = locks[m.Primary], modes[m.Primary] == protocol.ResolveFrozen
	}
	_, members, err := depsMembers(w, loc, []string{id})
	if err != nil {
		return out, nil, err
	}
	ctx, grow := p.questionSecrets(ctx, w, in.Dir, env)
	if _, err := mgr.Plan(ctx, pack.PlanRequest{Verb: "deps", Members: members, ReadOnly: true}); err != nil {
		var pe *pack.PlanError
		if errors.As(err, &pe) {
			for _, d := range pe.Diagnostics {
				out.Diagnostics = append(out.Diagnostics, d.Diagnostic)
			}
			return out, nil, nil
		}
		return out, nil, err
	}
	h, err := mgr.Host(m.Primary)
	if err != nil {
		return out, nil, err
	}
	desc, err := h.Describe(ctx)
	if err != nil {
		return out, nil, err
	}
	if !slices.Contains(desc.Methods, "deps/edit") {
		return out, nil, fmt.Errorf("the %s pack does not edit dependencies", m.Primary)
	}
	top := filepath.Join(w.Root, workspace.ManifestName)
	before := map[string][]byte{} // what the pack's edits are of
	for _, f := range []string{top, filepath.Join(m.Dir, workspace.ManifestName)} {
		before[f], _ = os.ReadFile(f)
	}
	params := in
	params.Dir, params.Member, params.DryRun, params.Lock = "", id, false, lock
	if err := h.Call(ctx, "deps/edit", params, &out); err != nil {
		return out, nil, err
	}
	// What the workspace's own manifest says of a version holds for every member.
	if m.Dir != w.Root && slices.ContainsFunc(out.Edits, func(ed protocol.FileEdit) bool { return filepath.Clean(ed.File) == top }) {
		whole = true
	}
	if !in.DryRun {
		_, uses, unread := p.readMembers(ctx, e, grow)
		out.Relock = relockMembers(w, usersToLock(uses, []string{id}, unread), id, whole)
		if !in.Update { // jk update's lock job says it
			out.Diagnostics = append(out.Diagnostics, notLocked(uses, unread, out.Relock)...)
		}
	}
	manifests := map[string]bool{top: true}
	for _, mid := range w.IDs() {
		manifests[filepath.Join(w.Member(mid).Dir, workspace.ManifestName)] = true
	}
	for _, ed := range out.Edits {
		if !manifests[filepath.Clean(ed.File)] {
			return out, nil, fmt.Errorf("the %s pack answered an edit of %s, which is neither a member's %s nor the workspace's", m.Primary, ed.File, workspace.ManifestName)
		}
	}
	if in.DryRun {
		return out, nil, nil
	}
	for _, ed := range out.Edits {
		// An editor or another program wrote it meanwhile: its change is not written over.
		if was, read := before[filepath.Clean(ed.File)]; read {
			if now, _ := os.ReadFile(ed.File); !bytes.Equal(was, now) {
				return protocol.DepsEditResult{}, nil, fmt.Errorf("%s changed while it was being edited, so nothing was written: run it again", ed.File)
			}
		}
	}
	for _, ed := range out.Edits {
		was, err := os.ReadFile(ed.File)
		if err == nil {
			err = writeKeepingMode(ed.File, []byte(ed.Text))
		}
		if err != nil {
			_, _ = putBack(wrote) // an edit is made whole or not at all
			return out, nil, err
		}
		wrote = append(wrote, undoFile{path: ed.File, before: was, after: []byte(ed.Text)})
	}
	return out, wrote, nil
}

// notLocked warns of each of unread that the lock job over planned leaves out, with the members that
// use it. One the job plans fails there, and says so itself.
func notLocked(uses memberUses, unread []unreadMember, planned []string) []protocol.Diagnostic {
	var out []protocol.Diagnostic
	for _, u := range unread {
		left := append(slices.Clone(u.members), uses.users(u.members...)...)
		if !slices.ContainsFunc(u.members, func(id string) bool { return slices.Contains(planned, id) }) {
			out = append(out, u.warning("run `jk lock` once it reads if they use what moved, as the lock keeps the rows of "+strings.Join(left, ", ")))
		}
	}
	return out
}

// usersToLock is the members a lock job resolves beside ids for using one of them: none that uses, or
// is, one of unread, which would fail the job, and none a project outside the workspace has, which
// every job includes by itself.
func usersToLock(uses memberUses, ids []string, unread []unreadMember) []string {
	var fail []string
	for _, u := range unread {
		fail = append(fail, u.members...)
	}
	fail = append(fail, uses.users(fail...)...)
	return slices.DeleteFunc(uses.users(ids...), func(id string) bool {
		return workspace.IsIncluded(id) || slices.Contains(fail, id)
	})
}

// relockMembers is what the lock job after an edit of member id resolves beside its own scope: id,
// its users, whose locks hold what it brings them, and where the lock was whole, every other member of
// id's pack, so that it stays whole (a lock not all of a pack's members answered for is out of date to
// a CI).
func relockMembers(w *workspace.Workspace, users []string, id string, whole bool) []string {
	out := []string{id}
	add := func(m string) {
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	for _, m := range users {
		add(m)
	}
	if whole {
		for _, m := range w.IDs() {
			if slices.Contains(w.Member(m).Packs, w.Member(id).Primary) {
				add(m)
			}
		}
	}
	return out
}

// depsMembers are the members a deps request asks about (its selectors; with none, the member the
// directory is in, else every member) and every member a pack must read to answer: those and
// their dependencies, as pack members.
func depsMembers(w *workspace.Workspace, loc workspace.Location, specs []string) ([]string, []pack.Member, error) {
	var asked []string
	switch {
	case len(specs) == 0 && loc.Member != "" && loc.Member != "." && loc.Start != w.Root:
		asked = []string{loc.Member}
	case len(specs) == 0:
		asked = w.IDs()
	default:
		for _, s := range specs {
			ids, err := w.Select(s)
			if err != nil {
				return nil, nil, err
			}
			asked = append(asked, ids...)
		}
	}
	members, _, err := packMembers(w, withIncluded(w, w.Graph().Closure(asked)), func(protocol.JobEvent) {})
	if err != nil {
		return nil, nil, err
	}
	if len(members) == 0 {
		return nil, nil, errors.New("no selected member belongs to a pack")
	}
	return asked, members, nil
}
