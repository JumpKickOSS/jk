package front

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/anchors"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/protocol"
)

// linkFiles is the graph of files (path -> content) through the env/config extractors.
func linkFiles(t *testing.T, files map[string]string) *graph.Graph {
	t.Helper()
	var reg graph.Registry
	if err := envconfig.Register(&reg); err != nil {
		t.Fatal(err)
	}
	l := graph.NewLinker("t")
	for _, p := range slices.Sorted(maps.Keys(files)) {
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

// A run's anchors file is written once the refresh after the build is done, which may be after
// the next edit: an agent's follow-up rename takes the places the build's check found while the
// check runs (JK-73T9V). The file never lists a place the stale record has dropped since,
// whichever comes last, the file's write or the edit's refresh; a place still standing stays
// listed, and a place a later edit left is not added to the build's file.
func TestTheAnchorsFileDropsWhatALaterEditFixed(t *testing.T) {
	base := map[string]string{
		".env":           "APP_PORT=8080\nDB_URL=postgres://x\n",
		"Dockerfile":     "FROM alpine\nCMD [\"sh\", \"-c\", \"serve --port $APP_PORT\"]\n",
		"scripts/run.sh": "#!/bin/sh\nexec serve --port \"$APP_PORT\"\n",
		"scripts/db.sh":  "#!/bin/sh\nexec migrate --db \"$DB_URL\"\n",
	}
	renamed := maps.Clone(base)
	renamed[".env"] = "SERVER_PORT=8080\nDB_URL=postgres://x\n"
	dockerFixed := maps.Clone(renamed)
	dockerFixed["Dockerfile"] = "FROM alpine\nCMD [\"sh\", \"-c\", \"serve --port $SERVER_PORT\"]\n"
	allFixed := maps.Clone(dockerFixed)
	allFixed["scripts/run.sh"] = "#!/bin/sh\nexec serve --port \"$SERVER_PORT\"\n"
	// A later edit of its own: DB_URL renamed, which leaves scripts/db.sh.
	laterEdit := maps.Clone(dockerFixed)
	laterEdit[".env"] = "SERVER_PORT=8080\nDATABASE_URL=postgres://x\n"

	cases := []struct {
		name string
		// steps run in order: "write" writes the run's anchors file, any other the refresh to
		// that tree.
		steps      []string
		want, dont []string
	}{
		{name: "the fix refreshed before the file is written", steps: []string{"allFixed", "write"},
			want: []string{"## No stale anchors"}, dont: []string{"APP_PORT"}},
		{name: "the fix refreshed after the file is written", steps: []string{"write", "allFixed"},
			want: []string{"## No stale anchors"}, dont: []string{"APP_PORT"}},
		{name: "one place fixed, the other stands", steps: []string{"write", "dockerFixed"},
			want: []string{"env:APP_PORT, now SERVER_PORT: scripts/run.sh:2"}, dont: []string{"Dockerfile"}},
		{name: "nothing fixed", steps: []string{"write"},
			want: []string{"scripts/run.sh:2", "Dockerfile:2"}},
		{name: "a later edit's places are not the build's", steps: []string{"write", "laterEdit"},
			want: []string{"scripts/run.sh:2"}, dont: []string{"DB_URL", "Dockerfile"}},
	}
	trees := map[string]map[string]string{"dockerFixed": dockerFixed, "allFixed": allFixed, "laterEdit": laterEdit}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			put := func(files map[string]string) {
				for p, text := range files {
					f := filepath.Join(root, filepath.FromSlash(p))
					if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			changedFrom := func(from, to map[string]string) []string {
				var out []string
				for p := range to {
					if from[p] != to[p] {
						out = append(out, p)
					}
				}
				slices.Sort(out)
				return out
			}
			as := anchors.NewService(state)
			svc := graphsvc.New(graphsvc.Config{StateDir: state}, &countingSource{root: root})
			t.Cleanup(func() { svc.Close() })
			a := newAnchorPush(as, svc)

			// The build ran after the rename of APP_PORT; its check read the record.
			put(renamed)
			as.OnRefresh(root, linkFiles(t, base), linkFiles(t, renamed), changedFrom(base, renamed))
			target := filepath.Join(root, "target")
			own := filepath.Join(t.TempDir(), journal.ResultsFile)
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
			latest := filepath.Join(target, journal.ResultsFile)
			rec := &journal.Record{Workspace: root, BuildNumber: 1, Job: 7, Verb: "build", Status: protocol.JobSucceeded}
			a.latestRun = map[string]int64{filepath.Clean(latest): 1}
			r := &pushRun{done: make(chan struct{}), started: true, active: true, own: own, latest: latest,
				checked: true, root: root, places: as.Places(root)}
			close(r.done)
			if len(r.places) == 0 {
				t.Fatal("the rename left no place stale")
			}

			tree := renamed
			for _, step := range c.steps {
				if step == "write" {
					a.writeAnchors(rec, r)
					continue
				}
				next := trees[step]
				put(next)
				as.OnRefresh(root, linkFiles(t, tree), linkFiles(t, next), changedFrom(tree, next))
				tree = next
			}
			for _, p := range []string{filepath.Join(filepath.Dir(own), anchorsFile), filepath.Join(target, anchorsFile)} {
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				md := string(b)
				if !strings.Contains(md, "# Stale anchors after build 1") {
					t.Errorf("%s:\n%s", p, md)
				}
				for _, w := range c.want {
					if !strings.Contains(md, w) {
						t.Errorf("%s lacks %q:\n%s", p, w, md)
					}
				}
				for _, d := range c.dont {
					if strings.Contains(md, d) {
						t.Errorf("%s names %q:\n%s", p, d, md)
					}
				}
			}
		})
	}
}
