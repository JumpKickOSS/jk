package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/agents"
)

func TestAgentHookHosts(t *testing.T) {
	for _, tc := range []struct {
		name string
		argv []string
		in   string
		want string // a prefix of the reply; "" for none
	}{
		{"claude", []string{"agent-hook", "--deny", "mk"}, `{"tool_name":"Bash","tool_input":{"command":"mk x"}}`, `{"hookSpecificOutput":`},
		{"copilot", []string{"agent-hook", "--host", "copilot", "--deny", "mk"}, `{"toolName":"bash","toolArgs":"{\"command\":\"mk x\"}"}`, `{"additionalContext":`},
		{"copilot read", []string{"agent-hook", "--host", "copilot", "--deny", "mk"}, `{"toolName":"view","toolArgs":{"path":"mk"}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.c.stdin = strings.NewReader(tc.in)
			if code := h.run(tc.argv...); code != 0 {
				t.Fatalf("exit %d", code)
			}
			out := strings.TrimSpace(h.out.String())
			if (tc.want == "") != (out == "") || !strings.HasPrefix(out, tc.want) {
				t.Errorf("reply %q, want %q…", out, tc.want)
			}
		})
	}
}

func TestAgentsGlobalAndPresent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The home is USERPROFILE on Windows, HOME elsewhere (client.userHome).
	h := newHarness(t, map[string]string{"HOME": home, "USERPROFILE": home})
	if code := h.run("agents", "--global", "-R"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	if len(h.d.setups) != 1 {
		t.Fatalf("setups %+v", h.d.setups)
	}
	p := h.d.setups[0]
	if !p.Global || !p.Remove || p.Home != home || !slices.Contains(p.Present, agents.Codex) {
		t.Errorf("params %+v", p)
	}
	h = newHarness(t, map[string]string{})
	if code := h.run("agents", "--global"); code == 0 || len(h.d.setups) != 0 {
		t.Errorf("--global without HOME: exit %d, setups %v", code, h.d.setups)
	}
}

func TestDoctorRunsTheHooks(t *testing.T) {
	root := t.TempDir()
	if _, err := agents.Install(root, agents.Options{Mode: agents.All, Packs: []agents.Pack{{Name: "lang", Deny: []string{"mk"}}}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, ".codex", "hooks.json")); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, nil)
	h.c.getwd = func() (string, error) { return root, nil }
	var argvs [][]string
	h.c.runHook = func(_ context.Context, argv []string, stdin []byte) ([]byte, error) {
		argvs = append(argvs, argv)
		o := agents.ParseHook(strings.Join(argv, " "))
		if o.Host == agents.Copilot {
			return nil, errors.New("exit status 1") // a broken install
		}
		return []byte(agents.Decide(stdin, o)), nil
	}
	h.run("doctor", "-O", "jsonl")
	out := h.out.String()
	for _, want := range []string{
		`"status":"ok","label":"hook claude","detail":"fires: ` + "`mk --version`" + ` gets the reminder (.claude/settings.json)"`,
		`"status":"skip","label":"hook codex","detail":"not wired in ` + strings.Trim(strconv.Quote(root), `"`) + `"`,
		`"status":"fail","label":"hook copilot","detail":"broken: .github/hooks/jk.json runs ` + "`jk agent-hook --host copilot --deny mk`" + `: exit status 1"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %s:\n%s", want, out)
		}
	}
	if len(argvs) != 2 || argvs[0][0] != "jk" || argvs[0][1] != "agent-hook" {
		t.Errorf("ran %v", argvs)
	}
}
