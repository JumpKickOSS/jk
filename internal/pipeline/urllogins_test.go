package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/action/httpcache"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/quarantine"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/trust"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// The places where jkd and the client keep, send, name or say a URL that a person, a file or a
// variable gave: none has its login. A new place is a new row.
func TestUrlLoginsStayNowhere(t *testing.T) {
	const login = "zqxTr0ub4dor"
	at := "https://bob:" + login + "@h.example/m2/"
	// As an image's name, and a URL without its scheme.
	bare := "bob:" + login + "@h.example/x"
	said := func(err error) string { return fmt.Sprint(err) }
	record := func(t *testing.T, b *protocol.BuildRequest) string {
		root := t.TempDir()
		j, err := journal.Open(filepath.Join(root, "journal"), journal.Options{})
		if err != nil {
			t.Fatal(err)
		}
		r, err := j.Begin(journal.Meta{Workspace: root, Dir: root, Verb: "publish", LatestResults: "-", Request: b})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var all strings.Builder
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				b, _ := os.ReadFile(p)
				all.Write(b)
			}
			return nil
		})
		return all.String()
	}
	events := func(b *protocol.BuildRequest) string {
		set := (&secrets.Set{}).Part()
		set.Add(requestLogins(b), nil)
		return set.String("h.example refused bob:" + login + ", " + bare)
	}
	manifest := func(t *testing.T, more string) string {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"jk.toml": "name = \"ws\"\n" + more})
		p, err := New(Config{Home: filepath.Join(root, ".home"), HelperDir: t.TempDir(), InProcess: []InProcessPack{fakeInProcess("built")}})
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close(context.Background())
		return p.Secrets(&daemon.Job{Verb: "build", Dir: root}).String("h.example refused bob:" + login + ", " + bare)
	}
	for _, tc := range []struct {
		place string
		what  func(t *testing.T) string
	}{
		{"a job's record", func(t *testing.T) string {
			return record(t, &protocol.BuildRequest{Publish: &protocol.PublishRequest{Repository: at}, Image: &protocol.ImageRequest{Registry: at}})
		}},
		{"a job's record, of an image's registry", func(t *testing.T) string {
			return record(t, &protocol.BuildRequest{Image: &protocol.ImageRequest{Registry: bare}})
		}},
		{"a job's record, of an image's tag", func(t *testing.T) string {
			return record(t, &protocol.BuildRequest{Image: &protocol.ImageRequest{Tag: bare + "/r:1"}})
		}},
		{"a job's record, of URLs without a scheme", func(t *testing.T) string {
			return record(t, &protocol.BuildRequest{Publish: &protocol.PublishRequest{Repository: bare}, Audit: &protocol.AuditRequest{Source: bare}})
		}},
		{"a job's events, of the request's URL", func(*testing.T) string {
			return events(&protocol.BuildRequest{Publish: &protocol.PublishRequest{Repository: at}})
		}},
		{"a job's events, of the request's registry", func(*testing.T) string {
			return events(&protocol.BuildRequest{Image: &protocol.ImageRequest{Registry: bare}})
		}},
		{"a job's events, of the request's tag", func(*testing.T) string {
			return events(&protocol.BuildRequest{Image: &protocol.ImageRequest{Tag: bare + "/r:1"}})
		}},
		{"a job's events, of the request's URL without a scheme", func(*testing.T) string {
			return events(&protocol.BuildRequest{Publish: &protocol.PublishRequest{Repository: bare}})
		}},
		{"a job's events, of jk.toml's URLs", func(t *testing.T) string {
			return manifest(t, "[built.repositories]\ncorp = { url = \""+at+"\" }\n")
		}},
		{"a job's events, of jk.toml's image base", func(t *testing.T) string { return manifest(t, "[image]\nbase = \""+bare+"\"\n") }},
		{"a job's events, of jk.toml's image registry", func(t *testing.T) string { return manifest(t, "[image]\nregistry = \""+bare+"\"\n") }},
		{"a job's events, of jk.toml's image tag", func(t *testing.T) string { return manifest(t, "[image]\ntag = \""+bare+"\"\n") }},
		{"a question's failure", func(t *testing.T) string {
			return said(maskedError(&secrets.Set{}, &rpc.Error{Code: rpc.CodeRequestFailed, Message: "no pack has the template " + at}))
		}},
		{"a question's failure, wrapped", func(t *testing.T) string {
			return said(maskedError(&secrets.Set{}, errors.New("no pack has the template "+at)))
		}},
		{"jkd's log", func(t *testing.T) string {
			var out bytes.Buffer
			_, _ = (&secrets.Set{}).Writer(&out).Write([]byte(`{"msg":"download","url":"` + at + "\"}\n"))
			return out.String()
		}},
		{"what a verb fails and warns with", func(t *testing.T) string {
			var out bytes.Buffer
			con := tui.NewConsole(io.Discard, &out, tui.Theme{}, tui.Theme{})
			con.Fail("New", "source not found: "+at)
			con.Warn("New", "source not found: "+at)
			return out.String()
		}},
		{"jk trust add", func(t *testing.T) string { _, err := trust.Canonical(at); return said(err) }},
		{"jk trust add, of no URL", func(t *testing.T) string { _, err := trust.Canonical(at + "%zz"); return said(err) }},
		{"jk repo login --url", func(t *testing.T) string {
			_, _, err := creds.Record(creds.Login{Secret: "made-up"}, []string{"ftp" + strings.TrimPrefix(at, "https")})
			return said(err)
		}},
		{"a quarantined test's issue", func(t *testing.T) string { _, u, err := quarantine.IssueOf([]string{at}); return u + said(err) }},
		{"a quarantined test's id and issue", func(t *testing.T) string { _, u, err := quarantine.IssueOf([]string{"A-1", at}); return u + said(err) }},
		{"the remote cache's address", func(t *testing.T) string { _, err := httpcache.New(httpcache.Config{URL: at}); return said(err) }},
		{"the remote cache's address, over http", func(t *testing.T) string {
			_, err := httpcache.New(httpcache.Config{URL: "ftp" + strings.TrimPrefix(at, "https")})
			return said(err)
		}},
		{"an image's registry", func(t *testing.T) string {
			g := &images{req: protocol.ImageRequest{Registry: at}, suffix: func(string) string { return "" }}
			_, err := g.reference(&pack.Plan{Members: map[string]pack.PlannedMember{".": {Member: pack.Member{Name: "app"}}}}, protocol.ImagePlan{Member: "."}, workspace.Image{}, false)
			return said(err)
		}},
	} {
		t.Run(tc.place, func(t *testing.T) {
			got := tc.what(t)
			if !strings.Contains(got, "h.example") {
				t.Errorf("says nothing of the address: %s", got)
			}
			if strings.Contains(got, login) {
				t.Errorf("has the login: %s", got)
			}
		})
	}
	if raw, _ := json.Marshal(journal.Record{}); strings.Contains(string(raw), `"args"`) {
		t.Error("a record keeps a verb's arguments: they are the program's own, and may be its secrets")
	}
}
