package anchors

import (
	"jumpkick.build/jk/internal/callform"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
)

// link is the graph of files (path -> content) through the env/config extractors.
func link(t *testing.T, files map[string]string) *graph.Graph {
	t.Helper()
	var reg graph.Registry
	if err := envconfig.Register(&reg); err != nil {
		t.Fatal(err)
	}
	l := graph.NewLinker("t")
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		for _, x := range reg.For(p) {
			f, err := x.Extract(p, []byte(files[p]))
			if err != nil {
				t.Fatal(err)
			}
			if err := l.Put(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	return l.Compact()
}

func with(base map[string]string, edits map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range edits {
		if v == "" {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

var workspace = map[string]string{
	".env":           "APP_PORT=8080\nDB_URL=postgres://x\n",
	"Dockerfile":     "FROM alpine\nCMD [\"sh\", \"-c\", \"serve --port $APP_PORT\"]\n",
	"scripts/run.sh": "#!/bin/sh\necho \"starting on ${APP_PORT}\"\nexec serve --db \"$DB_URL\" --port \"$APP_PORT\"\n",
	"docs/setup.md":  "Set $APP_PORT in .env.\n",
}

func TestChanges(t *testing.T) {
	tests := []struct {
		name    string
		and     map[string]string // files beside workspace's, before the edit too
		edits   map[string]string
		changed []string
		want    []string // "must|may kind:old now file:line"
	}{
		{name: "a renamed variable lists its Dockerfile and shell uses",
			edits: map[string]string{".env": "SERVER_PORT=8080\nDB_URL=postgres://x\n"}, changed: []string{".env"},
			want: []string{"must env:APP_PORT SERVER_PORT Dockerfile:2", "must env:APP_PORT SERVER_PORT scripts/run.sh:2",
				"must env:APP_PORT SERVER_PORT scripts/run.sh:3"}},
		{name: "a decoy edit (a value, a comment) lists nothing",
			edits: map[string]string{".env": "# the port\nAPP_PORT=9090\nDB_URL=postgres://y\n"}, changed: []string{".env"}},
		{name: "a removed variable nothing else defines",
			edits: map[string]string{".env": "APP_PORT=8080\n"}, changed: []string{".env"},
			want: []string{"must env:DB_URL  scripts/run.sh:3"}},
		{name: "removed here, still defined elsewhere: nothing",
			edits:   map[string]string{".env": "APP_PORT=8080\n", "deploy/prod.env": "DB_URL=postgres://prod\n"},
			changed: []string{".env", "deploy/prod.env"}},
		{name: "a use in a source folder named target is listed",
			and:   map[string]string{"src/target/run.sh": "#!/bin/sh\nexec serve --db \"$DB_URL\"\n"},
			edits: map[string]string{".env": "APP_PORT=8080\n"}, changed: []string{".env"},
			want: []string{"must env:DB_URL  scripts/run.sh:3", "must env:DB_URL  src/target/run.sh:2"}},
		{name: "a file that is not the definition changed: nothing",
			edits: map[string]string{"scripts/run.sh": "#!/bin/sh\nexec serve\n"}, changed: []string{"scripts/run.sh"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			was := with(workspace, tc.and)
			before, after := link(t, was), link(t, with(was, tc.edits))
			var got []string
			for _, p := range Changes(before, after, tc.changed) {
				m := "may"
				if p.Must {
					m = "must"
				}
				got = append(got, strings.Join([]string{m, p.Kind + ":" + p.Old, p.Now, where(p)}, " "))
			}
			slices.Sort(got)
			want := slices.Clone(tc.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
			}
		})
	}
}

func TestRecordKeepsAndDrops(t *testing.T) {
	g0 := link(t, workspace)
	renamed := with(workspace, map[string]string{".env": "SERVER_PORT=8080\nDB_URL=postgres://x\n"})
	g1 := link(t, renamed)
	var r Record
	r.Update(g0, g1, []string{".env"}, nil)
	if n := len(r.Places); n != 3 {
		t.Fatalf("after the rename: %d places %v", n, r.Places)
	}
	// An unrelated refresh keeps them.
	g2 := link(t, with(renamed, map[string]string{"README.txt": "hello\n"}))
	r.Update(g1, g2, []string{"README.txt"}, nil)
	if n := len(r.Places); n != 3 {
		t.Fatalf("after an unrelated edit: %d places", n)
	}
	// Fixing the Dockerfile drops its place.
	fixed := with(renamed, map[string]string{"Dockerfile": "FROM alpine\nCMD [\"sh\", \"-c\", \"serve --port $SERVER_PORT\"]\n"})
	g3 := link(t, fixed)
	r.Update(g2, g3, []string{"Dockerfile"}, nil)
	for _, p := range r.Places {
		if p.File == "Dockerfile" {
			t.Errorf("the fixed Dockerfile is still listed: %+v", p)
		}
	}
	if len(r.Places) != 2 {
		t.Errorf("after fixing the Dockerfile: %v", r.Places)
	}
	// Undoing the rename drops the rest.
	g4 := link(t, with(fixed, map[string]string{".env": workspace[".env"]}))
	r.Update(g3, g4, []string{".env"}, nil)
	// The run.sh places are gone (the old name is back); the Dockerfile, fixed to the new name in
	// between, is now the one under a name the edit took away.
	if len(r.Places) != 1 || r.Places[0].File != "Dockerfile" || r.Places[0].Old != "SERVER_PORT" || r.Places[0].Now != "APP_PORT" {
		t.Errorf("after the undo: %v", r.Places)
	}
	// A plain undo drops every place.
	var u Record
	u.Update(g0, g1, []string{".env"}, nil)
	u.Update(g1, g0, []string{".env"}, nil)
	if len(u.Places) != 0 {
		t.Errorf("after a plain undo: %v", u.Places)
	}
	b, err := (&Record{Places: []Place{{Must: true, Kind: "env", Old: "A", File: "f", Edited: ".env", Anchor: "env:A"}}}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var back Record
	if err := back.Unmarshal(b); err != nil || len(back.Places) != 1 || back.Places[0].Anchor != "env:A" {
		t.Errorf("round trip: %+v %v", back, err)
	}
}

func TestTail(t *testing.T) {
	p := func(kind, old, now, file string, line int) Place {
		return Place{Must: true, Kind: kind, Old: old, Now: now, File: file, Line: line, Edited: ".env", Anchor: kind + ":" + old}
	}
	tests := []struct {
		name   string
		places []Place
		want   string
		cli    string // the "+N more" call in jk's command line form, where it differs
	}{
		{name: "nothing", want: ""},
		{name: "prose only says nothing", places: []Place{{Kind: "env", Old: "A", File: "README.md", Line: 1}}, want: ""},
		{name: "one anchor, lines of one file folded",
			places: []Place{p("env", "APP_PORT", "SERVER_PORT", "scripts/run.sh", 3), p("env", "APP_PORT", "SERVER_PORT", "Dockerfile", 2), p("env", "APP_PORT", "SERVER_PORT", "scripts/run.sh", 2)},
			want:   Heading + "\n  env:APP_PORT, now SERVER_PORT: scripts/run.sh:2 and 1 more line, Dockerfile:2\n"},
		{name: "removed", places: []Place{p("env", "DB_URL", "", "run.sh", 3)},
			want: Heading + "\n  env:DB_URL, no longer defined: run.sh:3\n"},
		{name: "past the cap, one anchor",
			places: []Place{p("env", "A", "B", "f1", 1), p("env", "A", "B", "f2", 1), p("env", "A", "B", "f3", 1), p("env", "A", "B", "f4", 1),
				p("env", "A", "B", "f5", 1), p("env", "A", "B", "f6", 1), p("env", "A", "B", "f7", 4), p("env", "A", "B", "f7", 9)},
			want: Heading + "\n  env:A, now B: f1:1, f2:1, f3:1, f4:1, f5:1\n  +3 more: usages(address=\"env:A\")\n",
			cli:  "  +3 more: jk code usages env:A\n"},
		{name: "past the cap, two anchors",
			places: []Place{p("env", "A", "", "f1", 1), p("env", "A", "", "f2", 1), p("env", "A", "", "f3", 1), p("env", "A", "", "f4", 1),
				p("env", "A", "", "f5", 1), p("config", "x.y", "", "g", 2)},
			want: Heading + "\n  env:A, no longer defined: f1:1, f2:1, f3:1, f4:1, f5:1\n  +1 more: usages(address=\"config:x.y\")\n",
			cli:  "  +1 more: jk code usages config:x.y\n"},
		{name: "past the cap, several anchors left",
			places: []Place{p("env", "A", "", "f1", 1), p("env", "A", "", "f2", 1), p("env", "A", "", "f3", 1), p("env", "A", "", "f4", 1),
				p("env", "A", "", "f5", 1), p("config", "x.y", "", "g", 2), p("env", "C", "", "h", 2)},
			want: Heading + "\n  env:A, no longer defined: f1:1, f2:1, f3:1, f4:1, f5:1\n  +2 more: usages(address=\"file:.env\")\n",
			cli:  "  +2 more: jk code usages file:.env\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Tail(tc.places, callform.MCP); got != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
			want := tc.want
			if tc.cli != "" {
				want = want[:strings.LastIndex(want, "  +")] + tc.cli
			}
			if got := Tail(tc.places, callform.CLI); got != want {
				t.Errorf("in the command line's form, got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// An edit above a stale place moves it: the record follows the use to its new line, whether the graph
// still shows it or (a mention, which links to nothing once no file defines the name) only the
// text does, and drops it once the file no longer carries the name.
func TestRecordFollowsAMovedPlace(t *testing.T) {
	g0 := link(t, workspace)
	files := with(workspace, map[string]string{".env": "SERVER_PORT=8080\nDB_URL=postgres://x\n"})
	g1 := link(t, files)
	var r Record
	r.Update(g0, g1, []string{".env"}, nil)
	places := func() []string {
		var out []string
		for _, p := range r.Places {
			out = append(out, where(p))
		}
		slices.Sort(out)
		return out
	}
	source := func(p string) ([]byte, error) { return []byte(files[p]), nil }
	if got := places(); !slices.Equal(got, []string{"Dockerfile:2", "scripts/run.sh:2", "scripts/run.sh:3"}) {
		t.Fatalf("after the rename: %v", got)
	}
	r.Places = append(r.Places, Place{Kind: "env", Old: "APP_PORT", File: "docs/setup.md", Line: 1, Edited: ".env", Anchor: "env:APP_PORT"})
	files = with(files, map[string]string{
		"scripts/run.sh": "#!/bin/sh\n# starts it\n\necho \"starting on ${APP_PORT}\"\nexec serve --db \"$DB_URL\" --port \"$APP_PORT\"\n",
		"docs/setup.md":  "# Setup\n\nMY_APP_PORT is another.\nSet APP_PORT in .env.\n",
	})
	g2 := link(t, files)
	r.Update(g1, g2, []string{"docs/setup.md", "scripts/run.sh"}, source)
	if got := places(); !slices.Equal(got, []string{"Dockerfile:2", "docs/setup.md:4", "scripts/run.sh:4", "scripts/run.sh:5"}) {
		t.Errorf("after lines above them: %v", got)
	}
	files = with(files, map[string]string{
		"scripts/run.sh": "#!/bin/sh\n# starts it\n# now\n\necho \"starting on ${SERVER_PORT}\"\nexec serve --db \"$DB_URL\" --port \"$APP_PORT\"\n",
		"docs/setup.md":  "# Setup\n\nMY_APP_PORT is another.\nSet SERVER_PORT in .env.\n",
	})
	r.Update(g2, link(t, files), []string{"docs/setup.md", "scripts/run.sh"}, source)
	if got := places(); !slices.Equal(got, []string{"Dockerfile:2", "scripts/run.sh:6"}) {
		t.Errorf("after fixing one use and the document: %v", got)
	}
}
