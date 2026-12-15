package args

import (
	"bytes"
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// fixtureGlobals are jk's global options, in jk's help order.
func fixtureGlobals() []Opt {
	jobs := func(v string) string {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
			return ""
		}
		return "option -j/--jobs takes a whole number (0 = all cores), not '" + v + "'"
	}
	ram := func(v string) string {
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f > 0 && f <= 100 {
			return ""
		}
		return "option --ram-percent takes a number above 0 and at most 100, not '" + v + "'"
	}
	return []Opt{
		Flag("Redo work and re-fetch deps (bypass caches)", "-F", "--force"),
		Flag("Redo work without re-fetching deps", "-r", "--redo"),
		Value("<FORMAT>", "Output format: text (default) or jsonl", "-O", "--output"),
		Flag("Terse run report; no progress", "-a", "--agent"),
		Flag("Suppress informational output", "-q", "--quiet"),
		Flag("Print additional diagnostic output", "-v", "--verbose"),
		Flag("Disable all progress bars and spinners", "-x", "--no-progress"),
		Flag("Skip writing target/jk-profile.json", "-M", "--no-timeline"),
		Flag("Disable all ANSI/color/Unicode; ASCII-only output", "-u", "--no-ansi"),
		Flag("Disable OSC (title, taskbar, notifications)", "-B", "--no-osc"),
		Flag("Always notify when a build finishes", "-Y", "--notify"),
		Flag("Never send desktop notifications for this run", "-z", "--no-notify"),
		Value("<WHEN>", "When to colorize output: auto, always, never", "-k", "--color"),
		Value("<FILE>", "Use this jk.toml for configuration", "-D", "--config-file"),
		Flag("Skip jk.toml discovery; use defaults", "-H", "--no-config"),
		Value("<DIR>", "Change to this directory before running", "-C", "--dir"),
		Value("<N>", "Module/worker concurrency (0=max, 1=serial)", "-j", "--jobs").Validate(jobs),
		Value("<PCT>", "Worker-JVM max heap as % of RAM", "-K", "--ram-percent").Validate(ram),
		Value("<spec>", "JDK for this run; overrides project pins", "-J", "--jdk"),
		Value("<spec>", "GraalVM for jk native / GRAALVM_HOME", "-G", "--graal"),
		Value("<ARG>", "Extra worker-JVM flag (repeatable)", "-Q", "--jvm-arg").Repeat(),
		Flag("Disable network access for this run", "-o", "--offline"),
		Flag("Assume yes for all confirmation prompts", "-y", "--yes").Hide(),
		Flag("Print version information and exit", "-V", "--version"),
		Flag("Show this help message and exit", "-h", "--help"),
	}
}

type recorder struct {
	inv  *Invocation
	runs int
}

func (r *recorder) handler(code int) Handler {
	return func(_ context.Context, inv *Invocation) int {
		r.inv, r.runs = inv, r.runs+1
		return code
	}
}

func fixtureApp(rec *recorder) (*App, *bytes.Buffer, *bytes.Buffer) {
	leaf := func(name, help string, opts ...Opt) *Command {
		return &Command{Name: name, Help: help, Options: opts, Run: rec.handler(0)}
	}
	jsonl := []string{"text", "jsonl"}
	build := leaf("build", "Compile, test, and package the project",
		Flag("Skip tests", "-S", "--skip-tests"),
		Value("<name>", "Profile", "--profile"),
		Value("<N>", "Workers", "-w", "--workers"),
		Flag("Scripts only", "--scripts-only"),
		Flag("Serial tests", "--serial-tests"),
		Flag("Skip node", "--skip-node"),
		Value("<name>", "Suite", "--suite"),
	)
	build.OutputFormats = jsonl
	status := leaf("status", "Show the daemon's status")
	status.OutputFormats = jsonl
	daemon := &Command{Name: "daemon", Help: "Manage the resident daemon", Subcommands: []*Command{
		leaf("start", "Start the daemon (no-op if already running)"),
		leaf("stop", "Stop the daemon (drain jobs; --now skips drain)"),
		status,
		leaf("rotate-token", "Invalidate and regenerate the HTTP dashboard token"),
	}}
	cacheDir := leaf("dir", "Print the cache directory")
	cache := &Command{Name: "cache", Help: "Manage the cache", Subcommands: []*Command{cacheDir}}
	add := leaf("add", "Add a dependency, or workspace module, to jk.toml")
	add.Params = []Param{{Name: "dep|path", Help: "Library short name, name@ver, group:artifact[:ver], or path.\nWithout a version the newest stable release is pinned.", Arity: One}}
	run := leaf("run", "Run a project, tool, script, path, git repo, or URL")
	run.Aliases = []string{"exec"}
	run.Params = []Param{{Name: "target", Arity: ZeroOrMore}}
	mvn := leaf("mvn", "Run Maven through jk",
		Value("<dir>", "Tools dir", "--tools-dir"),
		Flag("No discover", "--no-discover"))
	mvn.Passthrough = true
	mvn.Params = []Param{{Name: "args", Arity: ZeroOrMore}}
	gradle := leaf("gradle", "Run Gradle through jk")
	gradle.Passthrough = true
	gradle.Params = []Param{{Name: "args", Arity: ZeroOrMore}}
	skill := leaf("skill", "Print or install the agent skill", Flag("List", "-l", "--list"))
	skill.KeepsList = true
	jdk := &Command{Name: "jdk", Aliases: []string{"jdks"}, Help: "Manage JDK versions", Subcommands: []*Command{leaf("list", "List JDKs")}}
	jdk.Default = jdk.Subcommands[0]
	app := &App{
		Name:    "jk",
		Product: "JumpKick",
		Tagline: "JumpKick - the build system",
		Version: "9.9.9",
		Commands: []*Command{
			build, leaf("test", "Compile and run tests"), daemon, cache, add, run, mvn, gradle, skill, jdk,
			leaf("why", "Explain why"), leaf("explain", "Forecast rebuilds"), leaf("export", "Export"),
			leaf("env", "Print the environment"), leaf("compile", "Compile"), leaf("install", "Install"),
			{Name: "secret", Help: "Hidden", Hidden: true, Run: rec.handler(0)},
		},
		Globals: fixtureGlobals(),
		VerbAliases: map[string][]string{
			"package": {"build"}, "check": {"compile"}, "plan": {"explain"}, "why-rebuilt": {"explain"},
		},
		Parser: Parser{Refuse: refuseJVM},
	}
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	app.Out, app.Err = out, errb
	return app, out, errb
}

func TestCommandIndex(t *testing.T) {
	app, _, _ := fixtureApp(&recorder{})
	cases := []struct {
		args []string
		want int
	}{
		{[]string{"build"}, 0},
		{[]string{"-q", "build"}, 1},
		{[]string{"-C", "/tmp", "build"}, 2},
		{[]string{"--di", "/tmp", "build"}, 2},
		{[]string{"--dir=/tmp", "build"}, 1},
		{[]string{"--dir", "/tmp", "build"}, 2},
		{[]string{"--o", "build"}, 1},
		{[]string{"--of", "build"}, 1},
		{[]string{"--ou", "json", "build"}, 2},
		{[]string{"-qC", "app", "build"}, 2},
		{[]string{"-qv", "build"}, 1},
		{[]string{"-Capp", "build"}, 1},
		{[]string{"-qCapp", "build"}, 1},
		{[]string{"-C", "build", "test"}, 2},
		{[]string{"-qC", "build", "test"}, 2},
		{[]string{"-C", "-q", "build"}, 2},
		{[]string{"-j", "-q"}, -1},
		{[]string{"--", "build"}, 1},
		{[]string{"--"}, -1},
		{[]string{"--help"}, -1},
		{nil, -1},
	}
	for _, tc := range cases {
		if got := app.CommandIndex(tc.args); got != tc.want {
			t.Errorf("CommandIndex(%q) = %d, want %d", tc.args, got, tc.want)
		}
	}
}

func TestRewrites(t *testing.T) {
	app, _, _ := fixtureApp(&recorder{})
	alias := []struct{ in, want []string }{
		{[]string{"-q", "check"}, []string{"-q", "compile"}},
		{[]string{"--dir=app", "package", "-x"}, []string{"--dir=app", "build", "-x"}},
		{[]string{"-qC", "app", "plan"}, []string{"-qC", "app", "explain"}},
		{[]string{"why-rebuilt"}, []string{"explain"}},
		{[]string{"-C", "package", "build"}, []string{"-C", "package", "build"}},
	}
	for _, tc := range alias {
		if got := app.RewriteAlias(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("RewriteAlias(%q) = %q", tc.in, got)
		}
	}
	// Verb aliases never join prefix dispatch.
	if app.ResolveCommand("pl").Resolved() || app.ResolveCommand("plan").Resolved() || app.ResolveCommand("why-rebuilt").Resolved() {
		t.Error("verb aliases must not resolve as commands")
	}
	if r := app.ResolveCommand("wh"); !r.Resolved() || r.Value.Name != "why" {
		t.Errorf("wh: %+v", r)
	}
	list := []struct{ in, want []string }{
		{[]string{"--list"}, []string{"--help"}},
		{[]string{"daemon", "--list"}, []string{"daemon", "--help"}},
		{[]string{"run", "x", "--", "--list"}, []string{"run", "x", "--", "--list"}},
		{[]string{"skill", "--list"}, []string{"skill", "--list"}},
		{[]string{"mvn", "--list"}, []string{"mvn", "--list"}},
	}
	for _, tc := range list {
		if got := app.RewriteListToHelp(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("RewriteListToHelp(%q) = %q", tc.in, got)
		}
	}
}

func TestOwnArgsAndHelpAsks(t *testing.T) {
	app, _, _ := fixtureApp(&recorder{})
	end := []struct {
		args []string
		want int
	}{
		{[]string{"run", ".", "--", "-q"}, 2},
		{[]string{"-q", "--", "build", "--list"}, 1},
		{[]string{"build", "-q"}, 2},
		{nil, 0},
		{[]string{"mvn", "-C", "install"}, 0},
		{[]string{"gradle", "-q", "build"}, 0},
		{[]string{"-C", "app", "mvn", "install"}, 2},
		{[]string{"gradl", "-q"}, 0},
		{[]string{"build", "-C", "app"}, 3},
	}
	for _, tc := range end {
		if got := app.OwnArgsEnd(tc.args); got != tc.want {
			t.Errorf("OwnArgsEnd(%q) = %d, want %d", tc.args, got, tc.want)
		}
	}
	asks := []struct {
		args []string
		want bool
	}{
		{[]string{"-q", "--help", "build"}, true},
		{[]string{"-q", "build", "-h"}, true},
		{[]string{"-q", "--version"}, true},
		{[]string{"-q", "run", ".", "--", "--help"}, false},
		{[]string{"-q", "mvn", "--help"}, false},
		{[]string{"-q", "build"}, false},
	}
	for _, tc := range asks {
		if got := app.AsksForHelpOrVersion(tc.args); got != tc.want {
			t.Errorf("AsksForHelpOrVersion(%q) = %v", tc.args, got)
		}
	}
	g := app.ScanGlobals([]string{"-qC", "app", "build", "-u", "--di", "x", "--", "-v"})
	if !g.IsSet("quiet") || value(g, "dir") != "app" || !g.IsSet("no-ansi") || g.IsSet("verbose") {
		t.Errorf("ScanGlobals: %+v", g)
	}
}

func TestPassthroughSplit(t *testing.T) {
	app, _, _ := fixtureApp(&recorder{})
	var mvn *Command
	for _, c := range app.Commands {
		if c.Name == "mvn" {
			mvn = c
		}
	}
	in, err := app.ParsePassthroughSplit(mvn, nil, []string{"--tools-dir", "/opt/jk-tools", "clean", "--no-discover", "install", "-X", "-C"})
	if err != nil || value(in, "tools-dir") != "/opt/jk-tools" || !in.IsSet("no-discover") ||
		!reflect.DeepEqual(in.Positionals(), []string{"clean", "install", "-X", "-C"}) {
		t.Fatalf("own options: %v %+v", err, in)
	}
	in, _ = app.ParsePassthroughSplit(mvn, nil, []string{"--tools", "x", "package"})
	if in.Has("tools-dir") || !reflect.DeepEqual(in.Positionals(), []string{"--tools", "x", "package"}) {
		t.Fatalf("exact only: %+v", in)
	}
	in, _ = app.ParsePassthroughSplit(mvn, []string{"-C", "app"}, []string{"-q", "verify"})
	if value(in, "dir") != "app" || in.IsSet("quiet") || !reflect.DeepEqual(in.Positionals(), []string{"-q", "verify"}) {
		t.Fatalf("globals before the name only: %+v", in)
	}
}

const helpHint = "For more information, try '--help'\n"

// TestDispatchErrors freezes the usage-error lines jk prints (captured from jk -u).
func TestDispatchErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		err  string
	}{
		{"unknown option", []string{"build", "--bogus"},
			"error: unrecognized option '--bogus'\n\nUsage: jk build [OPTIONS]\n\n" + helpHint},
		{"unknown short in a cluster", []string{"build", "-qZ"},
			"error: unrecognized option '-Z'\n\nUsage: jk build [OPTIONS]\n\n" + helpHint},
		{"unknown command with tip", []string{"biuld"},
			"error: unrecognized command 'biuld'\n\n  tip: a similar command exists: 'build'\n\nUsage: jk <COMMAND> [OPTIONS]\n\n" + helpHint},
		{"unknown command, nothing close", []string{"nosuchverb"},
			"error: unrecognized command 'nosuchverb'\n\nUsage: jk <COMMAND> [OPTIONS]\n\n" + helpHint},
		{"unknown subcommand with tip", []string{"daemon", "stauts"},
			"error: unrecognized subcommand 'stauts'\n\n  tip: a similar subcommand exists: 'status'\n\nUsage: jk daemon <COMMAND> [OPTIONS]\n\n" + helpHint},
		{"ambiguous command lists aliases too", []string{"e"},
			"error: 'e' is ambiguous: env, exec, explain, export\n\n" + helpHint},
		{"ambiguous subcommand", []string{"daemon", "st"},
			"error: subcommand 'st' is ambiguous: start, status, stop\n\nUsage: jk daemon <COMMAND> [OPTIONS]\n\n" + helpHint},
		{"ambiguous option", []string{"build", "--s"},
			"error: option --s is ambiguous: --scripts-only, --serial-tests, --skip-node, --skip-tests, --suite\n\nUsage: jk build [OPTIONS]\n\n" + helpHint},
		{"refused foreign flag", []string{"build", "-Xmx2g"},
			"error: -Xmx2g is a JVM option, not a jk option; pass it with --jvm-arg=-Xmx2g\n\nUsage: jk build [OPTIONS]\n\n" + helpHint},
		{"extra argument", []string{"cache", "dir", "extra"},
			"error: unexpected extra argument: extra\n\nUsage: jk cache dir [OPTIONS]\n\n" + helpHint},
		{"flag given a value", []string{"build", "--skip-tests=maybe"},
			"error: option --skip-tests takes no value; write --skip-tests or --skip-tests=true|false\n\nUsage: jk build [OPTIONS]\n\n" + helpHint},
		{"numeric global", []string{"-j", "abc", "cache", "dir"},
			"error: option -j/--jobs takes a whole number (0 = all cores), not 'abc'\n\nUsage: jk cache dir [OPTIONS]\n\n" + helpHint},
		{"refused output format", []string{"daemon", "status", "-O", "xml"},
			"error: jk daemon status has no -O xml output; it prints text or jsonl\n\nUsage: jk daemon status [OPTIONS]\n\n" + helpHint},
		{"text-only command refuses json", []string{"cache", "dir", "-O", "JSON"},
			"error: jk cache dir has no -O json output; it prints text only\n\nUsage: jk cache dir [OPTIONS]\n\n" + helpHint},
		{"json is not a second machine format", []string{"daemon", "status", "-O", "json"},
			"error: jk daemon status has no -O json output; it prints text or jsonl\n\n  tip: its machine output is JSON lines: '-O jsonl'\n\nUsage: jk daemon status [OPTIONS]\n\n" + helpHint},
		{"missing value", []string{"build", "--profile"},
			"error: option --profile requires a value\n\nUsage: jk build [OPTIONS]\n\n" + helpHint},
		{"missing value short", []string{"build", "-w"},
			"error: option --workers requires a value\n\nUsage: jk build [OPTIONS]\n\n" + helpHint},
		{"dash value", []string{"build", "--jvm-arg", "-Xmx2g"},
			"error: option --jvm-arg requires a value; write --jvm-arg=-Xmx2g\n\nUsage: jk build [OPTIONS]\n\n" + helpHint},
		{"missing argument", []string{"add"},
			"error: missing required argument dep|path\n\nUsage: jk add <dep|path> [OPTIONS]\n\n" + helpHint},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			app, out, errb := fixtureApp(rec)
			if code := app.Run(context.Background(), tc.args); code != ExitUsage {
				t.Fatalf("exit %d", code)
			}
			if out.Len() != 0 || rec.runs != 0 {
				t.Fatalf("stdout %q, runs %d", out, rec.runs)
			}
			if errb.String() != tc.err {
				t.Fatalf("stderr:\n%s\nwant:\n%s", errb, tc.err)
			}
			// A machine reader gets the message alone, unpainted, and no screen.
			rec = &recorder{}
			app, out, errb = fixtureApp(rec)
			var got []string
			app.UsageRecord = func(msg string) { got = append(got, msg) }
			app.ErrPaint = bracketPainter{}
			if code := app.Run(context.Background(), tc.args); code != ExitUsage {
				t.Fatalf("exit %d with UsageRecord", code)
			}
			first, _, _ := strings.Cut(tc.err, "\n")
			if out.Len() != 0 || errb.Len() != 0 || len(got) != 1 || got[0] != strings.TrimPrefix(first, "error: ") {
				t.Fatalf("UsageRecord %q, stdout %q, stderr %q", got, out, errb)
			}
		})
	}
}

// An unrecognized command or subcommand people ask for under another name gets the command line
// that does it, built from the words after it, in place of a similar name: under the error on a
// person's screen, at the end of a machine reader's message.
func TestDispatchTips(t *testing.T) {
	tip := func(qualified string, rest []string) string {
		if !strings.HasSuffix(qualified, " shuffle") {
			return ""
		}
		return "a file moves by:\njk move-it " + strings.Join(rest, " ")
	}
	cases := []struct {
		args     []string
		err, rec string
	}{
		{[]string{"shuffle", "a", "b"}, "error: unrecognized command 'shuffle'\n\n  tip: a file moves by:\n       jk move-it a b\n\nUsage: jk <COMMAND> [OPTIONS]\n\n" + helpHint,
			"unrecognized command 'shuffle'; a file moves by: jk move-it a b"},
		{[]string{"daemon", "shuffle", "x"}, "error: unrecognized subcommand 'shuffle'\n\n  tip: a file moves by:\n       jk move-it x\n\nUsage: jk daemon <COMMAND> [OPTIONS]\n\n" + helpHint,
			"unrecognized subcommand 'shuffle'; a file moves by: jk move-it x"},
		{[]string{"biuld"}, "error: unrecognized command 'biuld'\n\n  tip: a similar command exists: 'build'\n\nUsage: jk <COMMAND> [OPTIONS]\n\n" + helpHint,
			"unrecognized command 'biuld'"},
	}
	for _, tc := range cases {
		app, _, errb := fixtureApp(&recorder{})
		app.Tip = tip
		if code := app.Run(context.Background(), tc.args); code != ExitUsage || errb.String() != tc.err {
			t.Errorf("%q: exit %d, stderr:\n%s\nwant:\n%s", tc.args, code, errb, tc.err)
		}
		app, _, _ = fixtureApp(&recorder{})
		app.Tip = tip
		var got []string
		app.UsageRecord = func(msg string) { got = append(got, msg) }
		app.Run(context.Background(), tc.args)
		if len(got) != 1 || got[0] != tc.rec {
			t.Errorf("%q: record %q, want %q", tc.args, got, tc.rec)
		}
	}
}

// bracketPainter marks every painted piece, so an unpainted message shows none.
type bracketPainter struct{}

func (bracketPainter) Paint(_ Role, s string) string { return "[" + s + "]" }

func TestDispatchRuns(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		qualified string
		check     func(*Invocation) bool
	}{
		{"leading globals join the parse", []string{"-q", "build", "--prof", "ci"}, "jk build",
			func(in *Invocation) bool { return in.IsSet("quiet") && value(in, "profile") == "ci" }},
		{"globals after the verb", []string{"build", "-u", "-a"}, "jk build",
			func(in *Invocation) bool { return in.IsSet("no-ansi") && in.IsSet("agent") }},
		{"verb alias after globals", []string{"-q", "package"}, "jk build",
			func(in *Invocation) bool { return in.IsSet("quiet") }},
		{"command alias", []string{"exec", "x"}, "jk run",
			func(in *Invocation) bool { return reflect.DeepEqual(in.Positionals(), []string{"x"}) }},
		{"prefix subcommand", []string{"dae", "stat", "-O", "jsonl"}, "jk daemon status",
			func(in *Invocation) bool { return value(in, "output") == "jsonl" }},
		{"default subcommand", []string{"jdks"}, "jk jdk list", func(*Invocation) bool { return true }},
		{"double dash before the command", []string{"-q", "--", "build"}, "jk build",
			func(in *Invocation) bool { return in.IsSet("quiet") && len(in.Positionals()) == 0 }},
		{"passthrough", []string{"-C", "app", "mvn", "-q", "verify"}, "jk mvn",
			func(in *Invocation) bool {
				return value(in, "dir") == "app" && !in.IsSet("quiet") && reflect.DeepEqual(in.Positionals(), []string{"-q", "verify"})
			}},
		{"numeric globals in range", []string{"-j", "0", "-K", "50", "cache", "dir"}, "jk cache dir",
			func(in *Invocation) bool { return value(in, "jobs") == "0" }},
		{"hidden command dispatches", []string{"secret"}, "jk secret", func(*Invocation) bool { return true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			app, _, errb := fixtureApp(rec)
			if code := app.Run(context.Background(), tc.args); code != 0 || rec.runs != 1 {
				t.Fatalf("exit %d runs %d stderr %q", code, rec.runs, errb)
			}
			if rec.inv.Qualified != tc.qualified || !tc.check(rec.inv) {
				t.Fatalf("%s: %+v", rec.inv.Qualified, rec.inv)
			}
		})
	}
}

func TestDispatchNumericRefusals(t *testing.T) {
	for _, argv := range [][]string{
		{"-j", "abc", "cache", "dir"},
		{"--jobs=-2", "cache", "dir"},
		{"cache", "dir", "--ram-percent=bogus"},
		{"--ram-percent", "0", "cache", "dir"},
		{"-K", "150", "cache", "dir"},
	} {
		rec := &recorder{}
		app, out, errb := fixtureApp(rec)
		if code := app.Run(context.Background(), argv); code != ExitUsage || out.Len() != 0 || !strings.Contains(errb.String(), "takes a") {
			t.Errorf("%q: exit %d out %q err %q", argv, code, out, errb)
		}
	}
}

func TestSettleAndVersion(t *testing.T) {
	rec := &recorder{}
	app, out, _ := fixtureApp(rec)
	if code := app.Run(context.Background(), []string{"build", "-V"}); code != 0 || out.String() != "jk 9.9.9\n" || rec.runs != 0 {
		t.Fatalf("verb --version: %d %q", code, out)
	}
	out.Reset()
	app.VersionLines = func() []string { return []string{"daemon: none"} }
	if app.Run(context.Background(), []string{"--version", "-v"}); out.String() != "jk 9.9.9\ndaemon: none\n" {
		t.Fatalf("bare --version -v: %q", out)
	}
	app.Settle = func(_ context.Context, inv *Invocation) (int, bool) { return 7, inv.IsSet("quiet") }
	if code := app.Run(context.Background(), []string{"build", "-q"}); code != 7 || rec.runs != 0 {
		t.Fatalf("settle ends: %d", code)
	}
	if code := app.Run(context.Background(), []string{"build"}); code != 0 || rec.runs != 1 {
		t.Fatalf("settle passes: %d", code)
	}
	var prepared *Invocation
	app.Prepare = func(_ context.Context, g *Invocation) { prepared = g }
	app.Run(context.Background(), []string{"build", "-u"})
	if prepared == nil || !prepared.IsSet("no-ansi") {
		t.Fatalf("prepare sees the globals: %+v", prepared)
	}
	unknown := ""
	app.Unknown = func(_ context.Context, name string, rest []string) (int, bool) {
		unknown = name + " " + strings.Join(rest, " ")
		return 3, true
	}
	if code := app.Run(context.Background(), []string{"plugin-verb", "a"}); code != 3 || unknown != "plugin-verb a" {
		t.Fatalf("unknown hook: %d %q", code, unknown)
	}
}

// daemonHelp is jk -u daemon, as jk prints it.
const daemonHelp = `Manage the resident daemon

Usage: jk daemon <COMMAND> [OPTIONS]

Commands:
  start         Start the daemon (no-op if already running)
  stop          Stop the daemon (drain jobs; --now skips drain)
  status        Show the daemon's status
  rotate-token  Invalidate and regenerate the HTTP dashboard token

Global options:
  -F, --force                Redo work and re-fetch deps (bypass caches)
  -r, --redo                 Redo work without re-fetching deps
  -O, --output <FORMAT>      Output format: text (default) or jsonl
  -a, --agent                Terse run report; no progress
  -q, --quiet                Suppress informational output
  -v, --verbose              Print additional diagnostic output
  -x, --no-progress          Disable all progress bars and spinners
  -M, --no-timeline          Skip writing target/jk-profile.json
  -u, --no-ansi              Disable all ANSI/color/Unicode; ASCII-only output
  -B, --no-osc               Disable OSC (title, taskbar, notifications)
  -Y, --notify               Always notify when a build finishes
  -z, --no-notify            Never send desktop notifications for this run
  -k, --color <WHEN>         When to colorize output: auto, always, never
  -D, --config-file <FILE>   Use this jk.toml for configuration
  -H, --no-config            Skip jk.toml discovery; use defaults
  -C, --dir <DIR>            Change to this directory before running
  -j, --jobs <N>             Module/worker concurrency (0=max, 1=serial)
  -K, --ram-percent <PCT>    Worker-JVM max heap as % of RAM
  -J, --jdk <spec>           JDK for this run; overrides project pins
  -G, --graal <spec>         GraalVM for jk native / GRAALVM_HOME
  -Q, --jvm-arg <ARG>        Extra worker-JVM flag (repeatable)
  -o, --offline              Disable network access for this run
  -V, --version              Print version information and exit
  -h, --help                 Show this help message and exit
`

func TestGroupHelp(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"daemon"}, ExitUsage},
		{[]string{"daemon", "--help"}, 0},
		{[]string{"daemon", "--hel"}, 0},
		{[]string{"--help", "daemon"}, 0},
		{[]string{"daemon", "--list"}, 0},
	} {
		app, out, _ := fixtureApp(&recorder{})
		if code := app.Run(context.Background(), tc.args); code != tc.code || out.String() != daemonHelp {
			t.Fatalf("%q: exit %d\n%s", tc.args, code, out)
		}
	}
}

func TestLeafHelp(t *testing.T) {
	rec := &recorder{}
	app, out, _ := fixtureApp(rec)
	// --help wins over validation (add needs an argument).
	if code := app.Run(context.Background(), []string{"add", "--help"}); code != 0 || rec.runs != 0 {
		t.Fatalf("exit %d", code)
	}
	want := "Add a dependency, or workspace module, to jk.toml\n\nUsage: jk add <dep|path> [OPTIONS]\n\nParameters:\n" +
		"  <dep|path>  Library short name, name@ver, group:artifact[:ver], or path.\n" +
		"              Without a version the newest stable release is pinned.\n\nGlobal options:\n"
	if !strings.HasPrefix(out.String(), want) {
		t.Fatalf("got:\n%s", out)
	}
	// A passthrough command's --help after its name is the tool's.
	out.Reset()
	app.Run(context.Background(), []string{"mvn", "--help"})
	if out.Len() != 0 || rec.runs != 1 || !reflect.DeepEqual(rec.inv.Positionals(), []string{"--help"}) {
		t.Fatalf("mvn --help belongs to the tool: %q %+v", out, rec.inv)
	}
	app.Run(context.Background(), []string{"--help", "mvn"})
	if !strings.HasPrefix(out.String(), "Run Maven through jk\n\nUsage: jk mvn [args] [OPTIONS]\n") {
		t.Fatalf("jk --help mvn: %q", out)
	}
}

func TestRenderHelp(t *testing.T) {
	demo := &Command{
		Name: "demo", Help: "Do a demo thing",
		Options: []Opt{Flag("Suppress output", "-q", "--quiet"), Value("<name>", "Profile to apply", "--profile"), Flag("internal", "--secret").Hide()},
		Params:  []Param{{Name: "file", Help: "File to read", Arity: ZeroOrOne}},
	}
	got := RenderHelp(demo, "jk demo", []Opt{Flag("Verbose output", "-v", "--verbose")}, Plain)
	want := `Do a demo thing

Usage: jk demo [file] [OPTIONS]

Parameters:
  [file]  File to read

Options:
  -q, --quiet        Suppress output
  --profile <name>   Profile to apply

Global options:
  -v, --verbose   Verbose output
`
	if got != want {
		t.Fatalf("got:\n%s", got)
	}
	if h := RenderHelp(demo, "jk demo", nil, Plain); strings.Contains(h, "--secret") || strings.Contains(h, "Global options:") {
		t.Fatalf("hidden: %s", h)
	}
	req := &Command{Name: "add", Help: "Add a dep", Params: []Param{{Name: "coord", Arity: One}}}
	if h := RenderHelp(req, "jk add", nil, Plain); !strings.Contains(h, "Usage: jk add <coord> [OPTIONS]") {
		t.Fatalf("required param: %s", h)
	}
}

func TestOptionRowsWrap(t *testing.T) {
	// A 40-column name block puts descriptions at column 45, as jk build's options do.
	beside := OptionRows([]Opt{
		Flag("Skip tests; guards too unless --guard.", "-S", "--skip-tests"),
		Value("<VALUE>", "short", "-x", "--extremely-long-option-name"),
	}, Plain)
	wantBeside := "  -S, --skip-tests" + strings.Repeat(" ", 27) + "Skip tests; guards too unless\n" +
		strings.Repeat(" ", 45) + "--guard.\n" +
		"  -x, --extremely-long-option-name <VALUE>   short\n"
	if beside != wantBeside {
		t.Fatalf("beside:\n%q\nwant\n%q", beside, wantBeside)
	}
	// A name block so wide that fewer than 24 columns remain puts a long description below.
	long := strings.Repeat("word ", 20)
	below := OptionRows([]Opt{Value("<A-VERY-LONG-VALUE-LABEL>", strings.TrimSpace(long), "--an-extremely-long-option-name")}, Plain)
	lines := strings.Split(strings.TrimSuffix(below, "\n"), "\n")
	if lines[0] != "  --an-extremely-long-option-name <A-VERY-LONG-VALUE-LABEL>" || !strings.HasPrefix(lines[1], "        word") {
		t.Fatalf("below:\n%s", below)
	}
	for _, l := range lines {
		if width(l) > HelpColumns {
			t.Fatalf("line over budget: %q", l)
		}
	}
	if got := Wrap("aaaaaaaaaa b", 5); !reflect.DeepEqual(got, []string{"aaaaaaaaaa", "b"}) {
		t.Fatalf("a long word stands alone: %q", got)
	}
}

func TestTopLevelScreens(t *testing.T) {
	app, out, _ := fixtureApp(&recorder{})
	app.Commands = app.Commands[:3] // build, test, daemon
	app.Globals = []Opt{Flag("Suppress informational output", "-q", "--quiet"), Flag("Show this help message and exit", "-h", "--help")}
	app.Groups = []Group{{"Build commands:", []string{"build", "test"}}, {"Empty:", []string{"nope"}}, {"Daemon:", []string{"secret"}}}
	app.ShortGroups = []Group{{"Build commands:", []string{"build"}}, {"Getting started:", []string{"test"}}}

	app.Run(context.Background(), nil)
	wantShort := `JumpKick - the build system

Usage: jk <COMMAND> [OPTIONS]

Build commands:
  build    Compile, test, and package the project

Getting started:
  test     Compile and run tests

More commands:
  ...      See all commands and options by running jk --help
`
	if out.String() != wantShort {
		t.Fatalf("short:\n%s", out)
	}
	out.Reset()
	app.Run(context.Background(), []string{"-q", "--help"})
	wantFull := `JumpKick - the build system

Usage: jk <COMMAND> [OPTIONS]

Build commands:
  build    Compile, test, and package the project
  test     Compile and run tests

Other commands:
  daemon    Manage the resident daemon

Global options:
  -q, --quiet   Suppress informational output
  -h, --help    Show this help message and exit
`
	if out.String() != wantFull {
		t.Fatalf("full:\n%s", out)
	}
	// One blank line between groups, as between every other section.
	out.Reset()
	app.Groups = append(app.Groups, Group{"Daemon commands:", []string{"daemon"}})
	app.Run(context.Background(), []string{"--help"})
	if !strings.Contains(out.String(), "  test     Compile and run tests\n\nDaemon commands:\n  daemon    Manage") {
		t.Fatalf("groups:\n%s", out)
	}
}

type brackets struct{}

func (brackets) Paint(r Role, s string) string { return "[" + strconv.Itoa(int(r)) + ":" + s + "]" }

func TestPainterRoles(t *testing.T) {
	app, _, errb := fixtureApp(&recorder{})
	app.ErrPaint = brackets{}
	app.Run(context.Background(), []string{"biuld"})
	want := "[3:error:] unrecognized command '[4:biuld]'\n\n  tip: a similar command exists: '[5:build]'\n\n" +
		"[0:Usage:] [1:jk][2: <COMMAND> [OPTIONS]]\n\nFor more information, try '[6:--help]'\n"
	if errb.String() != want {
		t.Fatalf("got %q", errb)
	}
}

func TestValidateAndCollision(t *testing.T) {
	app, _, _ := fixtureApp(&recorder{})
	if err := app.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := &Command{Name: "self", Subcommands: []*Command{{Name: "update", Options: []Opt{Value("<v>", "version", "-V", "--version")}}}}
	app.Commands = append(app.Commands, bad)
	if err := app.Validate(); err == nil || err.Error() != "`jk self update` declares -V, which the global options also declare" {
		t.Fatalf("got %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("dispatch of a colliding command must panic")
		}
	}()
	app.Run(context.Background(), []string{"self", "update", "1.0"})
}

func TestCompletion(t *testing.T) {
	app, _, _ := fixtureApp(&recorder{})
	names := app.TopLevelNames()
	for _, want := range []string{"build", "daemon", "run", "exec", "jdks"} {
		if !contains(names, want) {
			t.Errorf("top-level names miss %q: %q", want, names)
		}
	}
	for _, hidden := range []string{"secret", "package", "plan"} {
		if contains(names, hidden) {
			t.Errorf("top-level names include %q", hidden)
		}
	}
	c := app.Completion()
	for _, g := range c.Globals {
		if contains(g.Names, "--yes") {
			t.Error("hidden global in completion")
		}
	}
	var daemon CompletionCommand
	for _, cc := range c.Commands {
		if cc.Name == "daemon" {
			daemon = cc
		}
	}
	if len(daemon.Subcommands) != 4 || daemon.Subcommands[2].Name != "status" {
		t.Fatalf("daemon: %+v", daemon)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
