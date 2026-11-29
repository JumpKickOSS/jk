package toolchain

import (
	"testing"
)

func TestParseVersion(t *testing.T) {
	cases := []struct {
		in         string
		nums       []uint64
		pre, build string
		err        bool
	}{
		{in: "25", nums: []uint64{25}},
		{in: "25.0.4.1", nums: []uint64{25, 0, 4, 1}},
		{in: "25.0.4+7", nums: []uint64{25, 0, 4}, build: "7"},
		{in: "25.0.4+7-LTS", nums: []uint64{25, 0, 4}, build: "7-LTS"},
		{in: "21.0.5-ea+3", nums: []uint64{21, 0, 5}, pre: "ea", build: "3"},
		{in: "1.27.3", nums: []uint64{1, 27, 3}},
		{in: "1.22rc1", nums: []uint64{1, 22}, pre: "rc1"},
		{in: "v24.21.0", nums: []uint64{24, 21, 0}},
		{in: "25.0.4-LTS", nums: []uint64{25, 0, 4}},
		{in: "3.0.0-beta.2", nums: []uint64{3, 0, 0}, pre: "beta.2"},
		{in: "2.0.0-M3", nums: []uint64{2, 0, 0}, pre: "m3"},
		{in: "lts", err: true},
		{in: "", err: true},
		{in: "1.2 3", err: true},
	}
	for _, c := range cases {
		v, err := ParseVersion(c.in)
		if (err != nil) != c.err {
			t.Errorf("%q: err %v", c.in, err)
			continue
		}
		if c.err {
			continue
		}
		if len(v.nums) != len(c.nums) {
			t.Errorf("%q: nums %v want %v", c.in, v.nums, c.nums)
			continue
		}
		for i := range c.nums {
			if v.nums[i] != c.nums[i] {
				t.Errorf("%q: nums %v want %v", c.in, v.nums, c.nums)
			}
		}
		if v.pre != c.pre || v.build != c.build {
			t.Errorf("%q: pre %q build %q, want %q %q", c.in, v.pre, v.build, c.pre, c.build)
		}
		if v.String() != c.in {
			t.Errorf("%q: String %q", c.in, v.String())
		}
	}
}

func TestVersionCompare(t *testing.T) {
	ordered := []string{"1.22rc1", "1.22", "1.22.1", "1.27.3", "21.0.5-ea", "21.0.5", "21.0.9", "21.0.10", "25", "25.0.4", "25.0.4+7", "25.0.4+11", "25.0.4.1"}
	for i := range ordered {
		for j := range ordered {
			a, b := MustVersion(ordered[i]), MustVersion(ordered[j])
			got := a.Compare(b)
			want := 0
			switch {
			case i < j:
				want = -1
			case i > j:
				want = 1
			}
			if got != want {
				t.Errorf("Compare(%s, %s) = %d, want %d", a, b, got, want)
			}
		}
	}
	if MustVersion("25").Compare(MustVersion("25.0.0")) != 0 {
		t.Error("25 != 25.0.0")
	}
	if !MustVersion("25.0.4.1").HasPrefix(MustVersion("25.0")) || MustVersion("250.1").HasPrefix(MustVersion("25")) {
		t.Error("HasPrefix")
	}
	if l := MustVersion("1.27.3").Level(2); l.String() != "1.27" {
		t.Errorf("Level = %s", l)
	}
}

func TestParseRequirement(t *testing.T) {
	ch := []string{"lts"}
	cases := []struct {
		in      string
		vendor  string
		channel string
		line    string
		exact   bool
		groups  int
		err     bool
	}{
		{in: ""},
		{in: "25", line: "25"},
		{in: "temurin-25", vendor: "temurin", line: "25"},
		{in: "Temurin-25.0.4.1", vendor: "temurin", line: "25.0.4.1"},
		{in: "=temurin-25.0.4", vendor: "temurin", line: "25.0.4", exact: true},
		{in: "=25.2.4-graalce", vendor: "graalce", line: "25.2.4", exact: true},
		{in: "graalvm-ce-25", vendor: "graalvm-ce", line: "25"},
		{in: "21.0.5-ea", line: "21.0.5-ea"},
		{in: "corretto", vendor: "corretto"},
		{in: "lts", channel: "lts"},
		{in: "latest", channel: "latest"},
		{in: "temurin-lts", vendor: "temurin", channel: "lts"},
		{in: "1.27.3", line: "1.27.3"},
		{in: ">=22 <25", groups: 1},
		{in: ">= 22, < 25", groups: 1},
		{in: ">=1.24 || 1.22", groups: 2},
		{in: "temurin >=25.0.5", vendor: "temurin", groups: 1},
		{in: "==25.0.4", groups: 1},
		{in: "=", err: true},
		{in: ">=x", err: true},
		{in: "temurin-25-extra", err: true},
		{in: ">=22 ||", err: true},
	}
	for _, c := range cases {
		r, err := ParseRequirement(c.in, ch)
		if (err != nil) != c.err {
			t.Errorf("%q: err %v", c.in, err)
			continue
		}
		if c.err {
			continue
		}
		if r.Vendor != c.vendor || r.Channel != c.channel || r.Exact != c.exact || r.Line().String() != c.line {
			t.Errorf("%q: got vendor %q channel %q line %q exact %v", c.in, r.Vendor, r.Channel, r.Line(), r.Exact)
		}
		if c.groups > 0 && len(r.Any) != c.groups {
			t.Errorf("%q: %d groups, want %d", c.in, len(r.Any), c.groups)
		}
	}
}

func TestRequirementSatisfied(t *testing.T) {
	floor1 := LevelRule{Components: 1, Compat: CompatFloor}
	same1 := LevelRule{Components: 1, Compat: CompatSame}
	floor2 := LevelRule{Components: 2}
	cand := func(v, vendor string) Candidate { return Candidate{Version: MustVersion(v), Vendor: vendor} }
	cases := []struct {
		req   string
		c     Candidate
		exact bool
		rule  LevelRule
		pre   bool
		want  bool
	}{
		// Soft: a line binds only its level; the vendor only ranks.
		{req: "25", c: cand("25.0.4", "temurin"), rule: floor1, want: true},
		{req: "25", c: cand("26.0.1", "corretto"), rule: floor1, want: true},
		{req: "25", c: cand("21.0.9", "temurin"), rule: floor1, want: false},
		{req: "25", c: cand("26.0.1", "temurin"), rule: same1, want: false},
		{req: "temurin-25.0.4.1", c: cand("25.0.2", "corretto"), rule: floor1, want: true},
		{req: "temurin-25.0.4.1", c: cand("24.0.2", "temurin"), rule: floor1, want: false},
		{req: "1.27", c: cand("1.28.0", ""), rule: floor2, want: true},
		{req: "1.27", c: cand("1.26.9", ""), rule: floor2, want: false},
		{req: "1.27.3", c: cand("1.27.0", ""), rule: floor2, want: true}, // level 1.27
		// Exact: vendor and line as written.
		{req: "temurin-25.0.4.1", c: cand("25.0.2", "corretto"), exact: true, rule: floor1, want: false},
		{req: "temurin-25.0.4.1", c: cand("25.0.4.1", "temurin"), exact: true, rule: floor1, want: true},
		{req: "temurin-25.0.4.1", c: cand("25.0.4.1+9", "temurin"), exact: true, rule: floor1, want: true},
		{req: "=temurin-25", c: cand("26", "temurin"), rule: floor1, want: false},
		{req: "=temurin-25", c: cand("25.0.1", "temurin"), rule: floor1, want: true},
		// Comparators always bind.
		{req: ">=25.0.5", c: cand("25.0.4", "x"), rule: floor1, want: false},
		{req: ">=25.0.5", c: cand("25.0.5", "x"), rule: floor1, want: true},
		{req: ">=22 <25", c: cand("24.0.2", ""), rule: floor1, want: true},
		{req: ">=22 <25", c: cand("25", ""), rule: floor1, want: false},
		{req: ">=1.24 || 1.22", c: cand("1.22.5", ""), rule: LevelRule{Components: 2, Compat: CompatSame}, want: true},
		{req: ">=1.24 || 1.22", c: cand("1.23.1", ""), rule: LevelRule{Components: 2, Compat: CompatSame}, want: false},
		{req: "==25.0.4", c: cand("25.0.4", ""), rule: floor1, want: true},
		{req: "==25.0.4", c: cand("25.0.5", ""), rule: floor1, want: false},
		// Pre-releases only when named or allowed.
		{req: "25", c: cand("25.0.1-ea", ""), rule: floor1, want: false},
		{req: "25", c: cand("25.0.1-ea", ""), rule: floor1, pre: true, want: true},
		{req: "25-ea", c: cand("25-ea", ""), rule: floor1, want: true},
		// Empty requests take anything stable.
		{req: "", c: cand("8", ""), rule: floor1, want: true},
		{req: "temurin", c: cand("8", "zulu"), rule: floor1, want: true},
		{req: "temurin", c: cand("8", "zulu"), exact: true, rule: floor1, want: false},
	}
	for _, c := range cases {
		r := MustRequirement(c.req)
		if got := r.Satisfied(c.c, c.exact, c.rule, c.pre); got != c.want {
			t.Errorf("%q exact=%v vs %s %s: %v, want %v", c.req, c.exact, c.c.Vendor, c.c.Version, got, c.want)
		}
	}
	// An unresolved channel matches installs that carry it.
	r := MustRequirement("lts", "lts")
	if !r.Satisfied(Candidate{Version: MustVersion("24.1.0"), Channels: []string{"lts"}}, false, floor1, false) ||
		r.Satisfied(Candidate{Version: MustVersion("25.1.0")}, false, floor1, false) {
		t.Error("channel matching")
	}
}

func TestTokens(t *testing.T) {
	if got := Token("jdk", "temurin-25.0.4.1"); got != "toolchain:jdk:temurin-25.0.4.1" {
		t.Fatal(got)
	}
	k, id, err := ParseToken("toolchain:go:1.27.3")
	if err != nil || k != "go" || id != "1.27.3" {
		t.Fatal(k, id, err)
	}
	for _, bad := range []string{"jdk:x", "toolchain:JDK:x", "toolchain:jdk:", "toolchain:jdk:../x", "toolchain:jdk:a/b"} {
		if _, _, err := ParseToken(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	for _, bad := range []string{"", ".", "..", ".hidden", "a b", `a\b`, "a:b", "CON", "nul.txt", "a\x01"} {
		if ValidIdentity(bad) == nil {
			t.Errorf("identity %q accepted", bad)
		}
	}
	for _, good := range []string{"temurin-25.0.4.1", "1.27.3", "sha256-abcd", "graalvm-ce-25+36"} {
		if err := ValidIdentity(good); err != nil {
			t.Errorf("identity %q: %v", good, err)
		}
	}
}

func TestPlatform(t *testing.T) {
	if k := PlatformKey(Platform{OS: "linux", Arch: "arm64", Libc: "musl"}); k != "linux-arm64-musl" {
		t.Error(k)
	}
	if !PlatformMatches(Platform{OS: "linux", Arch: "amd64"}, linuxAMD) {
		t.Error("libc-less build should run on gnu")
	}
	if PlatformMatches(Platform{OS: "linux", Arch: "amd64", Libc: "musl"}, linuxAMD) {
		t.Error("musl build on gnu")
	}
	if PlatformMatches(Platform{OS: "darwin", Arch: "amd64"}, linuxAMD) {
		t.Error("os")
	}
	d := t.TempDir()
	if linuxLibc(d) != "gnu" {
		t.Error("empty lib dir")
	}
	writeFile(t, d+"/ld-musl-x86_64.so.1", "")
	if linuxLibc(d) != "musl" {
		t.Error("musl loader")
	}
}
