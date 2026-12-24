package gopack

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

func locatedTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range map[string]string{
		"go.work":                    "go 1.25\n\nuse (\n\t./server\n\t./server/nested\n\t./lib\n)\n",
		"server/go.mod":              "module example.com/server\n\ngo 1.25\n",
		"server/top_test.go":         "package server\n\nimport \"testing\"\n\nfunc TestTop(t *testing.T) { t.Error(\"top\") }\n",
		"server/internal/api/api.go": "package api\n",
		"server/internal/api/api_test.go": `package api

import (
	"testing"

	"example.com/lib/check"
	"example.com/server/testutil"
)

func TestPlain(t *testing.T) { t.Error("plain") }
func TestSkip(t *testing.T)  { t.Skip("later") }
func TestSub(t *testing.T)   { t.Run("one", func(t *testing.T) { t.Error("sub") }) }
func TestHelper(t *testing.T) { testutil.Want(t) }
func TestOther(t *testing.T)  { check.Want(t) }
func TestTwice(t *testing.T)  { testutil.Same(t) }
`,
		"server/internal/api/ext_test.go":   "package api_test\n\nimport \"testing\"\n\nfunc TestExternal(t *testing.T) { t.Error(\"ext\") }\n",
		"server/internal/boom/boom_test.go": "package boom\n\nimport (\n\t\"strings\"\n\t\"testing\"\n)\n\nfunc TestBoom(t *testing.T) { _ = strings.Repeat(\"x\", -len(t.Name())) }\n",
		"server/testutil/want.go":           "package testutil\n\nimport \"testing\"\n\nfunc Want(t *testing.T) { t.Error(\"not ok\") }\n",
		"server/testutil/same.go":           "package testutil\n\nimport \"testing\"\n\nfunc Same(t *testing.T) { t.Error(\"which\") }\n",
		"server/nested/go.mod":              "module example.com/server/nested\n\ngo 1.25\n",
		"server/nested/in/in_test.go":       "package in\n\nimport \"testing\"\n\nfunc TestIn(t *testing.T) { t.Error(\"in\") }\n",
		"lib/go.mod":                        "module example.com/lib\n\ngo 1.25\n",
		"lib/check/check.go":                "package check\n\nimport \"testing\"\n\nfunc Want(t *testing.T) { t.Error(\"check\") }\n",
		"lib/check/same.go":                 "package check\n",
		"lib/deep/deep_test.go":             "package deep\n\nimport \"testing\"\n\nfunc TestLib(t *testing.T) { t.Error(\"lib\") }\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// TestFailuresNameFilesOfTheWorkspace: what go test names by a base name or an absolute path is
// located in the file it is, whatever package, module or stack it came from.
func TestFailuresNameFilesOfTheWorkspace(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command")
	}
	root := locatedTree(t)
	type want struct {
		file string // relative to the member; "" for no location
		line int
	}
	members := map[string]map[string]want{
		"server": {
			"TestTop":      {"top_test.go", 5},
			"TestPlain":    {"internal/api/api_test.go", 10},
			"TestSkip":     {"internal/api/api_test.go", 11},
			"one":          {"internal/api/api_test.go", 12},
			"TestHelper":   {"testutil/want.go", 5},
			"TestOther":    {"../lib/check/check.go", 5},
			"TestTwice":    {},
			"TestExternal": {"internal/api/ext_test.go", 5},
			"TestBoom":     {"internal/boom/boom_test.go", 8},
		},
		"server/nested": {"TestIn": {"in/in_test.go", 5}},
		"lib":           {"TestLib": {"deep/deep_test.go", 5}},
	}
	for _, flags := range [][]string{nil, {"-trimpath"}} {
		for member, wants := range members {
			t.Run(strings.Join(append([]string{member}, flags...), " "), func(t *testing.T) {
				dir := filepath.Join(root, filepath.FromSlash(member))
				cmd := exec.Command("go", append([]string{"test", "-json", "./..."}, flags...)...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local", "GOWORK="+filepath.Join(root, "go.work"))
				var errs bytes.Buffer
				cmd.Stderr = &errs
				out, _ := cmd.Output() // its tests fail
				report := filepath.Join(t.TempDir(), "r.jsonl")
				if err := os.WriteFile(report, out, 0o644); err != nil {
					t.Fatal(err)
				}
				res, err := New(Options{}).collect(context.Background(), protocol.CollectParams{Root: root, Member: member, Format: FormatTestJSON, Reports: []string{report}})
				if err != nil {
					t.Fatal(err)
				}
				seen := map[string]bool{}
				for _, c := range res.Cases {
					w, ok := wants[c.Test.Case]
					if !ok {
						continue
					}
					seen[c.Test.Case] = true
					switch {
					case w.file == "":
						if c.Location != nil || !strings.HasPrefix(c.Message, "same.go:5: ") {
							t.Errorf("%s: %+v %q, want no location and the file in the message", c.Test.Case, c.Location, c.Message)
						}
					case c.Location == nil || c.Location.File != w.file || c.Location.Line != w.line:
						t.Errorf("%s: located at %+v, want %s:%d", c.Test.Case, c.Location, w.file, w.line)
					}
				}
				if len(seen) != len(wants) {
					t.Errorf("cases %v of %d wanted\n%s", seen, len(wants), errs.String())
				}
			})
		}
	}
}

// TestLocatedByALink: a workspace asked for by a link still finds the files a stack names by
// their real path.
func TestLocatedByALink(t *testing.T) {
	root := locatedTree(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skip("no links here")
	}
	s := newSources(link, filepath.Join(link, "server"))
	if got := s.locate("example.com/server/internal/boom", filepath.Join(root, "server", "internal", "boom", "boom_test.go")); got != "internal/boom/boom_test.go" {
		t.Errorf("located %q", got)
	}
}
