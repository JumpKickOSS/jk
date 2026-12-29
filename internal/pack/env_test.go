package pack

import (
	"context"
	"maps"
	"strconv"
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
		if strings.HasPrefix(k, "JK_TOY_") || k == "GORACE" { // GORACE: the race detector's exit sleep stays off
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

// An exec's own value may hold the job's of a variable it takes as an input (${env:<name>}): the pack
// says which comes first. One that does not name it so gives way to the job's.
func TestExecEnvHoldsTheJobsValue(t *testing.T) {
	w := newWS(t, []string{"toy"})
	m := w.member("m", "toy", `{"envKeyed":["OPTS","PLAIN","NONE"],"envShown":["OPTS","PLAIN","NONE"],`+
		`"envSet":{"OPTS":"-Dours=1 ${env:OPTS}","PLAIN":"ours","NONE":"-Dours=1 ${env:NONE}"}}`, nil)
	job := map[string]string{"OPTS": "-Xmx1g ${memoryMiB} ${env:PLAIN}", "PLAIN": "theirs"}
	base := []string{"PATH=/usr/bin:/bin"}
	for k, v := range envOf(w) {
		if strings.HasPrefix(k, "JK_TOY_") || k == "GORACE" {
			base = append(base, k+"="+v)
		}
	}
	for k, v := range job {
		base = append(base, k+"="+v)
	}
	r, err := w.m.Run(context.Background(), w.s, "job", w.plan(m), RunOptions{Sink: w, Env: base,
		LookupEnv: func(n string) (string, bool) { v, ok := job[n]; return v, ok }}, nil, 0)
	if err != nil || !r.Success {
		t.Fatalf("run: %v %+v", err, r)
	}
	if got, want := w.out("m", "env.txt"), "OPTS=-Dours=1 -Xmx1g ${memoryMiB} ${env:PLAIN}\nPLAIN=theirs\nNONE=-Dours=1 \n"; got != want {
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

// jk's own secrets (internal/secrets) reach no action's processes or jobEnv: a test keeps the rest
// of the caller's environment, never a repository's login or the signing passphrase. A step that
// names the passphrase (Action.secrets) is handed it only when the job publishes; a variable an
// action takes as an input (a manifest that forwards a credential by name) is still the keyed value.
func TestJksOwnSecretsReachNoProcess(t *testing.T) {
	job := map[string]string{"PATH": "/usr/bin:/bin", "KEEP_ME": "yes", "JK_REPO_CORP_TOKEN": "repo-secret",
		"JK_GPG_PASSPHRASE": "gpg-secret", "JK_REPO_FWD_TOKEN": "forwarded"}
	w := newWS(t, []string{"toy"})
	for k, v := range envOf(w) {
		if strings.HasPrefix(k, "JK_TOY_") || k == "GORACE" { // GORACE: the race detector's exit sleep stays off
			job[k] = v
		}
	}
	var base []string
	for k, v := range job {
		base = append(base, k+"="+v)
	}
	lookup := func(n string) (string, bool) { v, ok := job[n]; return v, ok }
	m := w.member("m", "toy", `{"envKeyed":["JK_REPO_FWD_TOKEN"],"envShown":["KEEP_ME","JK_REPO_CORP_TOKEN","JK_GPG_PASSPHRASE","JK_REPO_FWD_TOKEN"]}`, nil)
	r, err := w.m.Run(context.Background(), w.s, "job", w.plan(m), RunOptions{Sink: w, Env: base, LookupEnv: lookup}, nil, 0)
	if err != nil || !r.Success {
		t.Fatalf("run: %v %+v", err, r)
	}
	if got, want := w.out("m", "env.txt"), "KEEP_ME=yes\nJK_REPO_CORP_TOKEN unset\nJK_GPG_PASSPHRASE unset\nJK_REPO_FWD_TOKEN=forwarded\n"; got != want {
		t.Fatalf("the exec saw\n%s\nwant\n%s", got, want)
	}

	for _, tc := range []struct {
		publishing bool
		secrets    string
		want       string
	}{
		{false, `[]`, ""},
		{false, `["JK_GPG_PASSPHRASE"]`, ""},
		{true, `[]`, ""},
		{true, `["JK_GPG_PASSPHRASE","JK_REPO_CORP_TOKEN"]`, "jobenv JK_GPG_PASSPHRASE=gpg-secret\n"},
	} {
		w := newWS(t, []string{"toy"})
		m := w.member("m", "toy", `{"op":"jobenv","jobEnv":true,"secrets":`+tc.secrets+`}`, nil)
		r, err := w.m.Run(context.Background(), w.s, "job", w.plan(m), RunOptions{Sink: w, Env: base, Publishing: tc.publishing}, nil, 0)
		if err != nil || !r.Success {
			t.Fatalf("run: %v %+v", err, r)
		}
		var got strings.Builder
		for _, l := range strings.SplitAfter(w.out("m", "out/all.txt"), "\n") {
			if strings.HasPrefix(l, "jobenv JK_") {
				got.WriteString(l)
			}
		}
		if got.String() != tc.want {
			t.Errorf("publishing %v, secrets %s: the worker was handed\n%s\nwant\n%s", tc.publishing, tc.secrets, got.String(), tc.want)
		}
	}
}

// A variable whose name Windows allows but a shell does not ("IntelliJ IDEA", which JetBrains'
// installer sets; "ProgramFiles(x86)") is an env input like any other: the plan validates, the
// action is keyed on it and sees it (JK-BAN4V: a Go test step keying the whole job environment
// failed to plan). Only "=" and NUL make a name no platform's environment can hold.
func TestEnvInputNamesWhatWindowsAllows(t *testing.T) {
	for _, name := range []string{"IntelliJ IDEA", "ProgramFiles(x86)", "A\tB"} {
		t.Run(name, func(t *testing.T) {
			w := newWS(t, []string{"toy"})
			m := w.member("m", "toy", `{"envKeyed":[`+strconv.Quote(name)+`],"envShown":[`+strconv.Quote(name)+`]}`, nil)
			job := map[string]string{name: "C:\\JetBrains\\bin;", "PATH": "/usr/bin:/bin"}
			for k, v := range envOf(w) {
				if strings.HasPrefix(k, "JK_TOY_") || k == "GORACE" { // GORACE: the race detector's exit sleep stays off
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
			if got, want := w.out("m", "env.txt"), name+"=C:\\JetBrains\\bin;\n"; got != want {
				t.Fatalf("the action saw %q, want %q", got, want)
			}
		})
	}
}

// TestSelectEnv: a name is taken as it is written, or on Windows in any letter case and given as it
// was asked for; a prefix in any letter case everywhere.
func TestSelectEnv(t *testing.T) {
	env := map[string]string{"HOME": "h", "home": "x", "Path": "p", "tool_a": "1", "TOOL_B": "2", "Tool_C": "3", "TOO": "4", "OTHER": "5"}
	for _, c := range []struct {
		patterns []string
		windows  bool
		want     map[string]string
	}{
		{[]string{"HOME", "PATH", "tool_*"}, false, map[string]string{"HOME": "h", "tool_a": "1", "TOOL_B": "2", "Tool_C": "3"}},
		{[]string{"HOME", "PATH", "tool_*"}, true, map[string]string{"HOME": "h", "PATH": "p", "tool_a": "1", "TOOL_B": "2", "Tool_C": "3"}},
		{[]string{"*"}, false, env},
		{[]string{"*"}, true, env},
		{[]string{"NONE"}, true, nil},
	} {
		if got := selectEnv(c.patterns, env, c.windows); !maps.Equal(got, c.want) || c.want == nil && got != nil {
			t.Errorf("%q, windows %v: %v, want %v", c.patterns, c.windows, got, c.want)
		}
	}
}
