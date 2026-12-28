// Package golist runs and reads go list -json: the pack's view of a module's packages, their
// files, dependencies and test variants. The go command is reached through an injectable Runner so
// tests replay recorded output.
package golist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"

	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/secrets"
)

// Runner runs a go command. Tests substitute recorded output; the default runs the real binary.
type Runner interface {
	// Run runs goBin with args in dir, with env added to the process environment, and returns
	// its standard output. A non-zero exit is an error that carries standard error, but the
	// output read so far is still returned (go list -e prints packages and exits non-zero).
	Run(ctx context.Context, goBin, dir string, env []string, args ...string) ([]byte, error)
}

// ExecRunner runs the real go binary.
type ExecRunner struct{}

// Run implements Runner. The proxies are env's, the asker's, never this process's.
func (ExecRunner) Run(ctx context.Context, goBin, dir string, env []string, args ...string) ([]byte, error) {
	cmd := proc.CommandContext(ctx, goBin, args...)
	proc.In(cmd, dir)
	cmd.Env = CommandEnv(goBin, append(netproxy.Without(os.Environ()), env...))
	if dir != "" && runtime.GOOS != "windows" {
		// The go command names directories as os.Getwd does: $PWD when it is this directory,
		// else the path with every symbolic link resolved. Inherited, PWD names this process's
		// directory, and under a link (macOS's /var/tmp is /private/var/tmp) go list's paths
		// would fall outside the member they were asked about.
		cmd.Env = append(cmd.Env, "PWD="+dir)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.Bytes(), fmt.Errorf("%s %s: %s", goBin, strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

// CommandEnv is env (NAME=value lines, the last of a name winning, as os/exec takes them) made
// to agree with goBin, the go binary the pack chose. A path's install comes first on PATH, and
// GOROOT names its root (the directory above its bin, as the toolchain's activation sets it for
// a build) while GOTOOLDIR is dropped: inherited, they name whatever install the asker's shell
// has, and a go of one release running another's compiler fails ("compile: version go1.27.3
// does not match go tool version go1.27.4"). A bare name is the go the environment finds, so
// the environment's GOROOT stays. The pack runs go with GOTOOLCHAIN=local; a go that switches
// toolchains sets GOROOT for the one it starts itself. jk's own secrets are taken out, as they are
// of every process jkd starts.
func CommandEnv(goBin string, env []string) []string {
	return commandEnv(goBin, secrets.WithoutOwn(env, nil), runtime.GOOS == "windows")
}

// commandEnv is CommandEnv with the platform's rule for names: fold says names ignore case.
func commandEnv(goBin string, env []string, fold bool) []string {
	if goBin == "" || filepath.Base(goBin) == goBin {
		return env
	}
	is := func(kv, name string) bool {
		k, _, ok := strings.Cut(kv, "=")
		return ok && (k == name || fold && strings.EqualFold(k, name))
	}
	bin := filepath.Dir(goBin)
	path, hasPath := "", false
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		switch {
		case is(kv, "GOROOT"), is(kv, "GOTOOLDIR"):
			continue
		case is(kv, "PATH"):
			_, path, _ = strings.Cut(kv, "=")
			hasPath = true
			continue
		}
		out = append(out, kv)
	}
	if hasPath && path != "" {
		path = bin + string(os.PathListSeparator) + path
	} else {
		path = bin
	}
	out = append(out, "PATH="+path)
	if filepath.Base(bin) == "bin" {
		out = append(out, "GOROOT="+filepath.Dir(bin))
	}
	return out
}

// Package is the part of go list -json the pack reads.
type Package struct {
	Dir             string
	ImportPath      string
	Name            string
	Doc             string
	Target          string
	Export          string
	Standard        bool
	ForTest         string
	Module          *Module
	Match           []string
	DepOnly         bool
	Incomplete      bool
	Error           *PackageError
	DepsErrors      []*PackageError
	Deps            []string
	Imports         []string
	ImportMap       map[string]string
	GoFiles         []string
	CgoFiles        []string
	CFiles          []string
	CXXFiles        []string
	MFiles          []string
	HFiles          []string
	FFiles          []string
	SFiles          []string
	SwigFiles       []string
	SwigCXXFiles    []string
	SysoFiles       []string
	IgnoredGoFiles  []string
	EmbedFiles      []string
	TestGoFiles     []string
	TestEmbedFiles  []string
	XTestGoFiles    []string
	XTestEmbedFiles []string
	CompiledGoFiles []string
	// The //go:embed patterns, relative to Dir ("templates", "static/*.css", "all:assets").
	EmbedPatterns      []string
	TestEmbedPatterns  []string
	XTestEmbedPatterns []string
	// The flags of its #cgo lines, ${SRCDIR} written out.
	CgoCFLAGS   []string
	CgoCPPFLAGS []string
	CgoCXXFLAGS []string
	CgoFFLAGS   []string
	CgoLDFLAGS  []string
}

// listFields are Package's field names, comma-separated: what go list -json is asked for.
var listFields = func() string {
	t := reflect.TypeOf(Package{})
	names := make([]string, t.NumField())
	for i := range names {
		names[i] = t.Field(i).Name
	}
	return strings.Join(names, ",")
}()

// Module is a package's module.
type Module struct {
	Path      string
	Version   string
	Main      bool
	Dir       string
	GoMod     string
	GoVersion string
	Replace   *Module
}

// PackageError is a go list error.
type PackageError struct {
	ImportStack []string
	Pos         string
	Err         string
}

// IsTestVariant reports whether p is a test build of a package ("p [p.test]", "p_test [p.test]").
func (p *Package) IsTestVariant() bool {
	return p.ForTest != "" || strings.HasSuffix(p.ImportPath, ".test")
}

// IsTestMain reports whether p is the generated test main ("p.test").
func (p *Package) IsTestMain() bool {
	return p.Name == "main" && strings.HasSuffix(p.ImportPath, ".test") && p.ForTest == ""
}

// BasePath is the import path without a test-variant suffix (" [p.test]").
func (p *Package) BasePath() string {
	path, _, _ := strings.Cut(p.ImportPath, " ")
	return path
}

// SourceFiles are every file that feeds the build of p (not its tests), relative to p.Dir.
func (p *Package) SourceFiles() []string {
	var out []string
	for _, l := range [][]string{p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles, p.SwigFiles, p.SwigCXXFiles, p.SysoFiles, p.EmbedFiles} {
		out = append(out, l...)
	}
	return out
}

// TestFiles are the files only its tests add, relative to p.Dir.
func (p *Package) TestFiles() []string {
	var out []string
	for _, l := range [][]string{p.TestGoFiles, p.XTestGoFiles, p.TestEmbedFiles, p.XTestEmbedFiles} {
		out = append(out, l...)
	}
	return out
}

// InModule reports whether p belongs to the main module(s) of the listing (not the standard
// library, not a dependency from the module cache).
func (p *Package) InModule() bool { return p.Module != nil && p.Module.Main && !p.Standard }

// ParseList reads the concatenated JSON objects go list -json prints.
func ParseList(data []byte) ([]*Package, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var out []*Package
	for {
		p := new(Package)
		err := dec.Decode(p)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, fmt.Errorf("go list output: %w", err)
		}
		out = append(out, p)
	}
}

// ListArgs are the arguments the pack lists a member with: its packages and their dependencies,
// and with tests the test variants and what only they import (go list -test, which fetches the
// test-only modules on a cold module cache: a build that runs no test lists without it, as go
// build ./... loads only what it builds).
//
// -json names the fields Package reads: the go command then computes only those (not Stale,
// which hashes every package's inputs, standard library included): jk's own module 0.37 → 0.26 s.
func ListArgs(tests bool, patterns ...string) []string {
	args := []string{"list", "-e", "-json=" + listFields, "-deps"}
	if tests {
		args = append(args, "-test")
	}
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	return append(args, patterns...)
}

// GoEnv is the environment every go invocation of the pack carries: the bound toolchain only
// (no switching behind jk's back), and no network when offline.
func GoEnv(offline bool) []string {
	env := []string{"GOTOOLCHAIN=local"}
	if offline {
		env = append(env, "GOPROXY=off")
	}
	return env
}

// List runs go list -e -json -deps (and -test with tests) over patterns in dir.
func List(ctx context.Context, r Runner, goBin, dir string, env []string, tests bool, patterns ...string) ([]*Package, error) {
	out, runErr := r.Run(ctx, goBin, dir, env, ListArgs(tests, patterns...)...)
	pkgs, err := ParseList(out)
	if err != nil {
		if runErr != nil {
			return nil, runErr
		}
		return nil, err
	}
	if len(pkgs) == 0 && runErr != nil {
		return nil, runErr
	}
	return pkgs, nil
}
