package front

import (
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/devloop"
)

func TestWSLNames(t *testing.T) {
	// "Ubuntu\r\nFedora\r\n" in UTF-16LE with a byte-order mark, as wsl.exe -l -q writes it.
	in := []byte{0xff, 0xfe}
	for _, r := range "Ubuntu\r\nFedora\r\n" {
		in = append(in, byte(r), 0)
	}
	got := wslNames(in)
	if len(got) != 2 || got[0] != "Ubuntu" || got[1] != "Fedora" {
		t.Fatalf("%q", got)
	}
}

// run start's judgment of an app that names no port: a silent first three seconds is not started
// (CI's Windows e2e read a loaded runner's late first line as a program that serves nothing), a
// quiet one after a line is, and a deadline shorter than the silent wait ends it there.
func TestStartedWithoutPortWaitsOutASilentStart(t *testing.T) {
	t0 := time.Unix(1000, 0)
	far := t0.Add(time.Minute)
	if startedWithoutPort(t0, time.Time{}, t0.Add(4*time.Second), far) {
		t.Error("silent for 4 s: started")
	}
	if !startedWithoutPort(t0, time.Time{}, t0.Add(devloop.SilentFactor*devloop.QuietReady), far) {
		t.Error("silent for the whole silent wait: not started")
	}
	if !startedWithoutPort(t0, t0.Add(time.Second), t0.Add(time.Second+devloop.QuietReady), far) {
		t.Error("quiet after a line: not started")
	}
	// A server still logging its start-up at 5 s (the old rule said STARTED at 3 s, port or not).
	if startedWithoutPort(t0, t0.Add(4500*time.Millisecond), t0.Add(5*time.Second), far) {
		t.Error("still printing at 5 s: started")
	}
	near := t0.Add(5 * time.Second)
	if startedWithoutPort(t0, time.Time{}, near.Add(-time.Millisecond), near) || !startedWithoutPort(t0, time.Time{}, near, near) {
		t.Error("a deadline before the silent wait does not end it")
	}
}

// An app run start begins gets the environment of the client that asked (an agent's, sent by
// jk mcp), else the daemon's minimal one, less jk's own secrets either way: a service-installed
// daemon holds a whole shell's environment, and an agent's may hold the remote cache's token.
func TestAppEnvKeepsTheDaemonsSecrets(t *testing.T) {
	t.Setenv("JK_CACHE_REMOTE_TOKEN", "canary-remote")
	t.Setenv("SOME_CLOUD_SECRET", "canary-cloud")
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"the daemon's", nil, ""},
		{"the agent's", map[string]string{"JK_CACHE_REMOTE_TOKEN": "canary-agent", "E2E_MARK": "agent"}, "E2E_MARK=agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := appEnv(tc.env)
			for _, kv := range got {
				if strings.HasPrefix(kv, "JK_CACHE_REMOTE_TOKEN=") || strings.HasPrefix(kv, "SOME_CLOUD_SECRET=") {
					t.Errorf("an app's environment holds %s", kv)
				}
			}
			if tc.want != "" && !slices.Contains(got, tc.want) {
				t.Errorf("%v lacks %s", got, tc.want)
			}
		})
	}
}
