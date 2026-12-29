package action

import (
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cas"
)

var jdk25 = Toolchain{Kind: "jdk", Identity: "eclipse-adoptium/25.0.4.1+1-LTS/0123456789abcdef"}

func mustBuild(t testing.TB, b *KeyBuilder) Spec {
	t.Helper()
	s, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestToolchainParseAndFormat(t *testing.T) {
	tests := []struct {
		in      string
		want    Toolchain
		wantErr bool
	}{
		{in: "toolchain:jdk:eclipse-adoptium/25.0.4.1+1-LTS/0123", want: Toolchain{"jdk", "eclipse-adoptium/25.0.4.1+1-LTS/0123"}},
		{in: "toolchain:go:go1.27.3", want: Toolchain{"go", "go1.27.3"}},
		{in: "toolchain:node:22.1.0:with-colon", want: Toolchain{"node", "22.1.0:with-colon"}},
		{in: "toolchain:jdk:", wantErr: true},
		{in: "toolchain:JDK:x", wantErr: true},
		{in: "toolchain::x", wantErr: true},
		{in: "jdk:x", wantErr: true},
		{in: "toolchain:jdk:has space", wantErr: true},
		{in: "toolchain:jdk", wantErr: true},
	}
	for _, tt := range tests {
		got, err := ParseToolchain(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("ParseToolchain(%q) err = %v", tt.in, err)
			continue
		}
		if !tt.wantErr && (got != tt.want || got.String() != tt.in) {
			t.Errorf("ParseToolchain(%q) = %+v (%s)", tt.in, got, got)
		}
	}
}

func TestPlatform(t *testing.T) {
	tests := []struct{ goos, goarch, want string }{
		{"linux", "amd64", "linux-x86_64"},
		{"darwin", "arm64", "macos-aarch64"},
		{"windows", "amd64", "windows-x86_64"},
		{"linux", "riscv64", "linux-riscv64"},
	}
	for _, tt := range tests {
		if got := Platform(tt.goos, tt.goarch); got != tt.want {
			t.Errorf("Platform(%s, %s) = %s, want %s", tt.goos, tt.goarch, got, tt.want)
		}
	}
}

func baseKey() *KeyBuilder {
	return NewKey("package:jar").Task("package-jar@0123456789ab").Producer("jk/1+abc")
}

func TestKeyIsDeterministicAndOrderFreeForSets(t *testing.T) {
	a := mustBuild(t, baseKey().
		Toolchain(jdk25).Toolchain(Toolchain{"kotlin", "2.3.0"}).
		Input("source", "src/A.java", cas.Sum([]byte("a"))).
		Input("source", "src/B.java", cas.Sum([]byte("b"))).
		Value("release", "25").Value("encoding", "UTF-8").
		Env("CI", "true").EnvUnset("HOME_OVERRIDE"))
	b := mustBuild(t, baseKey().
		EnvUnset("HOME_OVERRIDE").Env("CI", "true").
		Value("encoding", "UTF-8").Value("release", "25").
		Input("source", "src/B.java", cas.Sum([]byte("b"))).
		Input("source", "src/A.java", cas.Sum([]byte("a"))).
		Toolchain(Toolchain{"kotlin", "2.3.0"}).Toolchain(jdk25))
	if a.Key != b.Key {
		t.Fatal("the order sets were added in moved the key")
	}
	if strings.Join(a.Material, "\n") != strings.Join(b.Material, "\n") {
		t.Fatal("material differs")
	}
}

// TestKeyGolden pins the key derivation: a change here changes every key in every cache.
func TestKeyGolden(t *testing.T) {
	s := mustBuild(t, baseKey().Toolchain(jdk25).Input("source", "a.txt", cas.Sum([]byte("a"))).Args("-x"))
	want := strings.Join([]string{
		"jk-action-key 1 record " + strconv.Itoa(Format),
		"task=package-jar@0123456789ab",
		"kind=package%3Ajar",
		"producer=jk/1+abc",
		"toolchain=toolchain%3Ajdk%3Aeclipse-adoptium/25.0.4.1+1-LTS/0123456789abcdef",
		"in=source:a.txt=ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb",
		"arg[0]=-x",
	}, "\n")
	if got := strings.Join(s.Material, "\n"); got != want {
		t.Fatalf("material:\n%s\nwant:\n%s", got, want)
	}
	const wantKey = "9ef6a32bcf31682c51204635f040149c9608d01eb8a89a1360eaf616ebe64e9e"
	if s.Key.String() != wantKey {
		t.Fatalf("golden key moved: %s", s.Key)
	}
}

func TestEachIngredientMovesTheKey(t *testing.T) {
	base := func() *KeyBuilder {
		return baseKey().Toolchain(jdk25).Input("source", "a", cas.Sum([]byte("a"))).
			Value("release", "25").List("path", "x", "y").Args("-a", "-b").Env("MODE", "dev")
	}
	ref := mustBuild(t, base()).Key
	tests := []struct {
		name string
		b    *KeyBuilder
	}{
		{"task", NewKey("package:jar").Task("package-jar@ffffffffffff").Producer("jk/1+abc").Toolchain(jdk25).Input("source", "a", cas.Sum([]byte("a"))).Value("release", "25").List("path", "x", "y").Args("-a", "-b").Env("MODE", "dev")},
		{"kind", NewKey("package:fat-jar").Task("package-jar@0123456789ab").Producer("jk/1+abc").Toolchain(jdk25).Input("source", "a", cas.Sum([]byte("a"))).Value("release", "25").List("path", "x", "y").Args("-a", "-b").Env("MODE", "dev")},
		{"changed packaging code is another producer", NewKey("package:jar").Task("package-jar@0123456789ab").Producer("jk/1+def").Toolchain(jdk25).Input("source", "a", cas.Sum([]byte("a"))).Value("release", "25").List("path", "x", "y").Args("-a", "-b").Env("MODE", "dev")},
		{"an extra toolchain", base().Toolchain(Toolchain{"kotlin", "2.3.0"})},
		{"a declared target", base().Target("linux-x86_64")},
		{"editing a source", NewKey("package:jar").Task("package-jar@0123456789ab").Producer("jk/1+abc").Toolchain(jdk25).Input("source", "a", cas.Sum([]byte("a2"))).Value("release", "25").List("path", "x", "y").Args("-a", "-b").Env("MODE", "dev")},
		{"the same digest under another role", NewKey("package:jar").Task("package-jar@0123456789ab").Producer("jk/1+abc").Toolchain(jdk25).Input("interface", "a", cas.Sum([]byte("a"))).Value("release", "25").List("path", "x", "y").Args("-a", "-b").Env("MODE", "dev")},
		{"list order", NewKey("package:jar").Task("package-jar@0123456789ab").Producer("jk/1+abc").Toolchain(jdk25).Input("source", "a", cas.Sum([]byte("a"))).Value("release", "25").List("path", "y", "x").Args("-a", "-b").Env("MODE", "dev")},
		{"argument order", NewKey("package:jar").Task("package-jar@0123456789ab").Producer("jk/1+abc").Toolchain(jdk25).Input("source", "a", cas.Sum([]byte("a"))).Value("release", "25").List("path", "x", "y").Args("-b", "-a").Env("MODE", "dev")},
		{"an environment value read", NewKey("package:jar").Task("package-jar@0123456789ab").Producer("jk/1+abc").Toolchain(jdk25).Input("source", "a", cas.Sum([]byte("a"))).Value("release", "25").List("path", "x", "y").Args("-a", "-b").Env("MODE", "prod")},
		{"a variable unset rather than set", NewKey("package:jar").Task("package-jar@0123456789ab").Producer("jk/1+abc").Toolchain(jdk25).Input("source", "a", cas.Sum([]byte("a"))).Value("release", "25").List("path", "x", "y").Args("-a", "-b").EnvUnset("MODE")},
	}
	for _, tt := range tests {
		if got := mustBuild(t, tt.b).Key; got == ref {
			t.Errorf("%s did not move the key", tt.name)
		}
	}
}

func TestAnActionWithNoTargetKeysAlikeOnEveryPlatform(t *testing.T) {
	a := mustBuild(t, baseKey())
	if strings.Contains(strings.Join(a.Material, "\n"), "target=") || strings.Contains(strings.Join(a.Material, "\n"), HostPlatform()) {
		t.Fatal("a target-free key names a platform")
	}
	x := mustBuild(t, baseKey().Target("linux-x86_64"))
	y := mustBuild(t, baseKey().Target("macos-aarch64"))
	if x.Key == y.Key || x.Key == a.Key {
		t.Fatal("a declared target is not a key dimension")
	}
	if x.Target != "linux-x86_64" {
		t.Fatalf("spec target %q", x.Target)
	}
}

func TestEscapingKeepsDistinctTokenListsApart(t *testing.T) {
	pairs := [][2]*KeyBuilder{
		{baseKey().Value("a=b", "c"), baseKey().Value("a", "b=c")},
		{baseKey().Args("a\nvalue=x"), baseKey().Args("a").Value("x", "")},
		{baseKey().Input("a:b", "c", cas.Digest{}), baseKey().Input("a", "b:c", cas.Digest{})},
		{baseKey().List("l", "a", "b"), baseKey().List("l", "a,b")},
		{baseKey().List("l"), baseKey()},
	}
	for i, p := range pairs {
		if mustBuild(t, p[0]).Key == mustBuild(t, p[1]).Key {
			t.Errorf("pair %d collides", i)
		}
	}
}

func TestEnvValuesNeverReachMaterialOrSpec(t *testing.T) {
	s := mustBuild(t, baseKey().Env("TOKEN", "hunter2"))
	if strings.Contains(strings.Join(s.Material, "\n"), "hunter2") {
		t.Fatal("material holds the value")
	}
	if v := s.Env["TOKEN"]; v == "hunter2" || !cas.IsDigest(v) {
		t.Fatalf("spec env = %q", v)
	}
	sealed := mustBuild(t, baseKey().SealEnv(func(n, v string) string { return "hmac-" + n }).Env("TOKEN", "hunter2"))
	if sealed.Env["TOKEN"] != "hmac-TOKEN" || sealed.Key == s.Key {
		t.Fatalf("sealer not used: %v", sealed.Env)
	}
}

func TestBuilderRefusesMalformedAndDuplicateTokens(t *testing.T) {
	tests := []struct {
		name string
		b    *KeyBuilder
	}{
		{"kind with a space", NewKey("bad kind")},
		{"task with a line break", NewKey("k:x").Task("a\nb")},
		{"empty producer", NewKey("k:x").Producer("")},
		{"bad toolchain", NewKey("k:x").Producer("p").Toolchain(Toolchain{"JDK", "x"})},
		{"toolchain twice", NewKey("k:x").Producer("p").Toolchain(jdk25).Toolchain(jdk25)},
		{"input twice", NewKey("k:x").Producer("p").Input("source", "a", cas.Digest{}).Input("source", "a", cas.Digest{})},
		{"reserved role", NewKey("k:x").Producer("p").Input("value", "a", cas.Digest{})},
		{"value twice", NewKey("k:x").Producer("p").Value("a", "1").Value("a", "2")},
		{"list twice", NewKey("k:x").Producer("p").List("a").List("a")},
		{"env twice", NewKey("k:x").Producer("p").Env("A", "1").EnvUnset("A")},
		{"env name with =", NewKey("k:x").Producer("p").Env("A=B", "1")},
		{"env name with a line break", NewKey("k:x").Producer("p").Env("A\nB", "1")},
		{"empty env name", NewKey("k:x").Producer("p").EnvUnset("")},
	}
	for _, tt := range tests {
		if _, err := tt.b.Build(); err == nil {
			t.Errorf("%s: no error", tt.name)
		}
	}
}

func TestSpecInputsSpellEveryKeyedToken(t *testing.T) {
	s := mustBuild(t, baseKey().Input("source", "src/A.java", cas.Sum([]byte("a"))).
		Value("release", "25").List("path", "x").Args("-g"))
	want := map[string]string{
		"source:src/A.java": cas.Sum([]byte("a")).String(),
		"value:release":     "25",
		"list:path:0000":    "x",
		"arg:0000":          "-g",
	}
	for k, v := range want {
		if s.Inputs[k] != v {
			t.Errorf("Inputs[%q] = %q, want %q", k, s.Inputs[k], v)
		}
	}
	if s.Wall >= 0 {
		t.Errorf("a built spec's wall is %d, want unknown", s.Wall)
	}
}
