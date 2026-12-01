package golist

import (
	"context"
	"errors"
	"os"
	"os/exec"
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
