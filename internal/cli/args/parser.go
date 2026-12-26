package args

import (
	"strings"
)

// Parser parses argv against a command's options and parameters.
type Parser struct {
	// Refuse, when set, sees every short-option token before it is read as a cluster; a non-nil
	// error refuses it. A pack registers one for its runtime's own flags (an "-Xmx2g" that would
	// otherwise bundle as "-X -m x2g").
	Refuse func(tok string) *ParseError
}

// spec is what one parse reads: the options (command plus any globals) and the parameters.
type spec struct {
	opts   []Opt
	params []Param
}

func (s spec) byName() map[string]*Opt {
	m := make(map[string]*Opt)
	for i := range s.opts {
		o := &s.opts[i]
		for _, n := range o.Names {
			m[n] = o
		}
	}
	return m
}

// Parse parses args against c's own options and parameters.
func Parse(c *Command, args []string) (*Invocation, error) {
	return Parser{}.Parse(c, args)
}

// Parse parses args against c's own options and parameters.
func (p Parser) Parse(c *Command, args []string) (*Invocation, error) {
	return p.parse(spec{c.Options, c.Params}, args, false)
}

// ParsePassthrough parses args as a passthrough command does: c's own options match exactly, and
// every other option, and every short option, is positional.
func (p Parser) ParsePassthrough(c *Command, args []string) (*Invocation, error) {
	return p.parse(spec{c.Options, c.Params}, args, true)
}

func (p Parser) parse(s spec, args []string, passthrough bool) (*Invocation, error) {
	byName := s.byName()
	out := newInvocation()
	positionalsOnly := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if positionalsOnly || tok == "-" || !strings.HasPrefix(tok, "-") {
			out.addPositional(tok)
			continue
		}
		if tok == "--" {
			positionalsOnly = true
			out.markEndOfOptions()
			continue
		}
		var err error
		switch {
		case strings.HasPrefix(tok, "--"):
			i, err = parseLong(byName, out, args, i, tok, passthrough)
		case passthrough:
			// A short option after a passthrough command's name is the child tool's.
			out.addPositional(tok)
		default:
			i, err = p.parseShort(byName, out, args, i, tok)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := validate(s, out); err != nil {
		return nil, err
	}
	return out, nil
}

func splitInline(tok string) (name string, inline *string) {
	if eq := strings.IndexByte(tok, '='); eq >= 0 {
		v := tok[eq+1:]
		return tok[:eq], &v
	}
	return tok, nil
}

func parseLong(byName map[string]*Opt, out *Invocation, args []string, i int, tok string, passthrough bool) (int, error) {
	name, inline := splitInline(tok)
	lookup := func(n string) (*Opt, error) {
		if passthrough {
			// Abbreviation would risk eating a flag meant for the child process.
			return byName[n], nil
		}
		r := Resolve(n, byName)
		if r.Kind == Ambiguous {
			return nil, ambiguous(tok, name, r.Candidates)
		}
		return r.Value, nil
	}
	opt, err := lookup(name)
	if err != nil {
		return i, err
	}
	if opt != nil {
		return consume(out, opt, args, i, inline)
	}
	if strings.HasPrefix(name, "--no-") {
		neg, err := lookup("--" + name[len("--no-"):])
		if err != nil {
			return i, err
		}
		if neg != nil && neg.Negatable && !neg.TakesValue {
			on, err := inlineBoolean(name, inline)
			if err != nil {
				return i, err
			}
			out.setFlag(neg.Canonical(), !on)
			return i, nil
		}
	}
	if passthrough {
		out.addPositional(tok)
		return i, nil
	}
	return i, &ParseError{Kind: UnknownOption, Token: tok, Msg: "unrecognized option " + name}
}

func (p Parser) parseShort(byName map[string]*Opt, out *Invocation, args []string, i int, tok string) (int, error) {
	if p.Refuse != nil {
		if err := p.Refuse(tok); err != nil {
			return i, err
		}
	}
	for c := 1; c < len(tok); c++ {
		short := "-" + tok[c:c+1]
		opt := byName[short]
		if opt == nil {
			// A multi-byte letter is reported whole.
			short = "-" + firstRune(tok[c:])
			return i, &ParseError{Kind: UnknownOption, Token: short, Msg: "unrecognized option " + short}
		}
		if opt.TakesValue {
			inline := inlineShort(tok[c+1:])
			return consume(out, opt, args, i, inline)
		}
		out.setFlag(opt.Canonical(), true)
	}
	return i, nil
}

// inlineShort is the value written onto a short option, rest being what follows its letter: -j=4 is
// -j4, as --jobs=4 is --jobs 4. nil when nothing follows.
func inlineShort(rest string) *string {
	if rest == "" {
		return nil
	}
	rest = strings.TrimPrefix(rest, "=")
	return &rest
}

// isNumber reports whether s is digits alone.
func isNumber(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return s
}

func consume(out *Invocation, opt *Opt, args []string, i int, inline *string) (int, error) {
	if !opt.TakesValue {
		on, err := inlineBoolean(opt.lastName(), inline)
		if err != nil {
			return i, err
		}
		out.setFlag(opt.Canonical(), on)
		return i, nil
	}
	consumed := i
	var value string
	switch {
	case inline != nil:
		value = *inline
	case i+1 < len(args) && !looksLikeOption(args[i+1]) && !opt.AttachedOnly:
		value = args[i+1]
		consumed = i + 1
	case i+1 < len(args) && opt.AttachedOnly && isNumber(args[i+1]):
		// A number after an attached option reads as its value and as a positional both: neither
		// is taken.
		name := opt.lastName()
		return i, &ParseError{Kind: MissingValue, Token: opt.Canonical(),
			Msg: "option " + name + " takes its value attached, and " + args[i+1] + " after it could be a positional too\nTry: " + name + "=" + args[i+1]}
	case opt.HasFallback:
		value = opt.Fallback
	default:
		name := opt.lastName()
		msg := "option " + name + " requires a value"
		// A value starting with '-' is never taken from the next token, so name the spelling
		// that carries it.
		if i+1 < len(args) {
			sep := ""
			if strings.HasPrefix(name, "--") {
				sep = "="
			}
			msg += "; write " + name + sep + args[i+1]
		}
		return i, &ParseError{Kind: MissingValue, Token: opt.Canonical(), Msg: msg}
	}
	key := opt.Canonical()
	switch {
	case opt.Split != "":
		for _, part := range strings.Split(value, opt.Split) {
			out.addValue(key, part)
		}
	case opt.Repeatable:
		out.addValue(key, value)
	default:
		out.putValue(key, value)
	}
	return consumed, nil
}

// ParseBool reads a boolean as jk reads every boolean: true/false, yes/no, on/off, 1/0, any case,
// surrounding space ignored.
func ParseBool(raw string) (value, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	}
	return false, false
}

// inlineBoolean is the state "--flag" or "--flag=<inline>" asks for.
func inlineBoolean(name string, inline *string) (bool, error) {
	if inline == nil {
		return true, nil
	}
	if v, ok := ParseBool(*inline); ok {
		return v, nil
	}
	return false, &ParseError{
		Kind:  UnexpectedValue,
		Token: name + "=" + *inline,
		Msg:   "option " + name + " takes no value; write " + name + " or " + name + "=true|false",
	}
}

func ambiguous(tok, name string, candidates []string) error {
	return &ParseError{
		Kind:  AmbiguousOption,
		Token: tok,
		Msg:   "option " + name + " is ambiguous: " + strings.Join(candidates, ", "),
	}
}

// looksLikeOption: "-" alone is a value (the stdin convention); "-x" and "--x" are options.
func looksLikeOption(tok string) bool { return len(tok) > 1 && tok[0] == '-' }

func validate(s spec, in *Invocation) error {
	for i := range s.opts {
		o := &s.opts[i]
		if o.Required && !in.Has(o.Canonical()) {
			return &ParseError{Kind: MissingRequired, Token: o.lastName(), Msg: "missing required option " + o.lastName()}
		}
	}
	given := len(in.positionals)
	lo, hi := 0, 0
	for _, p := range s.params {
		lo += p.Arity.Min
		hi += p.Arity.Max
		if hi > Unbounded || hi < 0 {
			hi = Unbounded
		}
	}
	if given < lo {
		name := "argument"
		for _, p := range s.params {
			if p.Arity.Required() {
				name = p.Name
				break
			}
		}
		return &ParseError{Kind: MissingRequired, Token: name, Msg: "missing required argument <" + name + ">"}
	}
	if given > hi {
		extra := in.positionals[hi]
		return &ParseError{Kind: TooManyArgs, Token: extra, Msg: "unexpected extra argument: " + extra}
	}
	return nil
}

// Scan reads the options of c that appear in args before the command that owns the rest is
// known: every token the table does not own is skipped, a value missing at the end is dropped, and
// nothing fails. Long names match exactly from index abbreviateBefore on, and may be abbreviated
// before it. A short cluster is read until its first letter the table does not own. A literal
// "--" ends the scan.
func Scan(c *Command, args []string, abbreviateBefore int) *Invocation {
	return scan(spec{c.Options, c.Params}, args, abbreviateBefore)
}

func scan(s spec, args []string, abbreviateBefore int) *Invocation {
	byName := s.byName()
	out := newInvocation()
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			break
		}
		if !looksLikeOption(tok) {
			continue
		}
		if strings.HasPrefix(tok, "--") {
			i = scanLong(byName, out, args, i, tok, i < abbreviateBefore)
		} else {
			i = scanShort(byName, out, args, i, tok)
		}
	}
	return out
}

func scanLong(byName map[string]*Opt, out *Invocation, args []string, i int, tok string, abbreviate bool) int {
	name, inline := splitInline(tok)
	lookup := func(n string) *Opt {
		if abbreviate {
			return Resolve(n, byName).Value
		}
		return byName[n]
	}
	if opt := lookup(name); opt != nil {
		if next, err := consume(out, opt, args, i, inline); err == nil {
			return next
		}
		return i
	}
	if strings.HasPrefix(name, "--no-") {
		neg := lookup("--" + name[len("--no-"):])
		if neg != nil && neg.Negatable && !neg.TakesValue {
			if on, err := inlineBoolean(name, inline); err == nil {
				out.setFlag(neg.Canonical(), !on)
			}
		}
	}
	return i
}

func scanShort(byName map[string]*Opt, out *Invocation, args []string, i int, tok string) int {
	for c := 1; c < len(tok); c++ {
		opt := byName["-"+tok[c:c+1]]
		if opt == nil {
			return i
		}
		if opt.TakesValue {
			inline := inlineShort(tok[c+1:])
			if next, err := consume(out, opt, args, i, inline); err == nil {
				return next
			}
			return i
		}
		out.setFlag(opt.Canonical(), true)
	}
	return i
}
