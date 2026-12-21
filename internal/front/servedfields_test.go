package front

import (
	"context"
	"io"
	"reflect"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// servedJobs records the jobs the tools ask for, with this jkd's kinds.
type servedJobs struct{ *fakeJobs }

func (servedJobs) JobKinds() []string { return (&mcpBackends{}).JobKinds() }
func (servedJobs) Publishes() bool    { return true }

// toolSide are the arguments of a job tool that the tool itself consumes, so nothing of them
// reaches the daemon's job: each with what reads it.
var toolSide = map[string]string{
	"wait":      "the call parks for the verdict or answers the job's id at once",
	"timeout_s": "bounds the park",
	"goal":      "names the task in the question a confirmed job asks",
	"jid":       "waits on a job already started",
	"id":        "rereads an earlier verdict",
	"decision":  "resumes a question the call asked",
}

// companions are arguments a field is only served with: check is format's.
var companions = map[string]map[string]any{"check": {"kind": "format"}}

// samples are values a field takes that differ from what a call without it asks for.
var samples = map[string]any{"kind": "build", "upload": true}

// Every argument a job tool's schema advertises reaches the job this jkd submits, or is one the
// tool consumes (toolSide): an argument the daemon refuses, or drops, fails here, so no card
// offers what this jkd does not serve (build's affected was refused on every call, and deadline_s
// was parsed and read by nothing).
func TestEveryJobFieldIsServed(t *testing.T) {
	jobs := servedJobs{&fakeJobs{live: map[int64]tools.JobSpec{}}}
	set := tools.New(tools.Backends{Jobs: jobs})
	s, err := mcp.NewServer(mcp.Options{Catalog: set, Version: "0.1.0-test", AllTools: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	c, _ := mcptest.NewStdio(t, func(ctx context.Context, rd io.Reader, w io.Writer) error {
		return s.ServeStdio(ctx, rd, w, "")
	})
	if m := c.Initialize(nil); m.Error != nil {
		t.Fatalf("initialize: %s", m.Raw)
	}
	dir := t.TempDir()
	// submit calls the tool and answers the job the daemon would run, false when none was asked.
	submit := func(t *testing.T, tool string, args map[string]any) (protocol.SubmitParams, bool) {
		t.Helper()
		before := len(jobs.submits())
		if res := c.Tool(tool, args); res.Err != nil || res.IsError {
			t.Errorf("%s(%v): %s", tool, args, res.Text)
			return protocol.SubmitParams{}, false
		}
		subs := jobs.submits()
		if len(subs) == before {
			return protocol.SubmitParams{}, false
		}
		p, err := jobParams(subs[len(subs)-1])
		if err != nil {
			t.Fatalf("%s(%v) is refused by this jkd: %v", tool, args, err)
		}
		return p, true
	}
	walked := 0
	for _, tl := range set.Tools() {
		sp := tl.Spec()
		advertised := map[string]bool{}
		for _, p := range append(slices.Clone(sp.Input.Properties), sp.Quiet...) {
			advertised[p.Name] = true
		}
		if !advertised["dir"] || !advertised["wait"] {
			continue // no job tool: a job tool takes the checkout and whether to wait
		}
		baseline, ok := submit(t, sp.Name, map[string]any{"dir": dir, "wait": false})
		if !ok {
			continue
		}
		walked++
		t.Run(sp.Name, func(t *testing.T) {
			for _, p := range append(slices.Clone(sp.Input.Properties), sp.Quiet...) {
				if _, ok := toolSide[p.Name]; ok || p.Name == "dir" {
					continue
				}
				args := map[string]any{"dir": dir, "wait": false}
				want := baseline
				for k, v := range companions[p.Name] {
					args[k] = v
				}
				if len(companions[p.Name]) > 0 {
					want, _ = submit(t, sp.Name, args)
				}
				args[p.Name] = sampleOf(p)
				got, ok := submit(t, sp.Name, args)
				if !ok {
					t.Errorf("%s(%s=%v) started no job", sp.Name, p.Name, args[p.Name])
					continue
				}
				if reflect.DeepEqual(got, want) {
					t.Errorf("%s advertises %s, but nothing of it reaches the job this jkd runs: delete it from the schema, or list it in toolSide with what reads it", sp.Name, p.Name)
				}
			}
		})
	}
	if walked == 0 {
		t.Fatal("no tool started a job")
	}
	// toolSide names only arguments some tool still advertises.
	for name := range toolSide {
		found := false
		for _, tl := range set.Tools() {
			sp := tl.Spec()
			for _, p := range append(slices.Clone(sp.Input.Properties), sp.Quiet...) {
				found = found || p.Name == name
			}
		}
		if !found {
			t.Errorf("toolSide names %s, which no tool advertises", name)
		}
	}
}

func sampleOf(p mcp.Prop) any {
	if v, ok := samples[p.Name]; ok {
		return v
	}
	switch p.Schema.Type {
	case "array":
		return []any{"a"}
	case "integer":
		return 7
	case "boolean":
		return true
	case "object":
		return map[string]any{"A": "1"}
	}
	if len(p.Schema.Enum) > 0 {
		return p.Schema.Enum[len(p.Schema.Enum)-1]
	}
	return "a"
}

// A job jkd starts by itself (a build a graph question needs) is submitted with jkd's own trigger,
// which never uploads to a remote cache; an agent's job is the MCP's.
func TestOwnJobsCarryJkdsTrigger(t *testing.T) {
	for _, c := range []struct {
		own  bool
		want string
	}{{true, protocol.TriggerJkd}, {false, "mcp"}} {
		p, err := jobParams(tools.JobSpec{Kind: "build", Dir: t.TempDir(), Own: c.own, Env: map[string]string{"GITHUB_ACTIONS": "true"}})
		if err != nil || p.Trigger != c.want {
			t.Errorf("own %v: trigger %q (%v), want %q", c.own, p.Trigger, err, c.want)
		}
	}
}
