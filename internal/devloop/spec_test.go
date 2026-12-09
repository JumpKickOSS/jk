package devloop

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/workspace"
)

func devTable(t *testing.T, toml string) (workspace.Table, string) {
	t.Helper()
	claims, err := workspace.NewClaims(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	m, err := workspace.ParseManifest(filepath.Join(dir, "jk.toml"), []byte(toml), claims)
	if err != nil {
		t.Fatal(err)
	}
	tb, ok := m.Table("dev")
	if !ok {
		t.Fatal("no [dev]")
	}
	return tb, dir
}

// The hotel example's table, every key of the Java-only jk's shape, and the file's order.
func TestParse(t *testing.T) {
	t.Parallel()
	tb, dir := devTable(t, `
name = "w"
[dev]
ready = "http://localhost:8080/api/hello"
ready-timeout = "90s"
[dev.sidecars]
web = { command = ["npm", "run", "dev"], cwd = "../web", ready = "http://localhost:5173", front-door = true }
db = { command = "docker compose up --force-recreate db", env = { PYTHONUNBUFFERED = "1" }, ready-pattern = "listening on IPv4 address", ready-timeout = "3m", run-before = true }
docs = { command = "mkdocs serve", restart = "on-exit", ready-timeout = 5 }
`)
	s, err := Parse(tb, dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.App.URL != "http://localhost:8080/api/hello" || s.App.Timeout != 90*time.Second {
		t.Fatalf("app %+v", s.App)
	}
	names := []string{}
	for _, c := range s.Sidecars {
		names = append(names, c.Name)
	}
	if !slices.Equal(names, []string{"web", "db", "docs"}) {
		t.Fatalf("order %q", names)
	}
	web, db, docs := s.Sidecars[0], s.Sidecars[1], s.Sidecars[2]
	if !slices.Equal(web.Argv, []string{"npm", "run", "dev"}) || web.Dir != filepath.Join(filepath.Dir(dir), "web") || !web.Front || web.Probe.Timeout != DefaultReadyTimeout {
		t.Fatalf("web %+v", web)
	}
	if !slices.Equal(db.Argv, []string{"docker", "compose", "up", "--force-recreate", "db"}) || db.Env["PYTHONUNBUFFERED"] != "1" ||
		!db.Before || db.Probe.Pattern.String() != "listening on IPv4 address" || db.Probe.Timeout != 3*time.Minute || db.Dir != dir {
		t.Fatalf("db %+v", db)
	}
	if docs.Restart != RestartOnExit || docs.Probe.Declared() || docs.Probe.Timeout != 5*time.Second {
		t.Fatalf("docs %+v", docs)
	}
}

// Every key outside the shape is refused by name, with where; so are malformed values.
func TestParseRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ toml, want string }{
		{"[dev]\nwatch = [\"src\"]", "jk.toml:3:1: [dev] unknown key `watch`"},
		{"[dev.sidecars]\ndb = { command = \"pg\", healthcheck = \"x\" }", "[dev.sidecars.db] unknown key `healthcheck`"},
		{"[dev.sidecars]\ndb = { cwd = \".\" }", "[dev.sidecars.db] needs a command"},
		{"[dev.sidecars]\ndb = { command = \"pg 'x\" }", "unclosed ' quote"},
		{"[dev.sidecars]\ndb = { command = \"pg\", ready = \"localhost:5432\" }", "ready is an http(s) URL"},
		{"[dev.sidecars]\ndb = { command = \"pg\", ready = \"http://x\", ready-pattern = \"y\" }", "a probe is one or the other"},
		{"[dev.sidecars]\ndb = { command = \"pg\", ready-timeout = \"soon\" }", "is not a duration"},
		{"[dev.sidecars]\ndb = { command = \"pg\", restart = \"always\" }", "restart is \"never\" or \"on-exit\""},
		{"[dev.sidecars]\ndb = { command = \"pg\", front-door = true }", "front-door needs a ready URL"},
		{"[dev]\nready-timeout = \"9s\"", "[dev] ready-timeout needs ready or ready-pattern"},
		{"[dev.sidecars]\n\"a b\" = { command = \"pg\" }", "a sidecar's name is"},
		{"[dev.sidecars]\ndb = { command = [\"pg\", 1] }", "every argument is a string"},
	} {
		tb, dir := devTable(t, "name = \"w\"\n"+tc.toml)
		_, err := Parse(tb, dir)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want %q", tc.toml, err, tc.want)
		}
	}
}

func TestSplitCommand(t *testing.T) {
	t.Parallel()
	for in, want := range map[string][]string{
		`npm run dev`:                           {"npm", "run", "dev"},
		`  a   "b c"  'd e' `:                   {"a", "b c", "d e"},
		`C:\tools\node.exe run dev`:             {`C:\tools\node.exe`, "run", "dev"},
		`echo \"x\" a\ b c\\d`:                  {"echo", `"x"`, "a b", `c\d`},
		`say ""`:                                {"say", ""},
		`sh -c 'echo $HOME && exit 1'`:          {"sh", "-c", "echo $HOME && exit 1"},
		`docker compose up --force-recreate db`: {"docker", "compose", "up", "--force-recreate", "db"},
	} {
		got, err := SplitCommand(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
}

// A member's table lays over the root's, name by name, keeping the root's order.
func TestMerge(t *testing.T) {
	t.Parallel()
	root := Spec{Sidecars: []Sidecar{{Name: "db", Argv: []string{"a"}}, {Name: "web", Argv: []string{"b"}}}, App: Probe{URL: "http://root"}}
	mod := Spec{Sidecars: []Sidecar{{Name: "web", Argv: []string{"c"}}, {Name: "docs", Argv: []string{"d"}}}}
	got := Merge(root, mod)
	if len(got.Sidecars) != 3 || got.Sidecars[1].Argv[0] != "c" || got.Sidecars[2].Name != "docs" || got.App.URL != "http://root" {
		t.Fatalf("%+v", got)
	}
}
