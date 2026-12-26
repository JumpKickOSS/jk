package args

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func cmd(opts []Opt, params ...Param) *Command {
	return &Command{Name: "demo", Help: "demo", Options: opts, Params: params}
}

func mustParse(t *testing.T, c *Command, args ...string) *Invocation {
	t.Helper()
	in, err := Parse(c, args)
	if err != nil {
		t.Fatalf("parse %q: %v", args, err)
	}
	return in
}

func parseErr(t *testing.T, c *Command, args ...string) *ParseError {
	t.Helper()
	_, err := Parse(c, args)
	var pe *ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("parse %q: want ParseError, got %v", args, err)
	}
	return pe
}

func value(in *Invocation, name string) string {
	v, _ := in.Value(name)
	return v
}

func TestResolve(t *testing.T) {
	named := func(names ...string) map[string]string {
		m := map[string]string{}
		for _, n := range names {
			m[n] = n
		}
		return m
	}
	jdk := &Command{Name: "jdk"}
	cases := []struct {
		name       string
		token      string
		table      map[string]string
		kind       MatchKind
		value      string
		candidates []string
	}{
		{"exact wins", "init", named("init", "install"), Exact, "init", []string{"init"}},
		{"unique prefix", "b", named("build", "test", "clean"), UniquePrefix, "build", []string{"build"}},
		{"ambiguous lists sorted", "ex", named("explain", "export", "build"), Ambiguous, "", []string{"explain", "export"}},
		{"none", "zzz", named("build", "test"), None, "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Resolve(tc.token, tc.table)
			if r.Kind != tc.kind || r.Value != tc.value || !reflect.DeepEqual(r.Candidates, tc.candidates) {
				t.Fatalf("got %+v", r)
			}
		})
	}
	t.Run("aliases of one target are not ambiguous", func(t *testing.T) {
		r := Resolve("j", map[string]*Command{"jdk": jdk, "jdks": jdk})
		if r.Kind != UniquePrefix || r.Value != jdk {
			t.Fatalf("got %+v", r)
		}
	})
}

func TestParseOptions(t *testing.T) {
	qv := cmd([]Opt{Flag("quiet", "-q", "--quiet"), Flag("verbose", "-v", "--verbose")})
	profile := cmd([]Opt{Value("<name>", "profile", "--profile")})
	workers := cmd([]Opt{Value("<N>", "workers", "-w", "--workers")})
	exec := cmd([]Opt{Flag("executable", "--executable").Negate()})
	redo := cmd([]Opt{Flag("Redo work", "-r", "--redo")})
	flat := cmd([]Opt{Flag("flatten", "--flatten"), Flag("stack", "--stack")})
	flatExact := cmd([]Opt{Flag("flat", "--flat"), Flag("flatten", "--flatten")})
	scopes := cmd([]Opt{Value("<scopes>", "scopes", "--scopes")})
	skip := cmd([]Opt{Flag("Skip tests", "-S", "--skip-tests"), Value("<n>", "count", "--count")})

	type check func(*Invocation) bool
	flag := func(name string, want bool) check {
		return func(in *Invocation) bool { return in.IsSet(name) == want }
	}
	state := func(name string, want, given bool) check {
		return func(in *Invocation) bool { s, g := in.Flag(name); return s == want && g == given }
	}
	val := func(name, want string) check {
		return func(in *Invocation) bool { return value(in, name) == want }
	}
	cases := []struct {
		name string
		c    *Command
		args []string
		ok   check
	}{
		{"long value with space", profile, []string{"--profile", "ci"}, val("profile", "ci")},
		{"long value with equals", profile, []string{"--profile=ci"}, val("profile", "ci")},
		{"long flag", qv, []string{"--quiet"}, flag("quiet", true)},
		{"short flag", qv, []string{"-q"}, flag("quiet", true)},
		{"bundled shorts q", qv, []string{"-qv"}, flag("quiet", true)},
		{"bundled shorts v", qv, []string{"-qv"}, flag("verbose", true)},
		{"absent flag", qv, nil, flag("quiet", false)},
		{"long name", redo, []string{"--redo"}, flag("redo", true)},
		{"short name", redo, []string{"-r"}, flag("redo", true)},
		{"long prefix", redo, []string{"--red"}, flag("redo", true)},
		{"short value separate", workers, []string{"-w", "4"}, val("workers", "4")},
		{"short value attached", workers, []string{"-w4"}, val("workers", "4")},
		{"long value equals", workers, []string{"--workers=8"}, val("workers", "8")},
		{"negatable on", exec, []string{"--executable"}, state("executable", true, true)},
		{"negatable off", exec, []string{"--no-executable"}, state("executable", false, true)},
		{"negatable absent", exec, nil, state("executable", false, false)},
		{"negatable unique prefix", exec, []string{"--no-exec"}, state("executable", false, true)},
		{"no-flag=false keeps it on", exec, []string{"--no-executable=false"}, state("executable", true, true)},
		{"last wins", profile, []string{"--profile", "a", "--profile", "b"}, val("profile", "b")},
		{"long prefix", flat, []string{"--flat"}, flag("flatten", true)},
		{"shorter long prefix", flat, []string{"--fl"}, flag("flatten", true)},
		{"value prefix takes value", scopes, []string{"--scope", "test,runtime"}, val("scopes", "test,runtime")},
		{"value prefix inline", scopes, []string{"--sc=all"}, val("scopes", "all")},
		{"exact beats prefix", flatExact, []string{"--flat"}, func(in *Invocation) bool { return in.IsSet("flat") && !in.IsSet("flatten") }},
		{"flag=false", skip, []string{"--skip-tests=false"}, flag("skip-tests", false)},
		{"flag alone", skip, []string{"--skip-tests"}, flag("skip-tests", true)},
		{"flag=true", skip, []string{"--skip-tests=true"}, flag("skip-tests", true)},
		{"short flag S", skip, []string{"-S"}, flag("skip-tests", true)},
		{"abbreviated flag honours value", skip, []string{"--skip=false"}, flag("skip-tests", false)},
		{"inline on a value option", skip, []string{"--count=false"}, val("count", "false")},
		{"stdin dash is positional", skip, []string{"--count", "-"}, val("count", "-")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if in := mustParse(t, tc.c, tc.args...); !tc.ok(in) {
				t.Fatalf("parse %q: unexpected %+v", tc.args, in)
			}
		})
	}
}

func TestParseCollections(t *testing.T) {
	features := cmd([]Opt{Value("<csv>", "features", "--features").SplitOn(",")})
	if got := mustParse(t, features, "--features", "a,b,c").Values("features"); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("split: %q", got)
	}
	dep := cmd([]Opt{Value("<dep>", "dep", "--dep").Repeat()})
	if got := mustParse(t, dep, "--dep", "x", "--dep", "y").Values("dep"); !reflect.DeepEqual(got, []string{"x", "y"}) {
		t.Fatalf("repeat: %q", got)
	}
	tarball := cmd([]Opt{Value("<path>", "tarball", "--tarball").WithFallback("")})
	if v, ok := mustParse(t, tarball, "--tarball").Value("tarball"); !ok || v != "" {
		t.Fatalf("fallback: %q %v", v, ok)
	}
	if v := value(mustParse(t, tarball, "--tarball", "out.tar"), "tarball"); v != "out.tar" {
		t.Fatalf("fallback given: %q", v)
	}
	// An attached value: the option alone takes its fallback and leaves the next token a
	// positional; only "=" gives it another.
	levels := cmd([]Opt{Value("<N>", "levels", "--levels").Attached("1")}, Param{Name: "args", Arity: ZeroOrMore})
	for _, tc := range []struct {
		argv []string
		want string
		pos  []string
	}{
		{[]string{"--levels"}, "1", nil},
		{[]string{"--levels", "Shop.total", "a"}, "1", []string{"Shop.total", "a"}},
		{[]string{"Shop.total", "--levels=3", "a"}, "3", []string{"Shop.total", "a"}},
		{[]string{"a", "--levels"}, "1", []string{"a"}},
		{[]string{"a", "--levels=2", "3"}, "2", []string{"a", "3"}},
	} {
		in := mustParse(t, levels, tc.argv...)
		if v := value(in, "levels"); v != tc.want || !reflect.DeepEqual(in.Positionals(), tc.pos) && len(tc.pos)+len(in.Positionals()) > 0 {
			t.Errorf("attached %q: %q %q, want %q %q", tc.argv, v, in.Positionals(), tc.want, tc.pos)
		}
	}
	// A number after it is its value or a positional: refused, with the attached spelling.
	if e := parseErr(t, levels, "a", "--levels", "2"); !strings.Contains(e.Msg, "Try: --levels=2") {
		t.Errorf("a number after an attached option: %q", e.Msg)
	}
}

func TestParsePositionals(t *testing.T) {
	c := cmd([]Opt{Flag("quiet", "--quiet")}, Param{Name: "args", Arity: ZeroOrMore})
	in := mustParse(t, c, "--", "--quiet", "-x", "foo")
	if in.IsSet("quiet") || !reflect.DeepEqual(in.Positionals(), []string{"--quiet", "-x", "foo"}) || in.PositionalsBeforeEndOfOptions() != 0 {
		t.Fatalf("after --: %+v", in)
	}
	if n := mustParse(t, c, "a", "--", "b").PositionalsBeforeEndOfOptions(); n != 1 {
		t.Fatalf("before end: %d", n)
	}
	if n := mustParse(t, c, "a", "b").PositionalsBeforeEndOfOptions(); n != 2 {
		t.Fatalf("no end: %d", n)
	}
	mixed := cmd([]Opt{Flag("quiet", "-q", "--quiet"), Value("<name>", "profile", "--profile")}, Param{Name: "target", Arity: ZeroOrMore})
	in = mustParse(t, mixed, "-q", "build", "--profile", "ci", "test")
	if !in.IsSet("quiet") || value(in, "profile") != "ci" || !reflect.DeepEqual(in.Positionals(), []string{"build", "test"}) {
		t.Fatalf("mixed: %+v", in)
	}
}

func TestParseErrors(t *testing.T) {
	one := cmd(nil, Param{Name: "coord", Arity: One})
	quiet := cmd([]Opt{Flag("quiet", "--quiet")})
	profile := cmd([]Opt{Value("<name>", "profile", "--profile")})
	jvm := cmd([]Opt{Value("<arg>", "jvm arg", "--jvm-arg").Repeat(), Value("<m>", "module", "-m")})
	repo := cmd([]Opt{Value("<url>", "repo", "--repo-url").Require()})
	amb := cmd([]Opt{Flag("stack", "--stack"), Value("<s>", "scopes", "--scopes")})
	skip := cmd([]Opt{Flag("Skip tests", "-S", "--skip-tests")})
	exec := cmd([]Opt{Flag("executable", "--executable").Negate()})
	qv := cmd([]Opt{Flag("quiet", "-q", "--quiet")})
	workers := cmd([]Opt{Value("<N>", "workers", "-w", "--workers")})

	cases := []struct {
		name  string
		c     *Command
		args  []string
		kind  ErrorKind
		token string
		msg   string
	}{
		{"missing positional", one, nil, MissingRequired, "coord", "missing required argument <coord>"},
		{"too many", one, []string{"a", "b"}, TooManyArgs, "b", "unexpected extra argument: b"},
		{"unknown long", quiet, []string{"--bogus"}, UnknownOption, "--bogus", "unrecognized option --bogus"},
		{"unknown long inline", quiet, []string{"--bogus=1"}, UnknownOption, "--bogus=1", "unrecognized option --bogus"},
		{"unknown short in cluster", qv, []string{"-qZ"}, UnknownOption, "-Z", "unrecognized option -Z"},
		{"missing value", profile, []string{"--profile"}, MissingValue, "profile", "option --profile requires a value"},
		{"missing value names last name", workers, []string{"-w"}, MissingValue, "workers", "option --workers requires a value"},
		{"dash value long", jvm, []string{"--jvm-arg", "-Xmx2g"}, MissingValue, "jvm-arg", "option --jvm-arg requires a value; write --jvm-arg=-Xmx2g"},
		{"dash value short", jvm, []string{"-m", "-core"}, MissingValue, "m", "option -m requires a value; write -m-core"},
		{"required option", repo, nil, MissingRequired, "--repo-url", "missing required option --repo-url"},
		{"ambiguous", amb, []string{"--s"}, AmbiguousOption, "--s", "option --s is ambiguous: --scopes, --stack"},
		{"flag non-boolean", skip, []string{"--skip-tests=maybe"}, UnexpectedValue, "--skip-tests=maybe", "option --skip-tests takes no value; write --skip-tests or --skip-tests=true|false"},
		{"no-flag non-boolean", exec, []string{"--no-executable=2"}, UnexpectedValue, "--no-executable=2", "option --no-executable takes no value; write --no-executable or --no-executable=true|false"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pe := parseErr(t, tc.c, tc.args...)
			if pe.Kind != tc.kind || pe.Token != tc.token || pe.Msg != tc.msg {
				t.Fatalf("got kind=%d token=%q msg=%q", pe.Kind, pe.Token, pe.Msg)
			}
		})
	}
	for spelling, want := range map[string]string{"-m=core": "core", "-mcore": "core", "-m==x": "=x", "-m=": ""} {
		if in := mustParse(t, jvm, spelling); value(in, "m") != want {
			t.Errorf("%s: %q, want %q", spelling, value(in, "m"), want)
		}
	}
	in := mustParse(t, jvm, "--jvm-arg=-Xmx2g", "-m-core")
	if !reflect.DeepEqual(in.Values("jvm-arg"), []string{"-Xmx2g"}) || value(in, "m") != "-core" {
		t.Fatalf("spellings that carry a dash value: %+v", in)
	}
}

func TestParsePassthrough(t *testing.T) {
	c := cmd([]Opt{Flag("flatten", "--flatten")}, Param{Name: "args", Arity: ZeroOrMore})
	in, err := Parser{}.ParsePassthrough(c, []string{"--flat", "x", "-q"})
	if err != nil {
		t.Fatal(err)
	}
	if in.IsSet("flatten") || !reflect.DeepEqual(in.Positionals(), []string{"--flat", "x", "-q"}) {
		t.Fatalf("passthrough must not prefix-match: %+v", in)
	}
}

// jvmFlag is a fixture Refuse hook, the shape a pack registers for its tool's own flags.
var jvmFlag = regexp.MustCompile(`^-X(X[:+-].*|m[sxn]\d.*|ss\d.*|log(:.*)?|share:.*|int|comp|mixed|rs|noclassgc|debug|diag|check:.*|future)$`)

func refuseJVM(tok string) *ParseError {
	if jvmFlag.MatchString(tok) {
		return &ParseError{Kind: ForeignOption, Token: tok, Msg: tok + " is a JVM option, not a jk option; pass it with --jvm-arg=" + tok}
	}
	return nil
}

func TestParserRefuseHook(t *testing.T) {
	c := cmd([]Opt{Flag("x", "-X"), Value("<m>", "m", "-m")})
	p := Parser{Refuse: refuseJVM}
	_, err := p.Parse(c, []string{"-Xmx2g"})
	var pe *ParseError
	if !errors.As(err, &pe) || pe.Kind != ForeignOption || pe.Msg != "-Xmx2g is a JVM option, not a jk option; pass it with --jvm-arg=-Xmx2g" {
		t.Fatalf("got %v", err)
	}
	in, err := Parse(c, []string{"-Xmx2g"})
	if err != nil || !in.IsSet("X") || value(in, "m") != "x2g" {
		t.Fatalf("without the hook the cluster bundles: %v %+v", err, in)
	}
}

func TestScan(t *testing.T) {
	g := cmd([]Opt{
		Flag("quiet", "-q", "--quiet"),
		Value("<DIR>", "dir", "-C", "--dir"),
		Value("<FORMAT>", "out", "-O", "--output"),
		Flag("offline", "-o", "--offline"),
		Flag("notify", "--notify").Negate(),
	})
	cases := []struct {
		name   string
		args   []string
		before int
		want   func(*Invocation) bool
	}{
		{"skips unknown tokens", []string{"build", "--fast", "-q"}, 0, func(in *Invocation) bool { return in.IsSet("quiet") }},
		{"cluster until an unknown letter", []string{"-qZo"}, 9, func(in *Invocation) bool { return in.IsSet("quiet") && !in.IsSet("offline") }},
		{"cluster value", []string{"-qCapp"}, 9, func(in *Invocation) bool { return value(in, "dir") == "app" }},
		{"abbreviated before the command", []string{"--di", "x", "build"}, 2, func(in *Invocation) bool { return value(in, "dir") == "x" }},
		{"exact after the command", []string{"build", "--di", "x"}, 0, func(in *Invocation) bool { return !in.Has("dir") }},
		{"missing value dropped", []string{"--dir"}, 9, func(in *Invocation) bool { return !in.Has("dir") }},
		{"double dash ends", []string{"--", "-q"}, 9, func(in *Invocation) bool { return !in.Has("quiet") }},
		{"negation", []string{"--no-notify"}, 9, func(in *Invocation) bool { s, g := in.Flag("notify"); return g && !s }},
		{"ambiguous prefix ignored", []string{"--o", "json"}, 9, func(in *Invocation) bool { return !in.Has("output") && !in.Has("offline") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if in := Scan(g, tc.args, tc.before); !tc.want(in) {
				t.Fatalf("scan %q: %+v", tc.args, in)
			}
		})
	}
}

func TestInvocationCopies(t *testing.T) {
	c := cmd([]Opt{Value("<n>", "n", "--name"), Flag("q", "-q")})
	in := mustParse(t, c, "--name", "a", "-q")
	w := in.Without("name").WithValue("other", "b")
	if !in.Has("name") || w.Has("name") || value(w, "other") != "b" || !w.IsSet("q") {
		t.Fatalf("copies: %+v %+v", in, w)
	}
}

func TestSuggest(t *testing.T) {
	if d := EditDistance("stauts", "status"); d != 1 {
		t.Fatalf("swap distance %d", d)
	}
	cases := []struct {
		typo  string
		names []string
		want  string
		ok    bool
	}{
		{"stauts", []string{"start", "status", "stop"}, "status", true},
		{"nosuchverb", []string{"build", "test"}, "", false},
		{"biuld", []string{"build", "test"}, "build", true},
	}
	for _, tc := range cases {
		if got, ok := Closest(tc.typo, tc.names); got != tc.want || ok != tc.ok {
			t.Fatalf("Closest(%q) = %q %v", tc.typo, got, ok)
		}
	}
}

func TestParseBool(t *testing.T) {
	for raw, want := range map[string][2]bool{
		"1": {true, true}, " TRUE ": {true, true}, "yes": {true, true}, "On": {true, true},
		"0": {false, true}, "false": {false, true}, "no": {false, true}, "off": {false, true},
		"": {false, false}, "maybe": {false, false}, "2": {false, false},
	} {
		v, ok := ParseBool(raw)
		if v != want[0] || ok != want[1] {
			t.Fatalf("ParseBool(%q) = %v %v", raw, v, ok)
		}
	}
}

func TestProgramName(t *testing.T) {
	cases := map[string]string{
		"/home/user/.jk/bin/jkx":     "jkx",
		"jkx":                        "jkx",
		`C:\Users\u\.jk\bin\jkx.exe`: "jkx",
		"JKX.EXE":                    "jkx",
		"/usr/local/bin/jk":          "jk",
		"":                           "",
		"   ":                        "",
	}
	for in, want := range cases {
		if got := BaseName(in); got != want {
			t.Fatalf("BaseName(%q) = %q", in, got)
		}
	}
	rw := []struct {
		args []string
		prog string
		want []string
	}{
		{[]string{"ktlint", "--", "src/"}, "jkx", []string{"tool", "run", "ktlint", "--", "src/"}},
		{nil, "jkx", []string{"tool", "run"}},
		{[]string{"--help"}, "jkx", []string{"tool", "run", "--help"}},
		{[]string{"build", "-C", "/x"}, "jk", []string{"build", "-C", "/x"}},
		{[]string{"build"}, "", []string{"build"}},
		{[]string{"build"}, "java", []string{"build"}},
	}
	for _, tc := range rw {
		if got := RewriteForProgramName(tc.args, tc.prog); !reflect.DeepEqual(got, tc.want) && !(len(got) == 0 && len(tc.want) == 0) {
			t.Fatalf("rewrite %q as %q = %q", tc.args, tc.prog, got)
		}
	}
}
