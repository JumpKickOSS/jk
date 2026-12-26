package main

import (
	"context"
	"encoding/json"
	"fmt"
	"jumpkick.build/jk/internal/release"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// jk toolchain: the toolchains jkd binds members to, by kind (a pack declares each kind: jdk,
// node, go). Every subcommand takes the kind first. A kind a pack on disk declares is a verb too,
// as the earlier client spelled it: `jk jdk install 25` is `jk toolchain install jdk 25`.

// toolchainSubs are the subcommands, in help order.
var toolchainSubs = []string{"list", "install", "ensure", "home", "pin", "uninstall", "verify"}

func (c *client) toolchainCommand() *args.Command {
	kind := args.Param{Name: "kind", Help: "The toolchain kind (what the harnesses declare: go, node, …)", Arity: args.One}
	kindOpt := args.Param{Name: "kind", Help: "Only this kind (default every kind)", Arity: args.ZeroOrOne}
	spec := func(help string, a args.Arity) args.Param { return args.Param{Name: "spec", Help: help, Arity: a} }
	members := args.Value("<MEMBERS>", "The pin is for these members only (default every member asking for the kind)", "-m", "--members").SplitOn(",")
	list := &args.Command{Name: "list", Aliases: []string{"ls"}, Help: "The installs jkd knows (jk's store and this machine) and this project's pins",
		OutputFormats: machineFormats, Params: []args.Param{kindOpt},
		Options: []args.Opt{args.Flag("Only jk's store: skip looking on this machine", "--store")}, Run: c.cmdToolchainList}
	return &args.Command{
		Name: "toolchain", Aliases: []string{"toolchains"}, Help: "List, install, pin and remove toolchains (go, node, …: the kinds the harnesses declare)",
		Subcommands: []*args.Command{
			list,
			{Name: "install", Aliases: []string{"add"}, Help: "Install the toolchain a request names, unless it is installed", OutputFormats: machineFormats,
				Params: []args.Param{kind, spec("A version, range, channel or identity (25, 1.25, lts, >=21, temurin-25.0.1)", args.One)}, Run: c.cmdToolchainInstall},
			{Name: "ensure", Help: "Install a toolchain if needed, then print its home", OutputFormats: machineFormats,
				Params: []args.Param{kind, spec("A version, range, channel or identity", args.One)}, Run: c.toolchainRun("toolchains/install", true)},
			{Name: "home", Help: "Print the home of the installed toolchain satisfying a request (installs nothing)", OutputFormats: machineFormats,
				Params: []args.Param{kind, spec("A version, range, channel or identity (default: the newest)", args.ZeroOrOne)}, Run: c.cmdToolchainHome},
			{Name: "pin", Help: "Pin a toolchain in the project's lock (a preference; --exact binds)", OutputFormats: machineFormats,
				Params: []args.Param{kind, spec("A version, range, channel or identity", args.ZeroOrOne)},
				Options: []args.Opt{members, args.Flag("Only this identity builds (default: kept while it satisfies the members' requests)", "--exact"),
					args.Flag("Remove the kind's pin instead", "--remove")}, Run: c.cmdToolchainPin},
			{Name: "uninstall", Aliases: []string{"remove", "rm"}, Help: "Remove installs jk made (an identity, or every install of a version)", OutputFormats: machineFormats,
				Params: []args.Param{kind, spec("An identity or a version", args.One)}, Run: c.toolchainRun("toolchains/uninstall", false)},
			{Name: "verify", Help: "Check jk's installs still run as installed, and the project's pins", OutputFormats: machineFormats,
				Params: []args.Param{kindOpt}, Run: c.cmdToolchainVerify},
		},
		Default: list,
	}
}

func (c *client) toolchainCall(ctx context.Context, inv *args.Invocation, method string, p protocol.ToolchainsParams) (protocol.ToolchainsResult, output.Decision, *tui.Console, int, bool) {
	var r protocol.ToolchainsResult
	d, con, code, ok := c.opsCall(ctx, inv, "Toolchain", method, func(dir string) any {
		p.Dir = dir
		p.Offline = p.Offline || c.boolSetting(inv, "offline")
		p.Env = envMap(c.environ()) // a home only this shell names (JAVA_HOME) is found, as by its builds
		return p
	}, &r)
	return r, d, con, code, ok
}

func (c *client) toolchainParams(inv *args.Invocation) protocol.ToolchainsParams {
	pos := inv.Positionals()
	var p protocol.ToolchainsParams
	if len(pos) > 0 {
		p.Kind = pos[0]
	}
	if len(pos) > 1 {
		p.Request = pos[1]
	}
	return p
}

// emitToolchains prints the answer: JSON lines, or the installs and pins as tables and the notes.
func (c *client) emitToolchains(d output.Decision, con *tui.Console, r protocol.ToolchainsResult, title string) {
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, i := range r.Installs {
			_ = p.EmitObject("toolchain", i)
		}
		for _, x := range r.Refused {
			_ = p.EmitObject("toolchain-refused", x)
		}
		for _, pin := range r.Pins {
			_ = p.EmitObject("toolchain-pin", pin)
		}
		for _, n := range r.Notes {
			_ = p.Emit("toolchain-note", output.F("text", n))
		}
		return
	}
	t := con.OutTheme()
	if len(r.Installs) > 0 {
		tb := tui.NewTable(title, "Toolchain", "Version", "Vendor", "Has", "Where", "Home")
		for _, i := range r.Installs {
			where := i.Source
			if i.Managed {
				where = "jk"
			}
			if i.Problem != "" {
				where += " " + t.Bright("! "+i.Problem)
			}
			tb.Row(i.Kind+":"+i.Identity, i.Version, i.Vendor, strings.Join(i.Features, ", "), where, i.Home)
		}
		con.Out(tb.Lines(t)...)
	}
	if len(r.Pins) > 0 {
		tb := tui.NewTable("Pins (jk-lock.toml)", "Kind", "Toolchain", "Asked", "Exact", "Members")
		for _, p := range r.Pins {
			ex := ""
			if p.Exact {
				ex = "yes"
			}
			ms := strings.Join(p.Members, ", ")
			if ms == "" {
				ms = "every member"
			}
			if p.Problem != "" {
				ms += " " + t.Bright("! "+p.Problem)
			}
			tb.Row(p.Kind, strings.TrimPrefix(p.Toolchain, "toolchain:"+p.Kind+":"), p.Request, ex, ms)
		}
		con.Out(tb.Lines(t)...)
	}
	for _, x := range r.Refused {
		con.Hint(x.String())
	}
	con.Hint(r.Notes...)
}

func (c *client) cmdToolchainList(ctx context.Context, inv *args.Invocation) int {
	p := c.toolchainParams(inv)
	p.Discover = !inv.IsSet("store")
	r, d, con, code, ok := c.toolchainCall(ctx, inv, "toolchains/list", p)
	defer con.Close()
	if !ok {
		return code
	}
	if len(r.Installs) == 0 && len(r.Pins) == 0 && len(r.Notes) == 0 && !d.Machine {
		kinds := strings.Join(r.Kinds, ", ")
		if kinds == "" {
			kinds = "none: no pack declares a toolchain kind"
		}
		con.Out(tui.Chip(con.OutTheme(), tui.IconMenu, tui.Work, "Toolchain", "No toolchain found (kinds: "+kinds+")"))
		for _, x := range r.Refused {
			con.Hint(x.String())
		}
		return tui.ExitOK
	}
	c.emitToolchains(d, con, r, "Toolchains")
	return tui.ExitOK
}

// cmdToolchainInstall takes the request as written: a newer install, which serves a build that asks
// for the version, is not what the person asked to have.
func (c *client) cmdToolchainInstall(ctx context.Context, inv *args.Invocation) int {
	p := c.toolchainParams(inv)
	p.Exact = true
	r, d, con, code, ok := c.toolchainCall(ctx, inv, "toolchains/install", p)
	defer con.Close()
	if !ok {
		return code
	}
	c.emitToolchains(d, con, r, "Toolchain")
	return tui.ExitOK
}

// toolchainRun is a subcommand that sends the kind and spec; printHome prints the install's home
// alone (ensure).
func (c *client) toolchainRun(method string, printHome bool) func(context.Context, *args.Invocation) int {
	return func(ctx context.Context, inv *args.Invocation) int {
		r, d, con, code, ok := c.toolchainCall(ctx, inv, method, c.toolchainParams(inv))
		defer con.Close()
		if !ok {
			return code
		}
		if printHome && !d.Machine && len(r.Installs) == 1 {
			con.ErrHint(r.Notes...)
			fmt.Fprintln(c.stdout, r.Installs[0].Home)
			return tui.ExitOK
		}
		c.emitToolchains(d, con, r, "Toolchain")
		return tui.ExitOK
	}
}

func (c *client) cmdToolchainHome(ctx context.Context, inv *args.Invocation) int {
	p := c.toolchainParams(inv)
	p.Offline = true
	r, d, con, code, ok := c.toolchainCall(ctx, inv, "toolchains/install", p)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		c.emitToolchains(d, con, r, "")
		return tui.ExitOK
	}
	if len(r.Installs) == 1 {
		fmt.Fprintln(c.stdout, r.Installs[0].Home)
	}
	return tui.ExitOK
}

func (c *client) cmdToolchainPin(ctx context.Context, inv *args.Invocation) int {
	p := c.toolchainParams(inv)
	p.Exact, p.Remove, p.Members = inv.IsSet("exact"), inv.IsSet("remove"), inv.Values("members")
	if p.Request == "" && !p.Remove {
		return c.usageFail(inv, "Toolchain", "name what to pin (jk toolchain pin <kind> <version>), or pass --remove")
	}
	r, d, con, code, ok := c.toolchainCall(ctx, inv, "toolchains/pin", p)
	defer con.Close()
	if !ok {
		return code
	}
	c.emitToolchains(d, con, r, "Toolchain")
	return tui.ExitOK
}

func (c *client) cmdToolchainVerify(ctx context.Context, inv *args.Invocation) int {
	r, d, con, code, ok := c.toolchainCall(ctx, inv, "toolchains/verify", c.toolchainParams(inv))
	defer con.Close()
	if !ok {
		return code
	}
	bad := 0
	for _, i := range r.Installs {
		if i.Problem != "" {
			bad++
		}
	}
	for _, p := range r.Pins {
		if p.Problem != "" {
			bad++
		}
	}
	if !d.Machine && len(r.Installs) == 0 && len(r.Pins) == 0 && len(r.Notes) == 0 {
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Toolchain", "jk's store holds no toolchain to verify"))
		return tui.ExitOK
	}
	c.emitToolchains(d, con, r, "Verified")
	if bad > 0 {
		if !d.Machine {
			con.Fail("Toolchain", fmt.Sprintf("%d problems", bad))
		}
		return tui.ExitFailure
	}
	if !d.Machine {
		what := "Every install and pin checks out"
		if len(r.Notes) > 0 { // the lock was not read, nor its pins
			what = "Every install checks out"
		}
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Toolchain", what))
	}
	return tui.ExitOK
}

// ---- a toolchain kind as a verb ----

// packKinds is every toolchain kind the packs on disk declare in their describe files ($JK_PACKS,
// then <home>/packs: the directories jkd reads), without starting anything.
func (c *client) packKinds() []string {
	var kinds []string
	for _, d := range c.packDescribes() {
		for _, k := range d.Toolchains {
			if k.Kind != "" && !slices.Contains(kinds, k.Kind) {
				kinds = append(kinds, k.Kind)
			}
		}
	}
	return kinds
}

// packDescribe is what the client reads of a pack's describe file.
type packDescribe struct {
	Toolchains []struct {
		Kind string `json:"kind"`
	} `json:"toolchains"`
	VerbAliases []protocol.VerbAlias `json:"verbAliases"`
	Programs    []string             `json:"programs"`
}

// packDescribes are the describe files of the packs on disk ($JK_PACKS, then <home>/packs: the
// directories jkd reads), in that order, without starting anything.
func (c *client) packDescribes() []packDescribe {
	var dirs []string
	env := c.envLookup()
	for _, d := range filepath.SplitList(env("JK_PACKS")) {
		if d != "" {
			dirs = append(dirs, d)
		}
	}
	if exe, err := os.Executable(); err == nil {
		if p := release.PacksBeside(exe); p != "" {
			dirs = append(dirs, p)
		}
	}
	dirs = append(dirs, c.homePacks()...)
	var out []packDescribe
	for _, dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			var pj struct {
				Describe string `json:"describe"`
			}
			b, err := os.ReadFile(filepath.Join(dir, e.Name(), "pack.json"))
			if err != nil || json.Unmarshal(b, &pj) != nil || pj.Describe == "" || filepath.IsAbs(pj.Describe) {
				continue
			}
			var desc packDescribe
			b, err = os.ReadFile(filepath.Join(dir, e.Name(), filepath.FromSlash(pj.Describe)))
			if err != nil || json.Unmarshal(b, &desc) != nil {
				continue
			}
			out = append(out, desc)
		}
	}
	return out
}

// envLookup reads the client's environment.
func (c *client) envLookup() func(string) string {
	return func(k string) string {
		for _, kv := range c.environ() {
			if name, v, ok := strings.Cut(kv, "="); ok && (name == k || (c.windows && strings.EqualFold(name, k))) {
				return v
			}
		}
		return ""
	}
}

// kindVerb runs `jk <kind> <sub> …` as `jk toolchain <sub> <kind> …` for a kind a pack declares;
// `jk <kind>` alone lists.
func (c *client) kindVerb(ctx context.Context, argv []string, name string, rest []string) (int, bool) {
	if !slices.Contains(c.packKinds(), name) {
		return 0, false
	}
	at := slices.Index(argv, name)
	if at < 0 {
		return 0, false
	}
	sub, tail := "list", rest
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		sub, tail = rest[0], rest[1:]
	}
	out := append(slices.Clone(argv[:at]), "toolchain", sub, name)
	return c.app().Run(ctx, append(out, tail...)), true
}
