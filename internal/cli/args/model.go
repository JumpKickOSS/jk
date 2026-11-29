package args

import (
	"context"
	"strings"
)

// Exit codes the dispatcher itself returns.
const (
	ExitOK    = 0
	ExitUsage = 64 // EX_USAGE: the command line itself was wrong
)

// Unbounded is the Max of a variadic Arity.
const Unbounded = 1<<31 - 1

// Arity is how many values a positional parameter accepts.
type Arity struct{ Min, Max int }

// The arities commands use.
var (
	ZeroOrOne  = Arity{0, 1}
	One        = Arity{1, 1}
	OneOrMore  = Arity{1, Unbounded}
	ZeroOrMore = Arity{0, Unbounded}
)

// Required reports whether at least one value must be given.
func (a Arity) Required() bool { return a.Min > 0 }

// Variadic reports whether more than one value is accepted.
func (a Arity) Variadic() bool { return a.Max > 1 }

// Complete names what a shell should offer for a value. Empty means nothing in particular.
type Complete string

// Completion kinds a shell script knows how to offer.
const (
	CompleteNone Complete = ""
	CompleteFile Complete = "file"
	CompleteDir  Complete = "dir"
)

// Opt is one option, declared as data. Build with Flag or Value and the chained tweaks.
type Opt struct {
	// Names are the primary names shown in help, e.g. "-q", "--quiet". The longest "--" name is
	// canonical.
	Names []string
	// Aliases are accepted by the parser but never shown.
	Aliases []string
	// Label is the value's label in help, e.g. "<FILE>"; empty for a flag.
	Label string
	// Help is the description (first line shown in option rows).
	Help       string
	TakesValue bool
	Repeatable bool
	// Split, when non-empty, splits one value into many (implies Repeatable).
	Split     string
	Hidden    bool
	Negatable bool
	Required  bool
	// HasFallback makes the value optional: present without a value yields Fallback.
	HasFallback bool
	Fallback    string
	// Check, when set, validates the option's value after the parse; a non-empty return is the
	// whole usage-error message.
	Check func(value string) string
	// Choices are the values a shell offers; Complete is what else it offers.
	Choices  []string
	Complete Complete
}

// Flag declares a boolean option.
func Flag(help string, names ...string) Opt {
	return Opt{Names: names, Help: help}
}

// Value declares a value-taking option.
func Value(label, help string, names ...string) Opt {
	return Opt{Names: names, Label: label, Help: help, TakesValue: true}
}

// Hide omits the option from help and completion.
func (o Opt) Hide() Opt { o.Hidden = true; return o }

// Require makes the option mandatory.
func (o Opt) Require() Opt { o.Required = true; return o }

// Negate accepts "--no-<name>" as well.
func (o Opt) Negate() Opt { o.Negatable = true; return o }

// Repeat collects every occurrence.
func (o Opt) Repeat() Opt { o.Repeatable = true; return o }

// SplitOn splits each value on delim.
func (o Opt) SplitOn(delim string) Opt { o.Repeatable = true; o.Split = delim; return o }

// WithFallback makes the value optional.
func (o Opt) WithFallback(v string) Opt { o.HasFallback = true; o.Fallback = v; return o }

// Alias adds hidden names.
func (o Opt) Alias(names ...string) Opt {
	o.Aliases = append(append([]string(nil), o.Aliases...), names...)
	return o
}

// Validate sets the value check.
func (o Opt) Validate(check func(string) string) Opt { o.Check = check; return o }

// AllNames is the primary names then the aliases.
func (o *Opt) AllNames() []string {
	out := make([]string, 0, len(o.Names)+len(o.Aliases))
	return append(append(out, o.Names...), o.Aliases...)
}

// Canonical is the key the option's values are stored under: the longest primary "--" name (else
// the last name) without its dashes.
func (o *Opt) Canonical() string {
	best := o.Names[len(o.Names)-1]
	for _, n := range o.Names {
		if strings.HasPrefix(n, "--") && len(n) > len(best) {
			best = n
		}
	}
	if strings.HasPrefix(best, "--") {
		return best[2:]
	}
	return strings.TrimPrefix(best, "-")
}

// lastName is the name error messages use.
func (o *Opt) lastName() string { return o.Names[len(o.Names)-1] }

// Param is one positional parameter.
type Param struct {
	Name     string
	Help     string
	Arity    Arity
	Hidden   bool
	Choices  []string
	Complete Complete
}

// label is "<name>" when required, else "[name]".
func (p Param) label() string {
	if p.Arity.Required() {
		return "<" + p.Name + ">"
	}
	return "[" + p.Name + "]"
}

// Handler runs a parsed command and returns the process exit code.
type Handler func(ctx context.Context, inv *Invocation) int

// Command is a command or a group of subcommands, declared as data.
type Command struct {
	Name string
	// Aliases are hidden names, exact- and prefix-matchable like Name.
	Aliases []string
	// Help is the description; its first line is the row in command lists.
	Help    string
	Options []Opt
	Params  []Param
	// Subcommands make this a group. A group's Run is never called.
	Subcommands []*Command
	// Default is the subcommand a bare group runs; nil prints the group's help (exit 64).
	Default *Command
	Hidden  bool
	// Passthrough commands own only their own options, spelled exactly, after their name; every
	// other token is positional, and the globals are read only before the name.
	Passthrough bool
	// OutputFormats are the -O values the command accepts, lower case; nil means text only.
	OutputFormats []string
	// KeepsList exempts the command from the "--list" means "--help" rewrite.
	KeepsList bool
	// HelpFor adds argument-dependent help after the command's own; empty for none.
	HelpFor func(args []string) string
	Run     Handler
}

// Leaf reports whether the command has no subcommands.
func (c *Command) Leaf() bool { return len(c.Subcommands) == 0 }

// Formats is OutputFormats, defaulting to text only.
func (c *Command) Formats() []string {
	if len(c.OutputFormats) == 0 {
		return []string{"text"}
	}
	return c.OutputFormats
}

// firstLine is the first line of the description.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// descLines splits a description into lines; empty for none.
func descLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
