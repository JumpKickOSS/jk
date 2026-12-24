package gopack

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack/testjson"
	"jumpkick.build/jk/protocol"
)

func locatedTree(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "my work") // a space, as home directories have
	dep := filepath.Join(filepath.Dir(root), "dep")
	if err := os.MkdirAll(dep, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"go.mod": "module example.com/dep\n\ngo 1.25\n",
		"dep.go": "package dep\n\nimport \"testing\"\n\nfunc Want(t *testing.T) { t.Error(\"dep\") }\n",
	} {
		if err := os.WriteFile(filepath.Join(dep, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{
		"go.work":       "go 1.25\n\nuse (\n\t./server\n\t./server/nested\n\t./lib\n)\n",
		"server/go.mod": "module example.com/server\n\ngo 1.25\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => " + filepath.ToSlash(strconv.Quote(dep)) + "\n",
		// Names a dependency and the standard library also have, and one another package has.
		"server/other/dep.go":            "package other\n\n\n\n\n\n",
		"server/other/testing.go":        "package other\n",
		"server/internal/api/helpers.go": "package api\n",
		"server/util/helpers.go":         "package util\n\nimport \"testing\"\n\nfunc Want(t *testing.T) { t.Error(\"util\") }\n",
		"server/top_test.go":             "package server\n\nimport \"testing\"\n\nfunc TestTop(t *testing.T) { t.Error(\"top\") }\n",
		"server/internal/api/api.go":     "package api\n",
		"server/internal/api/api_test.go": `package api

import (
	"testing"

	"example.com/dep"
	"example.com/lib/check"
	"example.com/server/testutil"
	"example.com/server/util"
)

func TestPlain(t *testing.T) { t.Error("plain") }
func TestSkip(t *testing.T)  { t.Skip("later") }
func TestSub(t *testing.T)   { t.Run("one", func(t *testing.T) { t.Error("sub") }) }
func TestHelper(t *testing.T) { testutil.Want(t) }
func TestOther(t *testing.T)  { check.Want(t) }
func TestTwice(t *testing.T)  { testutil.Same(t) }
func TestUtil(t *testing.T)   { util.Want(t) }
func TestDep(t *testing.T)    { dep.Want(t) }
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
			"TestPlain":    {"internal/api/api_test.go", 12},
			"TestSkip":     {"internal/api/api_test.go", 13},
			"one":          {"internal/api/api_test.go", 14},
			"TestHelper":   {"testutil/want.go", 5},
			"TestOther":    {"../lib/check/check.go", 5},
			"TestTwice":    {"testutil/same.go", 5},
			"TestUtil":     {"util/helpers.go", 5},
			"TestDep":      {},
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
				cmd := exec.Command("go", slices.Concat(goTest, flags, []string{"./..."})...)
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
						if c.Location != nil || !strings.Contains(c.Message, "dep.go:5: dep") {
							t.Errorf("%s: %+v %q, want no location and the file in the message", c.Test.Case, c.Location, c.Message)
						}
					case c.Location == nil || c.Location.File != w.file || c.Location.Line != w.line:
						t.Errorf("%s: located at %+v, want %s:%d", c.Test.Case, c.Location, w.file, w.line)
					}
					if flags == nil && strings.Contains(c.Output, filepath.ToSlash(root)+"/") && c.Exception == "" {
						t.Errorf("%s: its output names its file by path, go test by name: %q", c.Test.Case, c.Output)
					}
				}
				if len(seen) != len(wants) {
					t.Errorf("cases %v of %d wanted\n%s", seen, len(wants), errs.String())
				}
			})
		}
	}
}

// TestStackFilesOfTheWorkspace: a frame in a dependency kept inside the workspace (vendored, or a
// module cache or toolchain there) is not where a test failed, nor is a line its file does not have.
func TestStackFilesOfTheWorkspace(t *testing.T) {
	root := t.TempDir()
	s := newSources(root, filepath.Join(root, "server"))
	for _, c := range []struct {
		file string
		line int
		want string
	}{
		{"server/a/a.go", 2, "a/a.go"},
		{"server/a/a.go", 4, ""},
		{"server/vendor/example.com/d/d.go", 1, ""},
		{"vendor/example.com/d/d.go", 1, ""},
		{"gopath/pkg/mod/example.com/d@v1.2.3/d.go", 1, ""},
		{".cache/go/src/strings/strings.go", 1, ""},
	} {
		p := filepath.Join(root, filepath.FromSlash(c.file))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package p\n\n// end\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := s.locate(p, c.line); got != c.want {
			t.Errorf("%s:%d located in %q, want %q", c.file, c.line, got, c.want)
		}
	}
}

// TestRaceLineIsNoLocation: the line the testing package adds to a test the race detector failed
// names testing.go, wherever its toolchain is.
func TestRaceLineIsNoLocation(t *testing.T) {
	root := t.TempDir()
	gen := filepath.Join(root, "testing.go")
	if err := os.WriteFile(gen, bytes.Repeat([]byte("\n"), 2000), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"testing.go", filepath.ToSlash(gen)} {
		stream := fmt.Sprintf(`{"Action":"run","Package":"p","Test":"TestR"}
{"Action":"output","Package":"p","Test":"TestR","Output":%q}
{"Action":"fail","Package":"p","Test":"TestR"}
{"Action":"fail","Package":"p"}
`, "    "+name+":1867: race detected during execution of test\n")
		r, err := testjson.Parse(strings.NewReader(stream), newSources(root, root).locate)
		if err != nil {
			t.Fatal(err)
		}
		if c := r.Cases[0]; c.Location != nil || c.Message != "race detected during execution of test" {
			t.Errorf("%s: %+v %q", name, c.Location, c.Message)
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
	if got := s.locate(filepath.Join(root, "server", "internal", "boom", "boom_test.go"), 8); got != "internal/boom/boom_test.go" {
		t.Errorf("located %q", got)
	}
}
