package golist

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const listing = `{"ImportPath":"example.com/m/a","Name":"a","Dir":"/m/a","GoFiles":["a.go"],"EmbedFiles":["x.txt"],"TestGoFiles":["a_test.go"],"Module":{"Path":"example.com/m","Main":true},"Match":["./..."]}
{"ImportPath":"example.com/m/a [example.com/m/a.test]","Name":"a","ForTest":"example.com/m/a","GoFiles":["a.go","a_test.go"],"Module":{"Path":"example.com/m","Main":true}}
{"ImportPath":"example.com/m/a_test [example.com/m/a.test]","Name":"a_test","ForTest":"example.com/m/a","Module":{"Path":"example.com/m","Main":true}}
{"ImportPath":"example.com/m/a.test","Name":"main","Module":{"Path":"example.com/m","Main":true}}
{"ImportPath":"fmt","Name":"fmt","Standard":true}
{"ImportPath":"golang.org/x/sys/unix","Name":"unix","Module":{"Path":"golang.org/x/sys","Version":"v0.50.0"},"DepOnly":true}
`

func TestParseAndClassify(t *testing.T) {
	pkgs, err := ParseList([]byte(listing))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		id                          string
		base                        string
		variant, testMain, inModule bool
	}{
		{"example.com/m/a", "example.com/m/a", false, false, true},
		{"example.com/m/a [example.com/m/a.test]", "example.com/m/a", true, false, true},
		{"example.com/m/a_test [example.com/m/a.test]", "example.com/m/a_test", true, false, true},
		{"example.com/m/a.test", "example.com/m/a.test", true, true, true},
		{"fmt", "fmt", false, false, false},
		{"golang.org/x/sys/unix", "golang.org/x/sys/unix", false, false, false},
	}
	if len(pkgs) != len(tests) {
		t.Fatalf("%d packages", len(pkgs))
	}
	for i, tt := range tests {
		p := pkgs[i]
		if p.ImportPath != tt.id || p.BasePath() != tt.base || p.IsTestVariant() != tt.variant || p.IsTestMain() != tt.testMain || p.InModule() != tt.inModule {
			t.Errorf("%s: base=%q variant=%v main=%v inModule=%v", p.ImportPath, p.BasePath(), p.IsTestVariant(), p.IsTestMain(), p.InModule())
		}
	}
	if got := pkgs[0].SourceFiles(); !slices.Equal(got, []string{"a.go", "x.txt"}) {
		t.Errorf("source files %v", got)
	}
	if got := pkgs[0].TestFiles(); !slices.Equal(got, []string{"a_test.go"}) {
		t.Errorf("test files %v", got)
	}
	if _, err := ParseList([]byte(`{"ImportPath": 1}`)); err == nil {
		t.Error("bad listing parsed")
	}
}

type fakeRunner struct {
	out []byte
	err error
}

func (f fakeRunner) Run(context.Context, string, string, []string, ...string) ([]byte, error) {
	return f.out, f.err
}

func TestList(t *testing.T) {
	boom := errors.New("exit status 1: pattern matches nothing")
	tests := []struct {
		name    string
		r       fakeRunner
		n       int
		wantErr bool
	}{
		{"clean", fakeRunner{out: []byte(listing)}, 6, false},
		{"non-zero exit with packages (go list -e)", fakeRunner{out: []byte(listing), err: boom}, 6, false},
		{"non-zero exit with nothing", fakeRunner{err: boom}, 0, true},
		{"garbage", fakeRunner{out: []byte("not json"), err: boom}, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pkgs, err := List(context.Background(), tt.r, "go", ".", nil, true)
			if (err != nil) != tt.wantErr || len(pkgs) != tt.n {
				t.Errorf("%d packages, err %v", len(pkgs), err)
			}
		})
	}
	if got := ListArgs(true); !slices.Equal(got, []string{"list", "-e", "-json=" + listFields, "-deps", "-test", "./..."}) {
		t.Errorf("args %v", got)
	}
	if got := ListArgs(false, "./a"); !slices.Equal(got, []string{"list", "-e", "-json=" + listFields, "-deps", "./a"}) {
		t.Errorf("args without tests %v", got)
	}
	if got := GoEnv(true); !slices.Equal(got, []string{"GOTOOLCHAIN=local", "GOPROXY=off"}) {
		t.Errorf("env %v", got)
	}
}

func TestExecRunner(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	out, err := ExecRunner{}.Run(context.Background(), goBin, t.TempDir(), []string{"GOTOOLCHAIN=local"}, "env", "GOTOOLCHAIN")
	if err != nil || string(out) != "local\n" {
		t.Errorf("go env: %q %v", out, err)
	}
	if _, err := (ExecRunner{}).Run(context.Background(), goBin, t.TempDir(), nil, "no-such-subcommand"); err == nil {
		t.Error("failing go command gave no error")
	}
}

// TestListFieldsReadAsAll: go list asked for Package's fields only reads as the full -json does
// (the field selection drops nothing the pack reads), on this repository's own module.
func TestListFieldsReadAsAll(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	env := append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=mod")
	dir := "../.."
	full, err := ExecRunner{}.Run(context.Background(), goBin, dir, env, "list", "-e", "-json", "-deps", "-test", "./...")
	if err != nil {
		t.Fatal(err)
	}
	some, err := ExecRunner{}.Run(context.Background(), goBin, dir, env, ListArgs(true)...)
	if err != nil {
		t.Fatal(err)
	}
	a, err1 := ParseList(full)
	b, err2 := ParseList(some)
	if err1 != nil || err2 != nil || len(a) == 0 {
		t.Fatalf("%v %v %d", err1, err2, len(a))
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("go list -json=<fields> read differently from -json (%d and %d packages)", len(a), len(b))
	}
	if !strings.Contains(listFields, "XTestEmbedPatterns") || !strings.Contains(listFields, "Module") {
		t.Errorf("fields %s", listFields)
	}
}

// TestCommandEnv: the environment a chosen go binary runs in names that binary's own install,
// whatever install the inherited GOROOT names; a bare name keeps the environment as it is.
func TestCommandEnv(t *testing.T) {
	root := filepath.Join("opt", "go1.27.4")
	other := filepath.Join("usr", "local", "go1.27.3")
	goBin := filepath.Join(root, "bin", "go")
	bin := filepath.Join(root, "bin")
	sep := string(os.PathListSeparator)
	for _, tc := range []struct {
		name  string
		goBin string
		env   []string
		fold  bool
		want  []string
	}{
		{"inherited GOROOT of another install", goBin,
			[]string{"HOME=/h", "GOROOT=" + other, "GOTOOLDIR=" + filepath.Join(other, "pkg", "tool"), "PATH=/usr/bin"},
			false, []string{"HOME=/h", "PATH=" + bin + sep + "/usr/bin", "GOROOT=" + root}},
		{"no GOROOT", goBin, []string{"PATH=/usr/bin"}, false,
			[]string{"PATH=" + bin + sep + "/usr/bin", "GOROOT=" + root}},
		{"GOROOT of the same install", goBin, []string{"GOROOT=" + root, "PATH=/usr/bin"}, false,
			[]string{"PATH=" + bin + sep + "/usr/bin", "GOROOT=" + root}},
		{"no PATH", goBin, []string{"GOFLAGS=-mod=mod"}, false,
			[]string{"GOFLAGS=-mod=mod", "PATH=" + bin, "GOROOT=" + root}},
		{"the last PATH wins", goBin, []string{"PATH=/a", "PATH=/b"}, false,
			[]string{"PATH=" + bin + sep + "/b", "GOROOT=" + root}},
		{"names fold where the platform folds them", goBin, []string{"Path=/a", "GoRoot=" + other}, true,
			[]string{"PATH=" + bin + sep + "/a", "GOROOT=" + root}},
		{"names keep their case elsewhere", goBin, []string{"Path=/a", "PATH=/b"}, false,
			[]string{"Path=/a", "PATH=" + bin + sep + "/b", "GOROOT=" + root}},
		{"a binary outside a bin directory finds its own root", filepath.Join("x", "go"),
			[]string{"GOROOT=" + other, "PATH=/b"}, false, []string{"PATH=x" + sep + "/b"}},
		{"a bare name is the environment's go", "go", []string{"GOROOT=" + other, "PATH=/b"}, false,
			[]string{"GOROOT=" + other, "PATH=/b"}},
		{"no binary", "", []string{"GOROOT=" + other}, false, []string{"GOROOT=" + other}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := commandEnv(tc.goBin, slices.Clone(tc.env), tc.fold); !slices.Equal(got, tc.want) {
				t.Errorf("commandEnv(%q, %q)\n got %q\nwant %q", tc.goBin, tc.env, got, tc.want)
			}
		})
	}
}

// None of jk's own secrets is in the environment of a go command, whichever go it is.
func TestCommandEnvHoldsNoneOfJksSecrets(t *testing.T) {
	for _, goBin := range []string{"", "go", filepath.Join("opt", "go", "bin", "go")} {
		got := CommandEnv(goBin, []string{"HOME=/h", "JK_CACHE_KEY_SEED=fake-seed", "JK_CACHE_REMOTE_TOKEN=fake-token", "JK_REPO_CORP_PASSWORD=fake-pw", "GITHUB_TOKEN=the-shells"})
		if s := strings.Join(got, "\n"); strings.Contains(s, "fake-") || !strings.Contains(s, "HOME=/h") || !strings.Contains(s, "GITHUB_TOKEN=the-shells") {
			t.Errorf("CommandEnv(%q) = %q", goBin, got)
		}
	}
}

// TestExecRunnerIgnoresAnotherInstallsGOROOT: a go binary run where GOROOT names another install
// (seen: jk chose go1.27.4 from the module cache's toolchains while the shell's GOROOT named
// go1.27.3, and every listing failed on the compiler's version) still runs its own compiler and
// standard library. The other install is an empty directory here: one real go is enough.
func TestExecRunnerIgnoresAnotherInstallsGOROOT(t *testing.T) {
	found, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	cmd := exec.Command(found, "env", "GOROOT")
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	root := strings.TrimSpace(string(out))
	goBin := filepath.Join(root, "bin", filepath.Base(found))
	other := t.TempDir()
	env := []string{"GOTOOLCHAIN=local", "GOROOT=" + other, "GOTOOLDIR=" + filepath.Join(other, "pkg", "tool")}
	got, err := ExecRunner{}.Run(context.Background(), goBin, t.TempDir(), env, "list", "-f", "{{.Dir}}", "fmt")
	if want := filepath.Join(root, "src", "fmt"); err != nil || strings.TrimSpace(string(got)) != want {
		t.Errorf("go list fmt under GOROOT=%s: %q %v, want %s", other, got, err, want)
	}
}
