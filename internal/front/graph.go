package front

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphapi"
	"jumpkick.build/jk/internal/graphask"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// refreshWait is how long graph/status with refresh waits for the exact passes: a first index
// type-checks the workspace for every platform it has files for (seconds on a warm build cache,
// tens of seconds on a cold one). Questions never wait for it: they go through Answer.
const refreshWait = 5 * time.Minute

// graphs adapts the graph service to the daemon's GraphReader (graphapi) and to the MCP tools'
// Graphs backend.
type graphs struct {
	svc   *graphsvc.Service
	stale func(ctx context.Context, root, file string) string
	// tests compiles in the background the tests a question found without exact facts; nil:
	// none (no pipeline).
	tests *testCompiles
	// fresh compiles, before a question is answered, the members whose files changed since
	// their build and that the question's scope touches; nil: none (no pipeline).
	fresh *freshener
}

// view is the workspace's graph after a refresh, for a question: it waits for a pending exact
// pass only within the service's answer budget, and says which tier answered (graphsvc.Answer).
func (g *graphs) view(ctx context.Context, dir string, env map[string]string) (graphsvc.View, error) {
	// Every wait of the question (for the exact pass, a compile, the pass after it) ends by one
	// deadline counted from now.
	ctx = graphsvc.WithAsked(ctx, time.Now())
	actx := graphsvc.WithEnv(ctx, env)
	if g.tests != nil {
		// A first index (jk's Java tree: 8 s) names the members it expects uncompiled once it has
		// read the reports; their build is submitted once the index answered (release), so
		// nothing of it runs beside the index.
		actx = graphsvc.WithUncompiled(actx, g.tests.early)
	}
	v, err := g.svc.Answer(actx, dir)
	// Once the view is made (the early compile adopted, with every member it names) and the
	// question answered from it, or the index failed: an early compile waiting for it may start.
	defer g.tests.releaseAfter(ctx, v.Root)
	if err != nil {
		return v, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	v, line := g.fresh.bring(ctx, v, func() (graphsvc.View, error) { return g.svc.Answer(graphsvc.WithEnv(ctx, env), dir) })
	v.AddNote(line)
	g.tests.outdated(v.Root, v.Outdated)
	v.AddNote(g.tests.ensureFor(v.Root, v.Uncompiled, v.Unplanned, func() []string { return touchedMembers(ctx, v) }))
	v.AddNote(g.tests.failedOver(v.Root, v.Unwritten))
	return v, nil
}

// settled is the graph after every pending exact pass landed, waiting at most refreshWait (then
// the latest graph, its pass named in the note).
func (g *graphs) settled(ctx context.Context, dir string, env map[string]string) (graphsvc.View, error) {
	wctx, cancel := context.WithTimeout(graphsvc.WithEnv(ctx, env), refreshWait)
	defer cancel()
	v, err := g.svc.Settled(wctx, dir)
	if err != nil && v.Graph != nil && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return v, nil
	}
	if err != nil {
		return v, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	return v, nil
}

// memoryWaitLine says how long a question's refresh waited for its turn under the graphs' memory
// budget; "" under memoryWaitSaid.
func memoryWaitLine(d time.Duration) string {
	if d < memoryWaitSaid {
		return ""
	}
	return fmt.Sprintf("waited %s for graph memory: another workspace's heavy refresh held the budget", d.Round(100*time.Millisecond))
}

// memoryWaitSaid: a shorter wait goes unsaid.
const memoryWaitSaid = 100 * time.Millisecond

// answerTier is the view's tier in wire form.
func answerTier(v graphsvc.View) protocol.GraphAnswerTier {
	t := protocol.GraphAnswerTier{Tier: v.Tier, AskAgainMs: v.AskAgain.Milliseconds(), MemoryWaitMs: v.MemoryWait.Milliseconds(), Lead: v.Lead}
	for _, p := range v.Passes {
		t.Passes = append(t.Passes, wirePass(p))
	}
	return t
}

func wirePass(p graphsvc.PassProgress) protocol.GraphPass {
	return protocol.GraphPass{Member: p.Member, Running: p.Running, ElapsedMs: p.Elapsed.Milliseconds(),
		ExpectedMs: p.Expected.Milliseconds(), First: p.First}
}

func (g *graphs) reader() graphapi.Reader {
	return graphapi.Reader{
		Graph: func(ctx context.Context, dir string, env map[string]string) (graphapi.View, error) {
			v, err := g.view(ctx, dir, env)
			return graphapi.View{Graph: v.Graph, Root: v.Root, Note: v.Note, Lead: v.Lead, Tier: answerTier(v),
				MovesFile: func(file string) bool { return g.movesFile(ctx, dir, file) },
				For: func(c graph.Coverage) (string, protocol.GraphAnswerTier) {
					a := v.For(c)
					a.Lead = v.Lead // the freshener's, said of this view
					return a.Note, answerTier(a)
				}}, err
		},
		Status: g.status,
		Stale:  g.stale,
	}
}

// Graph is tools.Graphs. An MCP question carries its client's environment (mcp.EnvOf: jk mcp's
// is the agent's) as jk code carries the shell's: the exact passes it needs run in it. A
// question without one is answered in the workspace's last asker's (graphsvc.WithEnv).
func (g *graphs) Graph(ctx context.Context, dir string) (tools.GraphView, error) {
	v, err := g.view(ctx, dir, mcp.EnvOf(ctx))
	if err != nil {
		var re *rpc.Error
		if errors.As(err, &re) {
			return tools.GraphView{}, errors.New(re.Message)
		}
		return tools.GraphView{}, err
	}
	// The agent's only channel: what jk code carries as memoryWaitMs is said in the note.
	v.AddNote(memoryWaitLine(v.MemoryWait))
	aliases, err := workspace.GraphAliases(v.Root)
	if err != nil {
		return tools.GraphView{}, err
	}
	return tools.GraphView{Graph: v.Graph, Root: v.Root, Note: v.Note, Lead: v.Lead, Tier: v.Tier, Aliases: aliases, Search: v.Search,
		For:       func(c graph.Coverage) string { return v.For(c).Note },
		Stale:     func(file string) string { return g.stale(ctx, v.Root, file) },
		MovesFile: func(file string) bool { return g.movesFile(ctx, dir, file) }}, nil
}

// movesFile reports whether a rename of the workspace file p moves it and rewrites its
// importers: a pack of its member takes it and says what moving it edits.
func (g *graphs) movesFile(ctx context.Context, dir, p string) bool {
	own, err := g.svc.OwnerOf(ctx, dir, p)
	return err == nil && own.Pack != "" && own.Rules != nil && own.Rules.FileMoves != nil && own.Rules.FileMoves.Edits
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// status answers graph/status.
func (g *graphs) status(ctx context.Context, dir string, env map[string]string, refresh bool) (protocol.GraphStatusResult, error) {
	if refresh {
		if _, err := g.settled(ctx, dir, env); err != nil {
			return protocol.GraphStatusResult{}, err
		}
	}
	st, err := g.svc.Status(ctx, dir)
	if err != nil {
		return protocol.GraphStatusResult{}, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	out := protocol.GraphStatusResult{Workspace: st.Root, State: "none", Active: st.Active}
	if st.Active {
		out.ActiveUntil = ms(st.ActiveUntil)
	}
	if !st.Indexed {
		return out, nil
	}
	out.State = "ready"
	out.Files, out.Nodes, out.Edges, out.PartialFiles, out.OutlineFiles = st.Files, st.Nodes, st.Edges, st.PartialFiles, st.OutlineFiles
	out.StoppedFiles = st.StoppedFiles
	out.IndexedAt, out.IndexMs = ms(st.IndexedAt), st.IndexWall.Milliseconds()
	out.RefreshedAt, out.RefreshMs = ms(st.RefreshedAt), st.RefreshWall.Milliseconds()
	out.SnapshotPath = st.Snapshot
	var notes []string
	for _, m := range st.Members {
		out.ExactFiles += m.ExactFiles
		out.Members = append(out.Members, memberStatus(m))
	}
	out.SyntacticFiles = max(0, out.Files-out.ExactFiles-out.OutlineFiles)
	out.Tier = statusTier(st)
	if st.Extracted > 0 || st.CacheHits > 0 {
		notes = append(notes, fmt.Sprintf("this daemon parsed %d files and read %d from the cache", st.Extracted, st.CacheHits))
	}
	out.Note = strings.Join(notes, "; ")
	return out, nil
}

// memberStatus is a member's line of the graph status: exact or not, and why not in a note (the
// pass failed, is pending, was never planned, no pack offers it, or what it reported).
func memberStatus(m graphsvc.MemberStatus) protocol.GraphMemberStatus {
	ms := protocol.GraphMemberStatus{Member: m.Dir, Packs: slices.Clone(m.ExactPacks), Exact: len(m.ExactPacks) > 0 && m.ExactErr == "" && !m.Pending && m.ExactFiles > 0}
	switch {
	case m.ExactErr != "":
		// The failure first, then what runs it again (graphsvc, failed.go), as the answer says.
		ms.Note = "exact pass failed: " + firstLineOf(m.ExactErr)
		if m.Again != "" {
			ms.Note += "; " + m.Again
		}
		if m.Pending {
			ms.Note += " (" + cmp.Or(m.Progress, "exact pass pending") + ")"
			p := wirePass(m.Pass)
			p.Member = m.Dir
			ms.Pass = &p
		}
	case m.Pending:
		ms.Note = cmp.Or(m.Progress, "exact pass pending")
		p := wirePass(m.Pass)
		p.Member = m.Dir
		ms.Pass = &p
	case m.Unplanned:
		ms.Note = "not built by this jk yet: a build of it gives its exact facts (a question that needs them compiles it in the background)"
	case len(m.ExactPacks) == 0:
		ms.Note = "no pack offers exact facts"
	default:
		ms.Note = fmt.Sprintf("%d of %d files exact", m.ExactFiles, m.Files)
		if m.Diagnostics > 0 {
			// What kept the rest from exact, when the pass said: an answer with none of the
			// member's files exact otherwise reads as a pass that found nothing to say.
			first := firstLineOf(m.FirstDiag)
			if r := []rune(first); len(r) > 200 {
				first = string(r[:200]) + "…"
			}
			ms.Note += fmt.Sprintf("; the exact pass reported %d problem%s, first: %s", m.Diagnostics, plural(m.Diagnostics), first)
		}
	}
	return ms
}

func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// statusTier is the tier of the code files' facts, counted as answers count them: exact when every
// one a type checker here can read has its facts for its current content and no exact pass is
// pending, failed or yet to land, syntactic when none has any, else mixed. A file that no build
// compiles, or of a language no checker here reads, keeps no answer from being exact, and the
// workspace neither; the files only the outline tier reads (a manifest, a page of prose) are no code.
func statusTier(st graphsvc.Status) string {
	exact, all := 0, true
	for _, m := range st.Members {
		exact += m.ExactFiles
		if len(m.ExactPacks) > 0 && (m.Pending || m.ExactErr != "" || m.ExactAt.IsZero()) {
			all = false
		}
	}
	switch {
	case exact == 0:
		return "syntactic"
	case all && st.UncheckedFiles == 0:
		return "exact"
	}
	return "mixed"
}

// touchedMembers is the members of the never-compiled files the question asked with ctx touches
// (inScope: its files, or files spelling its names); nil when it names none, or when nothing is
// uncompiled.
func touchedMembers(ctx context.Context, v graphsvc.View) []string {
	if len(v.Uncompiled)+len(v.Unplanned) == 0 {
		return nil
	}
	a := graphask.Of(ctx)
	if len(a.Files) == 0 && len(a.Names) == 0 {
		return nil
	}
	var out []string
	for _, m := range []map[string][]string{v.Uncompiled, v.Unplanned} {
		for d := range inScope(v.Root, m, a) {
			if !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	slices.Sort(out)
	return out
}
