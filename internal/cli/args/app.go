package args

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// App is a registered command tree and everything dispatch needs around it.
type App struct {
	// Name is the program ("jk"); Product the product in messages ("JumpKick").
	Name    string
	Product string
	Tagline string
	Version string
	// VersionLines, when set, adds lines after the version under -v/--verbose.
	VersionLines func() []string

	Commands []*Command
	// Globals are accepted by every command, anywhere on the line except after a passthrough
	// command's name. Order is the help order.
	Globals []Opt
	// VerbAliases rewrite the command word (exactly, after any leading globals) into one or more
	// words. They never join prefix matching and never appear in help or completion.
	VerbAliases map[string][]string
	// Groups order "--help"; ShortGroups are the curated bare-invocation screen.
	Groups      []Group
	ShortGroups []Group

	Parser Parser

	// Out and Err are where help and usage errors go; os.Stdout and os.Stderr when nil.
	Out, Err io.Writer
	// OutPaint and ErrPaint colour text for each stream; Plain when nil. The caller decides them
	// per stream (output.Decide) after Prepare has seen the globals.
	OutPaint, ErrPaint Painter

	// Prepare, when set, runs once per Run with the globals scanned from argv, before anything
	// prints, so the caller can resolve configuration and set the painters.
	Prepare func(ctx context.Context, globals *Invocation)
	// Listed, when set, says which visible commands the help screens list and under what
	// heading: a command it answers false for is left out (it still runs); a heading puts it in
	// a group of that name after Groups, whatever group names it. Asked only while a help screen
	// is drawn, so it may read files.
	Listed func(name string) (listed bool, heading string)
	// Unknown, when set, is offered a command name no registered command claims (a plugin's).
	Unknown func(ctx context.Context, name string, rest []string) (code int, handled bool)
	// Tip, when set, is what an unrecognized command or subcommand means when it is one people
	// ask for under another name: the command line that does it (built from rest, the words after
	// it), said under the error; "" for none. qualified is the command as typed ("jk move", "jk
	// code mv").
	Tip func(qualified string, rest []string) string
	// Settle, when set, runs between a leaf's parse and its Run (after --version and the -O
	// check), and may end the command.
	Settle func(ctx context.Context, inv *Invocation) (code int, done bool)
	// UsageRecord, when set (a machine reader asked for JSON lines), is a usage error: one call
	// with its message unpainted, in place of the error screen on Err.
	UsageRecord func(msg string)
}

// OutputOption is the canonical name of the global option whose value is checked against a
// command's OutputFormats.
const OutputOption = "output"

func (a *App) out() io.Writer {
	if a.Out != nil {
		return a.Out
	}
	return os.Stdout
}

func (a *App) err() io.Writer {
	if a.Err != nil {
		return a.Err
	}
	return os.Stderr
}

func (a *App) outPaint() Painter {
	if a.OutPaint != nil {
		return a.OutPaint
	}
	return Plain
}

func (a *App) errPaint() Painter {
	if a.ErrPaint != nil {
		return a.ErrPaint
	}
	return Plain
}

func (a *App) globalsByName() map[string]*Opt {
	return spec{opts: a.Globals}.byName()
}

func (a *App) commandsByName() map[string]*Command {
	return index(a.Commands)
}

func index(cmds []*Command) map[string]*Command {
	m := map[string]*Command{}
	for _, c := range cmds {
		m[c.Name] = c
		for _, al := range c.Aliases {
			m[al] = c
		}
	}
	return m
}

// ResolveCommand resolves a top-level command name: exact, alias, or unique prefix.
func (a *App) ResolveCommand(token string) Match[*Command] {
	return Resolve(token, a.commandsByName())
}

// CommandIndex is where the command stands in args: the first non-option token after any leading
// global options and their values; -1 when there is none. Globals are read as the parser reads
// them: a long name against every global (so an ambiguous prefix takes no value), a short cluster
// letter by letter, and a value is never a token that looks like an option. A "--" selects the
// token after it.
func (a *App) CommandIndex(args []string) int {
	globals := a.globalsByName()
	for i := 0; i < len(args); {
		t := args[i]
		if t == "--" {
			if i+1 < len(args) {
				return i + 1
			}
			return -1
		}
		if !strings.HasPrefix(t, "-") || t == "-" {
			return i
		}
		if i+1 < len(args) && !looksLikeOption(args[i+1]) && takesNextAsValue(globals, t) {
			i += 2
		} else {
			i++
		}
	}
	return -1
}

func takesNextAsValue(globals map[string]*Opt, t string) bool {
	if strings.HasPrefix(t, "--") {
		if strings.Contains(t, "=") {
			return false
		}
		o := Resolve(t, globals).Value
		return o != nil && o.TakesValue
	}
	for c := 1; c < len(t); c++ {
		o := globals["-"+t[c:c+1]]
		if o == nil {
			return false
		}
		if o.TakesValue {
			return c == len(t)-1
		}
	}
	return false
}

// OwnArgsEnd is where the tool's own reading of args stops: at a literal "--", and at a
// passthrough command's name, after which every token is the child tool's.
func (a *App) OwnArgsEnd(args []string) int {
	end := len(args)
	if at := a.CommandIndex(args); at >= 0 {
		if c := a.ResolveCommand(args[at]).Value; c != nil && c.Passthrough {
			end = at
		}
	}
	for i := 0; i < end; i++ {
		if args[i] == "--" {
			return i
		}
	}
	return end
}

// AsksForHelpOrVersion reports whether args ask for the tool's own help or version (-h, --help,
// -V, --version within OwnArgsEnd). Output asked for by name is never noise, so -q spares it.
func (a *App) AsksForHelpOrVersion(args []string) bool {
	end := a.OwnArgsEnd(args)
	for _, t := range args[:end] {
		switch t {
		case "-h", "--help", "-V", "--version":
			return true
		}
	}
	return false
}

// ScanGlobals reads the global options within the tool's own args, before the command is known:
// short forms and bundles count, and so do globals after the command, matched exactly there.
func (a *App) ScanGlobals(args []string) *Invocation {
	own := args[:a.OwnArgsEnd(args)]
	at := a.CommandIndex(own)
	if at < 0 {
		at = len(own)
	}
	return scan(spec{opts: a.Globals}, own, at)
}

// RewriteListToHelp turns "--list" within the tool's own args into "--help" ("--list" is an
// undocumented synonym), unless the command is one that KeepsList.
func (a *App) RewriteListToHelp(args []string) []string {
	if at := a.CommandIndex(args); at >= 0 {
		if c, ok := a.commandsByName()[args[at]]; ok && c.KeepsList {
			return args
		}
	}
	end := a.OwnArgsEnd(args)
	var out []string
	for i := 0; i < end; i++ {
		if args[i] == "--list" {
			if out == nil {
				out = slices.Clone(args)
			}
			out[i] = "--help"
		}
	}
	if out == nil {
		return args
	}
	return out
}

// RewriteAlias rewrites the command word, when it is a verb alias, into its canonical words.
func (a *App) RewriteAlias(args []string) []string {
	at := a.CommandIndex(args)
	if at < 0 {
		return args
	}
	mapped, ok := a.VerbAliases[args[at]]
	if !ok {
		return args
	}
	out := make([]string, 0, len(args)-1+len(mapped))
	out = append(out, args[:at]...)
	out = append(out, mapped...)
	return append(out, args[at+1:]...)
}

// Run is the whole front door for one argv (already rewritten for the program name): the
// "--list" rewrite, Prepare, the verb-alias rewrite, dispatch, and the no-command screens
// (version, full help, short help).
func (a *App) Run(ctx context.Context, args []string) int {
	args = a.RewriteListToHelp(args)
	if a.Prepare != nil {
		a.Prepare(ctx, a.ScanGlobals(args))
	}
	args = a.RewriteAlias(args)
	if code, ok := a.TryDispatch(ctx, args); ok {
		return code
	}
	if slices.Contains(args, "-V") || slices.Contains(args, "--version") {
		fmt.Fprintln(a.out(), a.Name+" "+a.Version)
		if a.VersionLines != nil && (slices.Contains(args, "-v") || slices.Contains(args, "--verbose")) {
			for _, l := range a.VersionLines() {
				fmt.Fprintln(a.out(), l)
			}
		}
		return ExitOK
	}
	if slices.Contains(args, "-h") || slices.Contains(args, "--help") {
		io.WriteString(a.out(), a.FullHelp(a.outPaint()))
		return ExitOK
	}
	io.WriteString(a.out(), a.ShortHelp(a.outPaint()))
	return ExitOK
}

// TryDispatch runs the command args name and returns its exit code; ok is false when args name no
// command (bare, or only global options).
func (a *App) TryDispatch(ctx context.Context, args []string) (code int, ok bool) {
	at := a.CommandIndex(args)
	if at < 0 {
		return 0, false
	}
	name := args[at]
	r := a.ResolveCommand(name)
	if r.Kind == Ambiguous {
		a.usageError(func(p Painter) string {
			return "'" + p.Paint(RoleHighlight, name) + "' is ambiguous: " + strings.Join(r.Candidates, ", ")
		}, func(p Painter) {
			a.errLine("")
			a.errLine(a.helpHint(p))
		})
		return ExitUsage, true
	}
	if r.Value == nil {
		if a.Unknown != nil {
			if code, handled := a.Unknown(ctx, name, args[at+1:]); handled {
				return code, true
			}
		}
		tip := a.tip(a.Name+" "+name, args[at+1:])
		a.usageError(func(p Painter) string {
			return "unrecognized command '" + p.Paint(RoleHighlight, name) + "'" + tipInRecord(a, tip)
		}, func(p Painter) {
			if !a.tipLine(tip) {
				a.suggest("command", name, a.Commands)
			}
			a.errLine("")
			a.errLine(usage(a.Name, " <COMMAND> [OPTIONS]", p))
			a.errLine("")
			a.errLine(a.helpHint(p))
		})
		return ExitUsage, true
	}
	c := r.Value
	return a.dispatch(ctx, c, a.Name+" "+c.Name, split(nil, args, at)), true
}

// Dispatch runs c, named qualified, against rest (its arguments), descending into subcommands.
func (a *App) Dispatch(ctx context.Context, c *Command, qualified string, rest []string) int {
	return a.dispatch(ctx, c, qualified, splitArgs{rest: rest})
}

// splitArgs are a command's arguments: the globals that came before its name, apart from the
// tokens after it. A non-passthrough command parses them joined.
type splitArgs struct{ leading, rest []string }

func (s splitArgs) joined() []string {
	if len(s.leading) == 0 {
		return s.rest
	}
	return append(slices.Clone(s.leading), s.rest...)
}

func split(leading, args []string, at int) splitArgs {
	carried := slices.Clone(leading)
	for _, t := range args[:at] {
		if t != "--" {
			carried = append(carried, t)
		}
	}
	return splitArgs{leading: carried, rest: args[at+1:]}
}

func (a *App) dispatch(ctx context.Context, c *Command, qualified string, args splitArgs) int {
	if !c.Leaf() {
		rest := args.rest
		at := a.CommandIndex(rest)
		if at < 0 {
			if a.helpRequested(c, args.joined()) {
				io.WriteString(a.out(), RenderHelp(c, qualified, a.Globals, a.outPaint()))
				return ExitOK
			}
			if c.Default != nil {
				return a.dispatch(ctx, c.Default, qualified+" "+c.Default.Name, args)
			}
			io.WriteString(a.out(), RenderHelp(c, qualified, a.Globals, a.outPaint()))
			return ExitUsage
		}
		subName := rest[at]
		r := Resolve(subName, index(c.Subcommands))
		if r.Kind == Ambiguous {
			a.usageError(func(p Painter) string {
				return "subcommand '" + p.Paint(RoleHighlight, subName) + "' is ambiguous: " + strings.Join(r.Candidates, ", ")
			}, func(p Painter) { a.usageTail(c, qualified, p) })
			return ExitUsage
		}
		if r.Value == nil {
			tip := a.tip(qualified+" "+subName, rest[at+1:])
			a.usageError(func(p Painter) string {
				return "unrecognized subcommand '" + p.Paint(RoleHighlight, subName) + "'" + tipInRecord(a, tip)
			}, func(p Painter) {
				if !a.tipLine(tip) {
					a.suggest("subcommand", subName, c.Subcommands)
				}
				a.usageTail(c, qualified, p)
			})
			return ExitUsage
		}
		return a.dispatch(ctx, r.Value, qualified+" "+r.Value.Name, split(args.leading, rest, at))
	}

	// --help wins over validation, so "<cmd> --help" always shows help.
	helpArgs := args.joined()
	if c.Passthrough {
		helpArgs = args.leading
	}
	if a.helpRequested(c, helpArgs) {
		io.WriteString(a.out(), RenderHelp(c, qualified, a.Globals, a.outPaint()))
		if c.HelpFor != nil {
			if more := c.HelpFor(args.joined()); more != "" {
				io.WriteString(a.out(), "\n"+more)
			}
		}
		return ExitOK
	}
	inv, err := a.parseChecked(c, args)
	if err != nil {
		a.printParseError(c, qualified, err)
		return ExitUsage
	}
	inv.Command, inv.Qualified = c, qualified
	if inv.IsSet("version") {
		fmt.Fprintln(a.out(), a.Name+" "+a.Version)
		return ExitOK
	}
	if format := RefusedOutputFormat(c, inv); format != "" {
		a.printRefusedOutput(c, qualified, format)
		return ExitUsage
	}
	if a.Settle != nil {
		if code, done := a.Settle(ctx, inv); done {
			return code
		}
	}
	if c.Run == nil {
		return ExitUsage
	}
	return c.Run(ctx, inv)
}

// withGlobals is c's options plus the globals. A name both declare is a programming error: the
// global would silently replace the command's option.
func (a *App) withGlobals(c *Command) spec {
	own := map[string]bool{}
	for i := range c.Options {
		for _, n := range c.Options[i].Names {
			own[n] = true
		}
	}
	for i := range a.Globals {
		for _, n := range a.Globals[i].Names {
			if own[n] {
				panic(fmt.Sprintf("command '%s' declares option %s, which collides with the global option %s — rename the command's option", c.Name, n, n))
			}
		}
	}
	opts := append(slices.Clone(c.Options), a.Globals...)
	return spec{opts: opts, params: c.Params}
}

// Validate reports the first command option, anywhere in the tree, whose name a global also
// declares.
func (a *App) Validate() error {
	globals := map[string]bool{}
	for i := range a.Globals {
		for _, n := range a.Globals[i].Names {
			globals[n] = true
		}
	}
	var walk func(c *Command, q string) error
	walk = func(c *Command, q string) error {
		for i := range c.Options {
			for _, n := range c.Options[i].Names {
				if globals[n] {
					return fmt.Errorf("`%s` declares %s, which the global options also declare", q, n)
				}
			}
		}
		for _, s := range c.Subcommands {
			if err := walk(s, q+" "+s.Name); err != nil {
				return err
			}
		}
		return nil
	}
	for _, c := range a.Commands {
		if err := walk(c, a.Name+" "+c.Name); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) parseChecked(c *Command, args splitArgs) (*Invocation, error) {
	var inv *Invocation
	var err error
	if c.Passthrough {
		inv, err = a.ParsePassthroughSplit(c, args.leading, args.rest)
	} else {
		inv, err = a.Parser.parse(a.withGlobals(c), args.joined(), false)
	}
	if err != nil {
		return nil, err
	}
	return inv, checkValues(append(slices.Clone(c.Options), a.Globals...), inv)
}

// ParsePassthroughSplit parses a passthrough command: the globals and the command's options from
// leading (the tokens before its name), and from rest only its own options, spelled exactly.
func (a *App) ParsePassthroughSplit(c *Command, leading, rest []string) (*Invocation, error) {
	globals, err := a.Parser.parse(a.withGlobals(c), leading, false)
	if err != nil {
		return nil, err
	}
	own, err := a.Parser.parse(spec{c.Options, c.Params}, rest, true)
	if err != nil {
		return nil, err
	}
	out := newInvocation()
	out.merge(globals)
	out.merge(own)
	return out, nil
}

func checkValues(opts []Opt, inv *Invocation) error {
	for i := range opts {
		o := &opts[i]
		if o.Check == nil {
			continue
		}
		if v, ok := inv.Value(o.Canonical()); ok {
			if msg := o.Check(v); msg != "" {
				return &ParseError{Kind: InvalidValue, Token: v, Msg: msg}
			}
		}
	}
	return nil
}

// RefusedOutputFormat is the -O value inv gives that c does not print, lower case, or "" when
// there is none or c prints it.
func RefusedOutputFormat(c *Command, inv *Invocation) string {
	v, _ := inv.Value(OutputOption)
	f := strings.ToLower(strings.TrimSpace(v))
	if f == "" || slices.Contains(c.Formats(), f) {
		return ""
	}
	return f
}

// helpRequested: "-h" or "--help", or a unique "--" prefix that resolves to the --help option
// among c's options and the globals (an ambiguous prefix is left for the parser to refuse).
func (a *App) helpRequested(c *Command, args []string) bool {
	byName := a.withGlobals(c).byName()
	help := byName["--help"]
	for _, t := range args {
		if t == "--" {
			break
		}
		if t == "-h" || t == "--help" {
			return true
		}
		if help != nil && strings.HasPrefix(t, "--") {
			name, _ := splitInline(t)
			if r := Resolve(name, byName); r.Resolved() && r.Value == help {
				return true
			}
		}
	}
	return false
}

func (a *App) errLine(s string) { io.WriteString(a.err(), s+"\n") }

// usageError is one usage error: msg after "error:" and the tail (usage, tips) on Err, or msg
// alone, unpainted, to UsageRecord.
func (a *App) usageError(msg func(p Painter) string, tail func(p Painter)) {
	if a.UsageRecord != nil {
		a.UsageRecord(msg(Plain))
		return
	}
	p := a.errPaint()
	a.errLine(p.Paint(RoleErrorLabel, "error:") + " " + msg(p))
	tail(p)
}

func (a *App) helpHint(p Painter) string {
	return "For more information, try '" + p.Paint(RoleHelpHint, "--help") + "'"
}

func (a *App) usageTail(c *Command, qualified string, p Painter) {
	a.errLine("")
	a.errLine(usageLine(c, qualified, p))
	a.errLine("")
	a.errLine(a.helpHint(p))
}

// Suggestion is the visible name or alias among cmds closest to typo, when close enough.
func Suggestion(typo string, cmds []*Command) (string, bool) {
	var names []string
	for _, c := range cmds {
		if c.Hidden {
			continue
		}
		names = append(names, c.Name)
		names = append(names, c.Aliases...)
	}
	return Closest(typo, names)
}

// tip is Tip's answer for qualified, "" without one.
func (a *App) tip(qualified string, rest []string) string {
	if a.Tip == nil {
		return ""
	}
	return a.Tip(qualified, rest)
}

// tipLine writes tip under a usage error (its lines under one another), reporting whether there
// was one.
func (a *App) tipLine(tip string) bool {
	if tip == "" {
		return false
	}
	a.errLine("")
	for i, l := range strings.Split(tip, "\n") {
		if i == 0 {
			a.errLine("  tip: " + l)
		} else {
			a.errLine("       " + l)
		}
	}
	return true
}

// tipInRecord is tip as the end of a usage error's record (UsageRecord: no tail is written), ""
// for a person's screen, which says it under the error.
func tipInRecord(a *App, tip string) string {
	if tip == "" || a.UsageRecord == nil {
		return ""
	}
	return "; " + strings.Join(strings.Fields(tip), " ")
}

func (a *App) suggest(noun, typo string, cmds []*Command) {
	if name, ok := Suggestion(typo, cmds); ok {
		a.errLine("")
		a.errLine("  tip: a similar " + noun + " exists: '" + a.errPaint().Paint(RoleSuccess, name) + "'")
	}
}

func (a *App) printParseError(c *Command, qualified string, err error) {
	a.usageError(func(p Painter) string {
		if pe, ok := err.(*ParseError); ok {
			switch pe.Kind {
			case UnknownOption:
				return "unrecognized option '" + p.Paint(RoleHighlight, pe.Token) + "'"
			case MissingRequired:
				return "missing required argument " + p.Paint(RoleHighlight, pe.Token)
			}
		}
		return err.Error()
	}, func(p Painter) { a.usageTail(c, qualified, p) })
}

func (a *App) printRefusedOutput(c *Command, qualified, format string) {
	f := c.Formats()
	prints := f[0] + " only"
	if len(f) > 1 {
		prints = strings.Join(f[:len(f)-1], ", ") + " or " + f[len(f)-1]
	}
	a.usageError(func(p Painter) string {
		return qualified + " has no " + p.Paint(RoleHighlight, "-O "+format) + " output; it prints " + prints
	}, func(p Painter) {
		if format == "json" && slices.Contains(f, "jsonl") {
			// The machine stream is JSON lines (one object per line), never one document.
			a.errLine("")
			a.errLine("  tip: its machine output is JSON lines: '" + p.Paint(RoleSuccess, "-O jsonl") + "'")
		}
		a.usageTail(c, qualified, p)
	})
}
