package gopack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/gopack/golist"
)

// The effective go environment (review C7)
//
// What the go command builds depends on settings that come from three places: the process's
// environment, the go env -w file ($GOENV, default <user config dir>/go/env), and defaults it
// derives (CGO_ENABLED is 1 only when a C compiler is found on PATH). Keying a few variables of the
// client's environment misses the other two: static and dynamic binaries swapped places under one
// link key. So every plan resolves go env -json once, in the job's environment, keys the effective
// values that change what is built (keyedGoEnv) as one key item, and hands them to every go
// process that builds, vets or lists explicitly, so the file and the defaults cannot differ between
// plan and run. go test is not handed them: the tests would see them, where go test shows them the
// user's environment alone. It works out the same values from that environment and the same file.

// unkeyedGoEnv are the go env values that do not change what is compiled or linked: where caches
// and downloads live, how modules are fetched and verified (go.sum pins what is fetched),
// read-only facts of the toolchain already in the key (its root, tool directory and version), the
// module's own paths, and GOGCCFLAGS (derived from the others, and it names a fresh temporary
// directory on every call).
var unkeyedGoEnv = map[string]bool{
	"GOCACHE": true, "GOCACHEPROG": true, "GOENV": true, "GOMODCACHE": true, "GOPATH": true, "GOBIN": true,
	"GOPROXY": true, "GONOPROXY": true, "GONOSUMDB": true, "GOPRIVATE": true, "GOSUMDB": true,
	"GOINSECURE": true, "GOVCS": true, "GOAUTH": true, "GOTMPDIR": true, "GOTELEMETRY": true,
	"GOTELEMETRYDIR": true, "GOROOT": true, "GOTOOLDIR": true, "GOVERSION": true, "GOMOD": true,
	"GOWORK": true, "GOGCCFLAGS": true, "GOTOOLCHAIN": true, "GOPACKAGESDRIVER": true,
}

// cgoEnvInputs are what a C compiler reads from the environment beyond the go command's own
// settings: keyed as env inputs when cgo is on.
var cgoEnvInputs = []string{"CPATH", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH", "LIBRARY_PATH",
	"PKG_CONFIG_PATH", "PKG_CONFIG_LIBDIR", "SDKROOT", "MACOSX_DEPLOYMENT_TARGET"}

// goEnv is one resolution of go env -json.
type goEnv struct {
	keyed  map[string]string // the values that change the build
	digest string            // sha256 hex over keyed, sorted
	// listKey also covers what changes go list's answer without changing the build: where the
	// module cache and the workspace file are.
	listKey string
	cc      string // the C compiler found on PATH ("" when cgo is off or none is found)
	ccTag   string // the compiler's stamp, folded: an upgrade in place changes it
	// goroot and modcache are where the toolchain and the module cache are.
	goroot, modcache string
	// file is the go env -w file ("" for none, or GOENV=off).
	file string
	// work is the go.work the member builds under ("" for none, or GOWORK=off).
	work string
}

// passed are the keyed values a go process is handed explicitly: all but the ones the go command
// derives and will not take from the environment.
func (e *goEnv) passed() map[string]string {
	out := make(map[string]string, len(e.keyed))
	for k, v := range e.keyed {
		switch k {
		case "GOEXE", "GOHOSTOS", "GOHOSTARCH":
			continue
		}
		out[k] = v
	}
	return out
}

// flags are the effective GOFLAGS.
func (e *goEnv) flags() []string { return strings.Fields(e.keyed["GOFLAGS"]) }

// flag is the value GOFLAGS gives a flag, the last one's ("true" for one without a value), "" when it
// does not name it.
func (e *goEnv) flag(name string) string {
	out := ""
	for _, f := range e.flags() {
		if n, v, hasValue := strings.Cut(strings.TrimLeft(f, "-"), "="); n == name {
			if out = v; !hasValue {
				out = "true"
			}
		}
	}
	return out
}

// cgo reports whether cgo is effectively on.
func (e *goEnv) cgo() bool { return e.keyed["CGO_ENABLED"] == "1" }

// goEnvCache remembers go env -json per go binary, directory (GOWORK is the nearest go.work at or
// above it) and the variables it reads, while the go env -w file, the go binary, the C compiler and
// every place a go.work was looked for keep their stamps.
type goEnvCache struct {
	mu      sync.Mutex
	entries map[string]goEnvEntry
}

type goEnvEntry struct {
	env    *goEnv
	stamps string // the stamps of the files it depends on
	files  []string
}

// readsGoEnv reports whether go env's answer can depend on a variable: the go command's own
// settings, the C toolchain's, and what locates the go env -w file and the compilers.
func readsGoEnv(name string) bool {
	switch name {
	case "PATH", "HOME", "XDG_CONFIG_HOME", "APPDATA", "USERPROFILE", "home",
		"CC", "CXX", "AR", "FC", "PKG_CONFIG":
		return true
	}
	return strings.HasPrefix(name, "GO") || strings.HasPrefix(name, "CGO_")
}

// resolve runs go env -json under env (the job's environment as NAME=value lines plus the
// pack's own settings), or answers from the cache.
func (c *goEnvCache) resolve(ctx context.Context, r golist.Runner, goBin, dir string, env []string) (*goEnv, error) {
	var parts []string
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); readsGoEnv(k) {
			parts = append(parts, kv)
		}
	}
	sort.Strings(parts)
	key := goBin + "\x00" + dir + "\x00" + strings.Join(parts, "\x00")
	c.mu.Lock()
	e, ok := c.entries[key]
	c.mu.Unlock()
	if ok && stampFiles(e.files) == e.stamps {
		return e.env, nil
	}
	out, err := r.Run(ctx, goBin, dir, env, "env", "-json")
	if err != nil {
		return nil, err
	}
	all := map[string]string{}
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("go env -json: %w", err)
	}
	ge := &goEnv{keyed: map[string]string{}, goroot: all["GOROOT"], modcache: all["GOMODCACHE"]}
	for k, v := range all {
		if !unkeyedGoEnv[k] {
			ge.keyed[k] = v
		}
	}
	if w := all["GOWORK"]; w != "off" {
		ge.work = w
	}
	files := append(workCandidates(dir, ge.work), goBin)
	if f := all["GOENV"]; f != "" && f != "off" {
		ge.file = f
		files = append(files, f)
	}
	if ge.cgo() {
		ge.cc = lookPathIn(firstField(all["CC"]), env)
		if ge.cc != "" {
			files = append(files, ge.cc)
			if st, _, err := fstamp.Stat(ge.cc); err == nil {
				ge.ccTag = fmt.Sprint(st.Fold())
			}
		}
	}
	h := sha256.New()
	for _, k := range slices.Sorted(maps.Keys(ge.keyed)) {
		fmt.Fprintf(h, "%s=%s\n", k, ge.keyed[k])
	}
	ge.digest = hex.EncodeToString(h.Sum(nil))
	fmt.Fprintf(h, "GOMODCACHE=%s\nGOPATH=%s\nGOWORK=%s\n", all["GOMODCACHE"], all["GOPATH"], all["GOWORK"])
	ge.listKey = hex.EncodeToString(h.Sum(nil))
	e = goEnvEntry{env: ge, files: files, stamps: stampFiles(files)}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]goEnvEntry{}
	}
	if len(c.entries) > 512 {
		clear(c.entries) // one entry per member and distinct environment: bounded
	}
	c.entries[key] = e
	c.mu.Unlock()
	return ge, nil
}

func stampFiles(files []string) string { return stamp(files) }

// workCandidates are the paths where a go.work would be the one a member at dir builds under: from
// dir up to work, the one found, or to the file system's root. One made at any of them, or removed,
// changes GOWORK.
func workCandidates(dir, work string) []string {
	var out []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		f := filepath.Join(d, "go.work")
		out = append(out, f)
		if f == work || d == filepath.Dir(d) {
			return out
		}
	}
}

// setting is what the environment, the go env -w file, or the toolchain's own go.env gives a go
// setting, "" for none: the order the go command asks them in.
func (e *goEnv) setting(jobEnv map[string]string, name string) (string, error) {
	if v := jobEnv[name]; v != "" {
		return v, nil
	}
	files := []string{filepath.Join(e.goroot, "go.env")}
	if e.file != "" {
		files = slices.Insert(files, 0, e.file)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		for _, l := range strings.Split(string(b), "\n") {
			if k, v, _ := strings.Cut(strings.TrimSpace(l), "="); k == name && v != "" {
				return v, nil
			}
		}
	}
	return "", nil
}

func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}

// lookPathIn finds an executable as the go command would: a path as is, a bare name on env's PATH.
func lookPathIn(name string, env []string) string {
	if name == "" {
		return ""
	}
	if filepath.IsAbs(name) || strings.ContainsRune(name, filepath.Separator) {
		return name
	}
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			continue
		}
		p := filepath.Join(d, name)
		if lp, err := exec.LookPath(p); err == nil {
			return lp
		}
	}
	return ""
}
