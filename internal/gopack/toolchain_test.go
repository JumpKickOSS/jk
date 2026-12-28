package gopack

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack/gomod"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/osfile/osfiletest"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/validate"
)

var linuxAmd64 = protocol.Platform{OS: "linux", Arch: "amd64"}

func TestTokens(t *testing.T) {
	tok := Token("go1.27.3", linuxAmd64)
	if tok != "toolchain:go:1.27.3-linux-amd64" {
		t.Fatal(tok)
	}
	v, p, ok := ParseToken(tok)
	if !ok || v != "1.27.3" || p != linuxAmd64 {
		t.Errorf("ParseToken: %q %+v %v", v, p, ok)
	}
	v, p, ok = ParseToken("toolchain:go:1.27rc1-darwin-arm64")
	if !ok || v != "1.27rc1" || p.OS != "darwin" || p.Arch != "arm64" {
		t.Errorf("rc: %q %+v %v", v, p, ok)
	}
	for _, bad := range []string{"toolchain:jdk:25-linux-amd64", "toolchain:go:1.27", "go1.27"} {
		if _, _, ok := ParseToken(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestRequests(t *testing.T) {
	tests := []struct {
		in        string
		satisfied []string
		not       []string
		str       string
	}{
		{"1.25", []string{"1.25.0", "1.25rc1", "1.27.3"}, []string{"1.24.9"}, ">=1.25"},
		{">=1.27.3", []string{"1.27.3", "1.28.0"}, []string{"1.27.2", "1.27rc1"}, ">=1.27.3"},
		{"=1.27.3", []string{"1.27.3", "go1.27.3"}, []string{"1.27.4"}, "=1.27.3"},
		{"", []string{"1.0.0"}, nil, ""},
		{"go1.26.2", []string{"1.26.2"}, []string{"1.26.1"}, ">=1.26.2"},
	}
	for _, tt := range tests {
		r, err := ParseRequest(tt.in)
		if err != nil {
			t.Fatalf("%q: %v", tt.in, err)
		}
		for _, v := range tt.satisfied {
			if !r.Satisfied(v) {
				t.Errorf("%q should accept %s", tt.in, v)
			}
		}
		for _, v := range tt.not {
			if r.Satisfied(v) {
				t.Errorf("%q should refuse %s", tt.in, v)
			}
		}
		if r.String() != tt.str {
			t.Errorf("%q: String %q, want %q", tt.in, r.String(), tt.str)
		}
	}
	for _, bad := range []string{"latest", "=x", ">=1.x"} {
		if _, err := ParseRequest(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestMemberRequest(t *testing.T) {
	tests := []struct {
		mod      gomod.File
		override string
		want     string
		level    string
	}{
		{gomod.File{Go: "1.25"}, "", ">=1.25", "1.25"},
		{gomod.File{Go: "1.25.0", Toolchain: "1.27.3"}, "", ">=1.27.3", "1.25.0"},
		{gomod.File{Go: "1.27.3", Toolchain: "1.26.0"}, "", ">=1.27.3", "1.27.3"},
		{gomod.File{Go: "1.25"}, "=1.27.3", "=1.27.3", "1.25"},
		{gomod.File{}, "", "", ""},
	}
	for _, tt := range tests {
		r, level, err := MemberRequest(&tt.mod, tt.override)
		if err != nil || r.String() != tt.want || level != tt.level {
			t.Errorf("%+v %q: %q %q %v, want %q %q", tt.mod, tt.override, r.String(), level, err, tt.want, tt.level)
		}
	}
}

func loadIndex(t *testing.T) StaticIndex {
	t.Helper()
	data, err := os.ReadFile("testdata/dl-index.json")
	if err != nil {
		t.Fatal(err)
	}
	rs, err := ParseReleases(data)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func TestDownloadFor(t *testing.T) {
	idx := loadIndex(t)
	tests := []struct {
		ver     string
		plat    protocol.Platform
		url     string
		digest  string
		archive string
	}{
		{"1.27.3", linuxAmd64, "https://go.dev/dl/go1.27.3.linux-amd64.tar.gz", "sha256:", "tar.gz"},
		{"go1.27.3", protocol.Platform{OS: "windows", Arch: "amd64"}, "https://go.dev/dl/go1.27.3.windows-amd64.zip", "sha256:", "zip"},
		{"1.25.0", protocol.Platform{OS: "darwin", Arch: "arm64"}, "https://go.dev/dl/go1.25.0.darwin-arm64.tar.gz", "sha256:", "tar.gz"},
	}
	for _, tt := range tests {
		d, ok := DownloadFor(idx, tt.ver, tt.plat)
		if !ok {
			t.Fatalf("%s %v: none", tt.ver, tt.plat)
		}
		if d.URL != tt.url || !strings.HasPrefix(d.Digest, tt.digest) || len(d.Digest) != len("sha256:")+64 || d.Archive != tt.archive || d.StripComponents != 1 || d.SizeBytes <= 0 {
			t.Errorf("%s: %+v", tt.ver, d)
		}
	}
	if _, ok := DownloadFor(idx, "1.27.3", protocol.Platform{OS: "plan9", Arch: "amd64"}); ok {
		t.Error("download for a platform the index lacks")
	}
}

func TestSelect(t *testing.T) {
	idx := loadIndex(t)
	inst := func(v string) protocol.Install {
		return protocol.Install{Home: "/sdk/go" + v, Toolchain: Token(v, linuxAmd64), Version: v}
	}
	installed := []protocol.Install{inst("1.26.2"), inst("1.27.3"), {Home: "/mac", Toolchain: Token("1.28.0", protocol.Platform{OS: "darwin", Arch: "arm64"}), Version: "1.28.0"}}
	tests := []struct {
		name     string
		p        protocol.SelectParams
		home     string
		token    string
		download string
		err      bool
	}{
		{"oldest install that satisfies", protocol.SelectParams{Request: ">=1.26", Installed: installed}, "/sdk/go1.26.2", Token("1.26.2", linuxAmd64), "", false},
		{"pin kept when installed", protocol.SelectParams{Request: ">=1.26", Pin: pinOf("1.27.3", false), Installed: installed}, "/sdk/go1.27.3", Token("1.27.3", linuxAmd64), "", false},
		{"other platforms ignored", protocol.SelectParams{Request: ">=1.28", Installed: installed}, "", Token("1.28.0", linuxAmd64), "", true},
		{"download newest patch of the minor", protocol.SelectParams{Request: ">=1.27.4", Installed: installed}, "", Token("1.27.4", linuxAmd64), "https://go.dev/dl/go1.27.4.linux-amd64.tar.gz", false},
		{"download exact", protocol.SelectParams{Request: "=1.25.0"}, "", Token("1.25.0", linuxAmd64), "https://go.dev/dl/go1.25.0.linux-amd64.tar.gz", false},
		{"download pin", protocol.SelectParams{Request: ">=1.25", Pin: pinOf("1.25.0", false)}, "", Token("1.25.0", linuxAmd64), "https://go.dev/dl/go1.25.0.linux-amd64.tar.gz", false},
		{"lang-only go line of a supported line takes the newest of its line", protocol.SelectParams{Request: ">=1.26"}, "", Token("1.26.2", linuxAmd64), "https://go.dev/dl/go1.26.2.linux-amd64.tar.gz", false},
		{"go line of an unsupported line takes the newest release", protocol.SelectParams{Request: ">=1.25"}, "", Token("1.27.4", linuxAmd64), "https://go.dev/dl/go1.27.4.linux-amd64.tar.gz", false},
		{"go line below the floor takes a current release, not its last patch", protocol.SelectParams{Request: ">=1.21"}, "", Token("1.27.4", linuxAmd64), "https://go.dev/dl/go1.27.4.linux-amd64.tar.gz", false},
		{"no request takes the newest release", protocol.SelectParams{Request: ""}, "", Token("1.27.4", linuxAmd64), "https://go.dev/dl/go1.27.4.linux-amd64.tar.gz", false},
		{"install below the floor passed over for a download", protocol.SelectParams{Request: ">=1.21", Installed: []protocol.Install{inst("1.23.12")}}, "", Token("1.27.4", linuxAmd64), "https://go.dev/dl/go1.27.4.linux-amd64.tar.gz", false},
		{"install at the floor satisfies a lower go line", protocol.SelectParams{Request: ">=1.21", Installed: []protocol.Install{inst("1.23.12"), inst("1.24.0")}}, "/sdk/go1.24.0", Token("1.24.0", linuxAmd64), "", false},
		{"soft pin below the floor dropped", protocol.SelectParams{Request: ">=1.21", Pin: pinOf("1.21.0", false)}, "", Token("1.27.4", linuxAmd64), "https://go.dev/dl/go1.27.4.linux-amd64.tar.gz", false},
		{"rc never chosen for a minimum", protocol.SelectParams{Request: ">=1.27rc1"}, "", Token("1.27.4", linuxAmd64), "https://go.dev/dl/go1.27.4.linux-amd64.tar.gz", false},
		{"offline with nothing installed", protocol.SelectParams{Request: ">=1.29", Offline: true, Installed: installed}, "", "", "", true},
		{"no such release", protocol.SelectParams{Request: "=1.99.0"}, "", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.p.Kind, tt.p.Platform = Kind, linuxAmd64
			res, err := Select(context.Background(), tt.p, idx)
			if tt.err {
				if err == nil {
					t.Fatalf("no error: %+v", res)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.Home != tt.home || res.Toolchain != tt.token {
				t.Errorf("got %+v", res)
			}
			if tt.download == "" && res.Download != nil || tt.download != "" && (res.Download == nil || res.Download.URL != tt.download) {
				t.Errorf("download %+v, want %s", res.Download, tt.download)
			}
		})
	}
}

// A request, pin or install below Floor is refused or passed over with a message that says what
// the harness needs and what to do, never left to fail on go build's "-json".
func TestSelectBelowFloor(t *testing.T) {
	idx := loadIndex(t)
	old := protocol.Install{Home: "/sdk/go1.23.12", Toolchain: Token("1.23.12", linuxAmd64), Version: "1.23.12"}
	tests := []struct {
		name string
		p    protocol.SelectParams
		want []string
	}{
		{"exact request", protocol.SelectParams{Request: "=1.23.4", Installed: []protocol.Install{old}}, []string{"Go 1.23.4 is asked for exactly", "needs Go 1.24 or newer", "go build -json"}},
		{"exact pin", protocol.SelectParams{Request: ">=1.23", Pin: pinOf("1.23.12", true), Installed: []protocol.Install{old}}, []string{"Go 1.23.12 is pinned exactly", "needs Go 1.24 or newer"}},
		{"offline with only an old install", protocol.SelectParams{Request: ">=1.21", Offline: true, Installed: []protocol.Install{old}}, []string{"offline", "passed over", "go 1.23.12 at /sdk/go1.23.12", "install Go 1.24 or newer"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.p.Kind, tt.p.Platform = Kind, linuxAmd64
			res, err := Select(context.Background(), tt.p, idx)
			if err == nil {
				t.Fatalf("no error: %+v", res)
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

func pinOf(ver string, exact bool) *protocol.ToolchainPin {
	return &protocol.ToolchainPin{Kind: Kind, Identity: Identity(ver, linuxAmd64), Version: ver, Exact: exact}
}

// An exact pin that still satisfies binds the identity, whatever else is installed; an exact
// request binds too; a soft pin or request does not.
func TestSelectExact(t *testing.T) {
	idx := loadIndex(t)
	inst := func(v string) protocol.Install {
		return protocol.Install{Home: "/sdk/go" + v, Toolchain: Token(v, linuxAmd64), Version: v}
	}
	installed := []protocol.Install{inst("1.26.2"), inst("1.27.3")}
	tests := []struct {
		name     string
		p        protocol.SelectParams
		token    string
		home     string
		download bool
		exact    bool
		err      bool
	}{
		{"exact pin installed", protocol.SelectParams{Request: ">=1.26", Pin: pinOf("1.27.3", true), Installed: installed}, Token("1.27.3", linuxAmd64), "/sdk/go1.27.3", false, true, false},
		{"exact pin downloads over an install", protocol.SelectParams{Request: ">=1.26", Pin: pinOf("1.27.4", true), Installed: installed}, Token("1.27.4", linuxAmd64), "", true, true, false},
		{"soft pin not installed yields to an install", protocol.SelectParams{Request: ">=1.26", Pin: pinOf("1.27.4", false), Installed: installed}, Token("1.26.2", linuxAmd64), "/sdk/go1.26.2", false, false, false},
		{"exact pin that no longer satisfies is dropped", protocol.SelectParams{Request: ">=1.27", Pin: pinOf("1.26.2", true), Installed: installed}, Token("1.27.3", linuxAmd64), "/sdk/go1.27.3", false, false, false},
		{"exact pin of another kind is ignored", protocol.SelectParams{Request: ">=1.26", Pin: &protocol.ToolchainPin{Kind: "jdk", Identity: "1.27.3-linux-amd64", Version: "1.27.3", Exact: true}, Installed: installed}, Token("1.26.2", linuxAmd64), "/sdk/go1.26.2", false, false, false},
		{"exact pin missing from the index", protocol.SelectParams{Request: ">=1.26", Pin: pinOf("1.27.99", true)}, "", "", false, false, true},
		{"exact request", protocol.SelectParams{Request: "=1.26.2", Installed: installed}, Token("1.26.2", linuxAmd64), "/sdk/go1.26.2", false, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.p.Kind, tt.p.Platform = Kind, linuxAmd64
			res, err := Select(context.Background(), tt.p, idx)
			if tt.err {
				if err == nil {
					t.Fatalf("no error: %+v", res)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.Toolchain != tt.token || res.Home != tt.home || (res.Download != nil) != tt.download || res.Exact != tt.exact {
				t.Errorf("got %+v (download %v)", res, res.Download)
			}
		})
	}
}

func TestInspectHome(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "go")
	mk := func(rel, body string) {
		p := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mk("VERSION", "go1.26.2\ntime 2026-04-01T00:00:00Z\n")
	mk("bin/go", "")
	if runtime.GOOS == "windows" {
		mk("bin/go.exe", "")
	}
	mk("pkg/tool/linux_arm64/compile", "")
	in, ok := InspectHome(home)
	if !ok || in.Toolchain != "toolchain:go:1.26.2-linux-arm64" || in.Version != "1.26.2" || in.Platform == nil || in.Platform.Arch != "arm64" {
		t.Fatalf("%+v %v", in, ok)
	}
	if _, ok := InspectHome(dir); ok {
		t.Error("a directory without VERSION is an install")
	}
	mk("VERSION", "devel go1.28-abcdef\n")
	if _, ok := InspectHome(home); ok {
		t.Error("a devel VERSION is an install")
	}
}

// goEnvValues is `go env` of keys, one value per line: a GOROOT may hold a space (a Windows test host's
// C:\Program Files\Go, which split on spaces failed TestFindInstallsRealGo, JK-JX8T4).
func goEnvValues(t *testing.T, goBin string, keys ...string) []string {
	t.Helper()
	out, err := exec.Command(goBin, append([]string{"env"}, keys...)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")), "\n")
	if len(f) != len(keys) {
		t.Fatalf("go env printed %q", out)
	}
	return f
}

// An install named through a link and by its own path is one install, by its real path (the hosted
// Windows runners' tool cache reaches each version through a junction).
func TestFindInstallsThroughALink(t *testing.T) {
	real := filepath.Join(osfile.RealPath(t.TempDir()), "go")
	exe := "go"
	if runtime.GOOS == "windows" {
		exe = "go.exe"
	}
	for f, text := range map[string]string{
		"VERSION":    "go1.27.3\n",
		"bin/" + exe: "",
		"pkg/tool/" + runtime.GOOS + "_" + runtime.GOARCH + "/x": "",
	} {
		p := filepath.Join(real, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "link")
	osfiletest.DirLink(t, real, link)
	t.Setenv("PATH", filepath.Join(real, "bin"))
	home := t.TempDir()
	var got []string
	for _, in := range FindInstalls(func(k string) string {
		return map[string]string{"HOME": home, "GOROOT": link}[k]
	}) {
		if osfile.RealPath(in.Home) == real {
			got = append(got, in.Home)
		}
	}
	if len(got) != 1 || got[0] != real {
		t.Errorf("found %q, want %q once", got, real)
	}
}

// The real toolchain on this machine is found and identified like `go env` says.
func TestFindInstallsRealGo(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	f := goEnvValues(t, goBin, "GOROOT", "GOVERSION", "GOHOSTOS", "GOHOSTARCH")
	installs := FindInstalls(func(k string) string {
		if k == "HOME" {
			return t.TempDir() // never scan the real home's ~/sdk in a test
		}
		return os.Getenv(k)
	})
	want := Token(f[1], protocol.Platform{OS: f[2], Arch: f[3]})
	for _, in := range installs {
		if in.Toolchain == want {
			return
		}
	}
	t.Errorf("%s (GOROOT %s) not among %+v", want, f[0], installs)
}

func TestDiscoverRules(t *testing.T) {
	for _, os_ := range []string{"linux", "darwin", "windows"} {
		r := DiscoverRules(protocol.Platform{OS: os_, Arch: "amd64"})
		if len(r.Globs) < 3 || r.EnvVars[0] != "GOROOT" || r.OnPath[0] != "go" {
			t.Errorf("%s: %+v", os_, r)
		}
		for _, g := range r.Globs {
			if strings.HasPrefix(g, "~") && !strings.HasPrefix(g, "~/") {
				t.Errorf("%s: %q: a home-relative pattern is spelled ~/", os_, g)
			}
		}
	}
}

// The pack declares the go kind completely: the declaration validates as toolchain data on every
// platform, and the one pack/describe carries is it.
func TestKindDecl(t *testing.T) {
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, plat := range []protocol.Platform{linuxAmd64, {OS: "darwin", Arch: "arm64"}, {OS: "windows", Arch: "amd64"}} {
		t.Run(plat.OS, func(t *testing.T) {
			decl := KindDecl(plat)
			if err := v.Validate("pack-describe.schema.json#/$defs/ToolchainKindDecl", decl); err != nil {
				t.Fatalf("schema: %v", err)
			}
			d, err := toolchain.FromProtocol(decl)
			if err != nil {
				t.Fatal(err)
			}
			if got := d.IdentityOf("", "1.27.3", plat); got != Identity("1.27.3", plat) {
				t.Errorf("identity %q, want %q", got, Identity("1.27.3", plat))
			}
			if !slices.Equal(d.Discover.Dirs, DiscoverRules(plat).Globs) {
				t.Errorf("dirs %v", d.Discover.Dirs)
			}
		})
	}
	desc := New(Options{}).Descriptor()
	if len(desc.Toolchains) != 1 {
		t.Fatalf("toolchains %+v", desc.Toolchains)
	}
	if _, err := toolchain.FromProtocol(desc.Toolchains[0]); err != nil {
		t.Fatal(err)
	}
	if err := v.Validate("pack-describe.schema.json#/$defs/Descriptor", desc); err != nil {
		t.Fatal(err)
	}
}

// Go's level rule: a go line is a minimum at the precision written, so a soft "1.26" is served by
// any 1.26.x and newer lines, "1.26.2" by 1.26.2 and newer, never by an older one.
func TestKindDeclLevel(t *testing.T) {
	d, err := toolchain.FromProtocol(KindDecl(linuxAmd64))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		req, have string
		want      bool
	}{
		{"1.26", "1.26.0", true},
		{"1.26", "1.26.2", true},
		{"1.26", "1.27.3", true},
		{"1.26", "1.25.9", false},
		{"1.26.2", "1.26.1", false},
		{"1.26.2", "1.26.3", true},
		{"1.26.2", "1.27.0", true},
		{"=1.26.2", "1.26.3", false},
		{"=1.26.2", "1.26.2", true},
	}
	for _, tt := range tests {
		r, err := toolchain.ParseRequirement(tt.req, d.Channels)
		if err != nil {
			t.Fatal(err)
		}
		ver, err := toolchain.ParseVersion(tt.have)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Satisfied(toolchain.Candidate{Version: ver}, false, d.Level, false); got != tt.want {
			t.Errorf("%s by %s: %v, want %v", tt.req, tt.have, got, tt.want)
		}
	}
}

// The toolchain service, given nothing but the pack's declaration, finds and identifies the real
// Go install on this machine as `go env` describes it.
func TestKindDeclFindsRealGo(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	f := goEnvValues(t, goBin, "GOROOT", "GOVERSION", "GOHOSTOS", "GOHOSTARCH")
	goroot, host := f[0], protocol.Platform{OS: f[2], Arch: f[3]}
	ver := strings.TrimPrefix(f[1], "go")
	if _, err := toolchain.ParseVersion(ver); err != nil {
		t.Skipf("GOVERSION %s is not a release", f[1])
	}
	d, err := toolchain.FromProtocol(KindDecl(host))
	if err != nil {
		t.Fatal(err)
	}
	fakeHome := t.TempDir() // never scan the real home's ~/sdk in a test
	svc, err := toolchain.New(toolchain.Config{
		Root: t.TempDir(), Platform: host, HomeDir: fakeHome,
		Getenv: func(k string) string {
			switch k {
			case "PATH":
				return filepath.Dir(goBin)
			case "GOROOT":
				return goroot
			}
			return ""
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Register(d); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	found, err := svc.Discover(ctx, Kind)
	if err != nil {
		t.Fatal(err)
	}
	want := Identity(ver, host)
	realRoot, _ := filepath.EvalSymlinks(goroot)
	var hit *toolchain.Installed
	for i, in := range found {
		if r, _ := filepath.EvalSymlinks(in.Home); r == realRoot && in.Identity == want {
			hit = &found[i]
		}
	}
	if hit == nil {
		t.Fatalf("%s at %s not among %+v", want, goroot, found)
	}
	if hit.Token() != Token(ver, host) {
		t.Errorf("token %s, want %s", hit.Token(), Token(ver, host))
	}
	inst, err := svc.Inspect(ctx, Kind, goroot)
	if err != nil || inst.Identity != want {
		t.Fatalf("inspect: %+v %v", inst, err)
	}
	env := svc.Activation(inst)
	if env.Set["GOROOT"] != goroot || len(env.PathPrepend) != 1 || env.PathPrepend[0] != filepath.Join(goroot, "bin") {
		t.Errorf("activation %+v", env)
	}
	if _, err := svc.Inspect(ctx, Kind, t.TempDir()); err == nil {
		t.Error("an empty directory inspected as a Go install")
	}
}
