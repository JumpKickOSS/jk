package nodepack

import (
	"os"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// keyedOn reports whether the action's key holds the variable.
func keyedOn(a *protocol.Action, name string) bool {
	return slices.ContainsFunc(a.Key.Material, func(k protocol.KeyItem) bool { return slices.Contains(k.Env, name) })
}

func TestScriptKeys(t *testing.T) {
	keys := func(windows bool, env map[string]string) map[string]string {
		out := map[string]string{}
		for _, k := range scriptKeys(env, windows) {
			if k.Value != nil || len(k.Env) != 1 {
				t.Errorf("%+v: want a digest and one variable", k)
			}
			if _, ok := out[k.Name]; ok {
				t.Errorf("%s twice", k.Name)
			}
			out[k.Name] = k.Digest
		}
		return out
	}
	for name, want := range map[string]bool{
		"API_URL": true, "NODE_ENV": true, "CI": true, "TERM": true, "NO_COLOR": true, "HOME": true, "PATH": true, "TZ": true, "LANG": true, "npm_config_registry": true, "GITHUB_RUN_ID": true,
		"PWD": false, "SHLVL": false, "_": false, "SSH_AUTH_SOCK": false, "SSH_CLIENT": false, "WT_SESSION": false, "TMUX_PANE": false, "KITTY_PID": false, "=C:": false,
		"CLAUDE_CODE_SESSION_ID": false, "JK_CACHE_REMOTE_TOKEN": false,
		"JK_AGENT": false, "JK_CACHE_REMOTE": false, "JK_CACHE_REMOTE_WRITE": false,
	} {
		a, b, none := keys(false, map[string]string{name: "a"}), keys(false, map[string]string{name: "b"}), keys(false, nil)
		if want && (len(a) != 1 || a["env "+name] == b["env "+name]) || !want && len(a) != 0 || len(none) != 0 {
			t.Errorf("%s: keyed as %v and %v, want keyed %v", name, a, b, want)
		}
		// Set to nothing is not unset: a script can tell.
		if empty := keys(false, map[string]string{name: ""}); want && len(empty) != 1 {
			t.Errorf("%s, empty, is not keyed", name)
		}
	}
	if got := keys(true, map[string]string{"Path": "x", "PATH": "x"}); len(got) != 1 {
		t.Errorf("Windows' PATH under two names: %v", got)
	}
	sep := string(os.PathListSeparator)
	if a, b := keys(false, map[string]string{"PATH": "/run/fnm_multishells/1_2/bin" + sep + "/usr/bin"}), keys(false, map[string]string{"PATH": "/usr/bin"}); a["env PATH"] != b["env PATH"] {
		t.Error("the shell's own link of fnm's keys the PATH")
	}
}

// Every variable that keys nothing is told to the person, and the list has its reason for each.
func TestSessionEnvIsDocumented(t *testing.T) {
	b, err := os.ReadFile("../../docs/user/workbench.md")
	if err != nil {
		t.Fatal(err)
	}
	for name, why := range sessionEnv {
		if why == "" {
			t.Errorf("%s has no reason", name)
		}
		if !strings.Contains(string(b), "`"+name+"`") {
			t.Errorf("docs/user/workbench.md does not list `%s`", name)
		}
	}
}

// A script gets its package's directory as PWD and nothing of how jk was asked, not the caller's, which
// its key leaves out.
func TestScriptsGetTheirOwnPWD(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"package-lock.json": "{}", "package.json": `{"scripts":{"build":"tsc","typecheck":"tsc --noEmit","test":"vitest run"}}`})
	res := readAndPlan(t, dir, "", "build", nil, map[string]string{"PWD": "/elsewhere", "JK_AGENT": "1"})
	n := 0
	for _, a := range res.Actions {
		if a.Kind == KindInstall {
			continue
		}
		n++
		if got := a.Run.Exec.Env["PWD"]; got != dir {
			t.Errorf("%s: PWD=%q, want %q", a.ID, got, dir)
		}
		if got, ok := a.Run.Exec.Env["JK_AGENT"]; !ok || got != "" {
			t.Errorf("%s: JK_AGENT=%q (set %v), want it empty", a.ID, got, ok)
		}
	}
	if n != 3 {
		t.Errorf("%d scripts planned, want 3", n)
	}
}
