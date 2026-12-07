package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A group root ([workspaces]) runs a verb over its members, one job each, all at once, printed in
// the order the root lists them: the excluded member is named with its reason and the profile that
// adds it back; -p with that profile runs it, and its failure fails the run without stopping the
// others, only a member that runs after it ([workspaces.after]); -m picks members by name; jk clean
// cleans each; a verb that belongs to one workspace is refused; a listed member with no project
// refuses the run.
func TestGroupRoot(t *testing.T) {
	e := newEnv(t)
	root := t.TempDir()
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

	// [workspaces.after]: beta runs after gamma, which fails: beta is not run, alpha still builds,
	// and -m bravo brings gamma.
	for _, name := range []string{"alpha", "beta"} {
		if err := os.Remove(filepath.Join(root, "libs", name, name+"_test.go")); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(root, "jk.toml"), "[workspaces]\nmembers = [\"libs/*\", \"gamma\"]\n\n[workspaces.after]\n\"libs/beta\" = [\"gamma\"]\n")
	for _, argv := range [][]string{{"build"}, {"build", "-m", "bravo"}} {
		r = e.jk(root, argv...)
		out := r.stdout + r.stderr
		if r.code == 0 || !strings.Contains(out, "libs/beta: not run, it runs after gamma, which failed") || !strings.Contains(out, "1 failed: gamma; not run: libs/beta") {
			t.Errorf("%v with libs/beta after a failing gamma: %s", argv, r)
		}
		if g, b := strings.Index(out, "gamma"), strings.Index(out, "libs/beta"); g < 0 || b < g {
			t.Errorf("%v: gamma not printed before libs/beta, which runs after it:\n%s", argv, r)
		}
	}
	if !strings.Contains(r.stdout+r.stderr, "2 workspaces") {
		t.Errorf("-m bravo does not bring gamma, which it runs after: %s", r)
	}

	write(t, filepath.Join(root, "jk.toml"), "[workspaces]\nmembers = [\"libs/*\", \"gone\"]\n")
	r = e.jk(root, "build")
	if r.code == 0 || !strings.Contains(r.stderr, "[workspaces] members lists `gone`, which holds no project") {
		t.Errorf("build with a member that holds no project: %s", r)
	}
}
