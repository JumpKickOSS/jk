package tools

import (
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/mcp/mcptest"
)

// outwardJobs is the fake jobs backend with the front's outward rule: an upload, an install.
type outwardJobs struct{ *fakeJobs }

func (o outwardJobs) JobKinds() []string { return append(o.fakeJobs.JobKinds(), "install") }

func (o outwardJobs) Outward(spec JobSpec) bool {
	return spec.Kind == "install" || spec.Kind == "publish" && spec.Publish != nil && spec.Publish.Upload
}

func outwardRig(t *testing.T) *rig {
	r := newRig(t)
	r.b.Jobs = outwardJobs{r.jobs}
	return r
}

// decisionID is the decision a NEEDS-YOU answer names.
func decisionID(t *testing.T, text string) string {
	t.Helper()
	i := strings.Index(text, "build(decision=")
	if !strings.HasPrefix(text, "NEEDS-YOU ") || i < 0 {
		t.Fatalf("not a decision: %q", text)
	}
	return strings.TrimSuffix(text[i+len("build(decision="):], ")\n")
}

func TestOutwardJobsWaitForAPerson(t *testing.T) {
	both(t, func(t *testing.T, tr string) {
		r := outwardRig(t)
		r.b.Timing.Second = time.Millisecond // a wait of 240 ms on an open decision
		c, _ := r.client(t, tr, nil)         // a host that cannot ask
		install := map[string]any{"kind": "install", "dir": r.dir, "goal": "ship it"}
		res := c.Tool("build", install)
		if res.IsError || !strings.Contains(res.Text, "Run install of every member in "+r.dir) || !strings.Contains(res.Text, "(goal: ship it)") {
			t.Fatalf("install from a host that cannot ask: %+v", res)
		}
		if n := len(r.jobs.all()); n != 0 {
			t.Fatalf("%d jobs started before the decision", n)
		}
		id := decisionID(t, res.Text)
		// The agent cannot answer it through the tools; resuming an open one waits, then says so again.
		if res := c.Tool("build", map[string]any{"decision": id}); !strings.HasPrefix(res.Text, "NEEDS-YOU ") || len(r.jobs.all()) != 0 {
			t.Fatalf("resume of an open decision: %+v", res)
		}
		if !r.queue.Answer(id, true, "dashboard") {
			t.Fatal("decision not open")
		}
		if res := c.Tool("build", map[string]any{"decision": id}); res.IsError {
			t.Fatalf("resume after accept: %+v", res)
		}
		if jobs := r.jobs.all(); len(jobs) != 1 || jobs[0].Kind != "install" {
			t.Fatalf("jobs %+v", jobs)
		}
		if res := c.Tool("build", map[string]any{"decision": id}); !strings.Contains(res.Text, "already") || len(r.jobs.all()) != 1 {
			t.Errorf("a decision runs once: %+v", res)
		}
		// Building and testing never ask; a publish dry run does not either.
		for _, args := range []map[string]any{{"kind": "build", "dir": r.dir}, {"kind": "test", "dir": r.dir}} {
			if res := c.Tool("build", args); res.IsError || strings.HasPrefix(res.Text, "NEEDS-YOU") {
				t.Errorf("%v: %+v", args, res)
			}
		}
		if res := c.Tool("publish", map[string]any{"dir": r.dir}); res.IsError || strings.HasPrefix(res.Text, "NEEDS-YOU") {
			t.Errorf("publish dry run: %+v", res)
		}
		n := len(r.jobs.all())
		res = c.Tool("publish", map[string]any{"dir": r.dir, "upload": true})
		if !strings.HasPrefix(res.Text, "NEEDS-YOU Run publish (upload) of every member") || len(r.jobs.all()) != n {
			t.Fatalf("publish upload: %+v", res)
		}
		id = decisionID(t, res.Text)
		r.queue.Answer(id, false, "cli")
		if res := c.Tool("build", map[string]any{"decision": id}); !strings.HasPrefix(res.Text, "DECLINED ") || len(r.jobs.all()) != n {
			t.Errorf("declined: %+v", res)
		}
		// Reached through call, the same decision is asked.
		res = c.Tool("call", map[string]any{"tool": "publish", "args": map[string]any{"dir": r.dir, "upload": true}})
		if !strings.Contains(res.Text, "NEEDS-YOU Run publish (upload)") || len(r.jobs.all()) != n {
			t.Errorf("publish through call: %+v", res)
		}
	})
}

func TestOutwardJobsAskAHostThatCan(t *testing.T) {
	init := map[string]any{"capabilities": map[string]any{"elicitation": map[string]any{}}}
	for _, tc := range []struct {
		answer string
		runs   bool
	}{{"accept", true}, {"decline", false}} {
		t.Run(tc.answer, func(t *testing.T) {
			r := outwardRig(t)
			c, _ := r.client(t, "http", init)
			var asked []string
			c.Answer = func(m mcptest.Message) (any, bool) {
				msg, _ := m.Params["message"].(string)
				asked = append(asked, msg)
				return map[string]any{"action": tc.answer, "content": map[string]any{"confirm": tc.answer == "accept"}}, true
			}
			res := c.Tool("build", map[string]any{"kind": "install", "dir": r.dir})
			if len(asked) != 1 || !strings.HasPrefix(asked[0], "Run install of every member") {
				t.Fatalf("asked %q", asked)
			}
			ran := slices.ContainsFunc(r.jobs.all(), func(s JobSpec) bool { return s.Kind == "install" })
			if ran != tc.runs || tc.runs && res.IsError || !tc.runs && !strings.HasPrefix(res.Text, "DECLINED ") {
				t.Errorf("ran %v: %+v", ran, res)
			}
		})
	}
}
