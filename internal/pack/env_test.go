package pack

import (
	"context"
	"strings"
	"testing"
)

// An exec action runs in the job's environment (the submitting client's), not the one the
// manager's shared processes were given; a variable it takes as an input is the keyed value, and
// one keyed as unset is not there at all, though the base environment has it (review C3).
func TestExecRunsInTheJobsEnvironment(t *testing.T) {
	w := newWS(t, []string{"toy"}, withEnv("FROM_DAEMON=1", "TOOL_FLAGS=-tags=integration"))
	m := w.member("m", "toy", `{"envKeyed":["TOOL_FLAGS","KEYED_SET"],"envShown":["FROM_DAEMON","FROM_CLIENT","TOOL_FLAGS","KEYED_SET"]}`, nil)
	job := map[string]string{"FROM_CLIENT": "yes", "KEYED_SET": "v", "PATH": "/usr/bin:/bin"}
	for k, v := range envOf(w) {
		if strings.HasPrefix(k, "JK_TOY_") {
			job[k] = v
		}
	}
	var base []string
	for k, v := range job {
		base = append(base, k+"="+v)
	}
	r, err := w.m.Run(context.Background(), w.s, "job", w.plan(m), RunOptions{Sink: w, Env: base,
		LookupEnv: func(n string) (string, bool) { v, ok := job[n]; return v, ok }}, nil, 0)
	if err != nil || !r.Success {
		t.Fatalf("run: %v %+v", err, r)
	}
	got := w.out("m", "env.txt")
	want := "FROM_DAEMON unset\nFROM_CLIENT=yes\nTOOL_FLAGS unset\nKEYED_SET=v\n"
	if got != want {
		t.Fatalf("the action saw\n%s\nwant\n%s", got, want)
	}
}

func envOf(w *ws) map[string]string {
	out := map[string]string{}
	for _, kv := range w.m.baseEnv() {
		k, v, _ := strings.Cut(kv, "=")
		out[k] = v
	}
	return out
}

// A worker action that asks for the job's environment (Action.jobEnv) is handed it in
// worker/execute's jobEnv, the submitting client's and not the one the worker was started with;
// one that does not ask gets none.
func TestWorkerGetsTheJobsEnvironmentWhenItAsks(t *testing.T) {
	for _, asks := range []bool{true, false} {
		w := newWS(t, []string{"toy"}, withEnv("TOY_FROM_DAEMON=1"))
		cfg := `{"op":"jobenv","jobEnv":true}`
		if !asks {
			cfg = `{"op":"jobenv"}`
		}
		m := w.member("m", "toy", cfg, nil)
		job := []string{"TOY_FROM_CLIENT=yes", "PATH=/usr/bin:/bin"}
		r, err := w.m.Run(context.Background(), w.s, "job", w.plan(m), RunOptions{Sink: w, Env: job}, nil, 0)
		if err != nil || !r.Success {
			t.Fatalf("run: %v %+v", err, r)
		}
		got := w.out("m", "out/all.txt")
		has := strings.Contains(got, "jobenv TOY_FROM_CLIENT=yes\n")
		if has != asks || strings.Contains(got, "TOY_FROM_DAEMON") {
			t.Fatalf("asks %v: the worker was handed\n%s", asks, got)
		}
	}
}
