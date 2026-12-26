package e2e

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/agents"
)

// A group root ([workspaces]) runs a verb over its members, one job each, all at once, printed in
// the order the root lists them: the excluded member is named with its reason and the profile that adds it back; -p
// with that profile runs it, and its failure fails the run without stopping the others; -m picks
// members by name; jk clean cleans each; a verb that belongs to one workspace is refused; a listed
// member with no project refuses the run.
func TestGroupRoot(t *testing.T) {
	e := newEnv(t)
	// The group lies in somebody else's project, which none of its verbs may take for its own.
	outer := t.TempDir()
	write(t, filepath.Join(outer, "go.mod"), "module example.com/outer\n\ngo 1.25\n")
	root := filepath.Join(outer, "work", "group")
	mod := func(dir, name string, broken bool) {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(root, dir, "go.mod"), "module example.com/"+name+"\n\ngo 1.25\n")
		body := "package " + name + "\n\nfunc Answer() int { return 42 }\n"
		if broken {
			body = "package " + name + "\n\nfunc Answer() int { return \"forty-two\" }\n"
		}
		write(t, filepath.Join(root, dir, name+".go"), body)
	}
	mod("libs/alpha", "alpha", false) // a member a pack recognises: no jk.toml
	mod("libs/beta", "beta", false)
	write(t, filepath.Join(root, "libs/beta/jk.toml"), "name = \"bravo\"\n")
	mod("gamma", "gamma", true)
	write(t, filepath.Join(root, "jk.toml"), `[workspaces]
members = ["libs/*", "gamma"]
exclude = [{ path = "gamma", reason = "does not compile yet" }]

[profiles.all.workspaces]
include = ["gamma"]
`)

	// jk agents writes the group's section there, not a project's; a member keeps a project's.
	for dir, want := range map[string]string{root: agents.GroupSection(), filepath.Join(root, "libs/beta"): "`jk` builds and tests this project."} {
		r := e.jk(dir, "agents", "--all")
		if r.code != 0 {
			t.Fatalf("jk agents in %s: %s", dir, r)
		}
		// On Windows another process (a virus scanner) may hold a file just written; one that is not
		// there is jk's failure, at once.
		b, err := os.ReadFile(filepath.Join(dir, agents.GuideFile))
		for i := 0; err != nil && !errors.Is(err, fs.ErrNotExist) && i < 50; i++ {
			time.Sleep(100 * time.Millisecond)
			b, err = os.ReadFile(filepath.Join(dir, agents.GuideFile))
		}
		if err != nil {
			t.Fatalf("after jk agents in %s: %v\n%s", dir, err, r)
		}
		if !strings.Contains(string(b), want) || strings.Count(string(b), "## JumpKick") != 1 {
			t.Errorf("AGENTS.md in %s lacks %q:\n%s", dir, want, b)
		}
	}

	r := e.jk(root, "build")
	if r.code != 0 {
		t.Fatalf("build at the group root: %s", r)
	}
	out := r.stdout + r.stderr
	for _, want := range []string{"gamma: does not compile yet (jk build -p all includes it)", "libs/alpha", "libs/beta", "2 workspaces"} {
		if !strings.Contains(out, want) {
			t.Errorf("build at the group root: no %q in\n%s", want, r)
		}
	}
	// A verb with no -p names the option it has.
	if r := e.jk(root, "clean"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "gamma: does not compile yet (jk clean --members gamma runs there)") {
		t.Errorf("clean at the group root: %s", r)
	}
	if a, b := strings.Index(out, "libs/alpha"), strings.LastIndex(out, "libs/beta"); a < 0 || b < a {
		t.Errorf("members not run in the root's order:\n%s", r)
	}

	r = e.jk(root, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("jsonl build at the group root: %s", r)
	}
	var finish map[string]any
	var members []string
	jobs := map[string]float64{} // member -> the job its rows name
	for _, ev := range events(t, r.stdout) {
		switch ev["type"] {
		case "group-member":
			members = append(members, ev["member"].(string))
		case "group-finish":
			finish = ev
		default:
			// Every member's rows follow its group-member row, none of another member's among them.
			if job, ok := ev["job"].(float64); ok && len(members) > 0 {
				m := members[len(members)-1]
				if was, seen := jobs[m]; seen && was != job {
					t.Errorf("rows of job %v among %s's (job %v)", job, m, was)
				}
				jobs[m] = job
			}
		}
	}
	if len(jobs) != 2 || jobs["libs/alpha"] == jobs["libs/beta"] {
		t.Errorf("jobs per member %v, want one each", jobs)
	}
	if !slices.Equal(members, []string{"libs/alpha", "libs/beta"}) {
		t.Errorf("group-member rows %v, want libs/alpha then libs/beta", members)
	}
	if finish == nil || finish["success"] != true || finish["skipped"].(map[string]any)["gamma"] != "does not compile yet" {
		t.Errorf("group-finish row %v", finish)
	}

	r = e.jk(root, "build", "-p", "all")
	if r.code == 0 {
		t.Fatalf("build -p all passed with gamma broken: %s", r)
	}
	out = r.stdout + r.stderr
	if !strings.Contains(out, "3 workspaces, 1 failed: gamma") || strings.Contains(out, "Skip") {
		t.Errorf("build -p all: want gamma run and named as failed:\n%s", r)
	}

	r = e.jk(root, "-O", "jsonl", "build", "-m", "bravo")
	if r.code != 0 {
		t.Fatalf("build -m bravo: %s", r)
	}
	members = nil
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "group-member" {
			members = append(members, ev["member"].(string))
		}
	}
	if !slices.Equal(members, []string{"libs/beta"}) {
		t.Errorf("build -m bravo ran %v, want libs/beta alone", members)
	}

	if r = e.jk(root, "clean"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "2 workspaces") {
		t.Errorf("clean at the group root: %s", r)
	}

	r = e.jk(root, "run")
	if r.code != 2 || !strings.Contains(r.stderr, "groups workspaces; jk run runs one program") {
		t.Errorf("run at the group root: want refused with exit 2: %s", r)
	}

	// The members' jobs run together: each one's test waits for the other's to have started.
	marks := t.TempDir()
	for _, name := range []string{"alpha", "beta"} {
		other := map[string]string{"alpha": "beta", "beta": "alpha"}[name]
		write(t, filepath.Join(root, "libs", name, name+"_test.go"), fmt.Sprintf(`package %s

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMeetsTheOther(t *testing.T) {
	if err := os.WriteFile(filepath.Join(%q, %q), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(%q, %q)); err == nil {
			return
		}
	}
	t.Fatal("the other member's test never started")
}
`, name, marks, name, marks, other))
	}
	if r = e.jk(root, "test"); r.code != 0 {
		t.Errorf("test at the group root, each member's test waiting for the other's: %s", r)
	}
	// The MCP build tool gives one verdict for one workspace: at the group root it refuses, naming
	// the members to call it with and the one left out; at a member it runs (JK-MS1F7).
	c := e.mcp(root)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "0"}})
	c.notify("notifications/initialized")
	for _, kind := range []string{"build", "test"} {
		text, isErr := c.tool("build", map[string]any{"kind": kind, "dir": root})
		if !isErr || !strings.Contains(text, "is a group root ([workspaces]): a "+kind+" job runs one workspace") ||
			!strings.Contains(text, filepath.Join("libs", "alpha")) || !strings.Contains(text, filepath.Join("libs", "beta")) ||
			!strings.Contains(text, "excluded: gamma (does not compile yet)") {
			t.Errorf("MCP %s at the group root: want a refusal naming the members, got (isError %v):\n%s", kind, isErr, text)
		}
	}
	if text, isErr := c.tool("build", map[string]any{"kind": "build", "dir": filepath.Join(root, "libs", "alpha")}); isErr || !strings.HasPrefix(text, "OK build") {
		t.Errorf("MCP build at a member: %s", text)
	}

	write(t, filepath.Join(root, "jk.toml"), "[workspaces]\nmembers = [\"libs/*\", \"gone\"]\n")
	r = e.jk(root, "build")
	if r.code == 0 || !strings.Contains(r.stderr, "[workspaces] members lists `gone`, which holds no project") {
		t.Errorf("build with a member that holds no project: %s", r)
	}
}
