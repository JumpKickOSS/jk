package args

import "maps"

// Invocation is a parsed argument vector: option values and flag states keyed by each option's
// canonical name, and the positionals.
type Invocation struct {
	values      map[string][]string
	flags       map[string]bool
	positionals []string
	// beforeEnd is how many positionals came before "--"; -1 when there was none.
	beforeEnd int

	// Command is the command that was parsed, and Qualified its full name ("jk engine stop").
	// Set by the dispatcher; nil and empty for a bare parse.
	Command   *Command
	Qualified string
}

func newInvocation() *Invocation {
	return &Invocation{values: map[string][]string{}, flags: map[string]bool{}, beforeEnd: -1}
}

// Has reports whether a flag (either form) or a value option was given.
func (in *Invocation) Has(name string) bool {
	_, f := in.flags[name]
	_, v := in.values[name]
	return f || v
}

// Flag is a flag's state and whether it was given at all.
func (in *Invocation) Flag(name string) (state, given bool) {
	state, given = in.flags[name]
	return state, given
}

// IsSet is a flag's state, false when absent.
func (in *Invocation) IsSet(name string) bool { return in.flags[name] }

// Value is the first value of a value option.
func (in *Invocation) Value(name string) (string, bool) {
	v := in.values[name]
	if len(v) == 0 {
		return "", false
	}
	return v[0], true
}

// Values is every value of a repeatable or split option.
func (in *Invocation) Values(name string) []string { return in.values[name] }

// Positionals are the positional arguments, in order.
func (in *Invocation) Positionals() []string { return in.positionals }

// PositionalsBeforeEndOfOptions is how many positionals came before "--"; all of them when there
// was none.
func (in *Invocation) PositionalsBeforeEndOfOptions() int {
	if in.beforeEnd < 0 {
		return len(in.positionals)
	}
	return in.beforeEnd
}

// Without is a copy with name absent.
func (in *Invocation) Without(name string) *Invocation {
	out := in.clone()
	delete(out.values, name)
	delete(out.flags, name)
	return out
}

// WithValue is a copy with the value option name set to value alone.
func (in *Invocation) WithValue(name, value string) *Invocation {
	out := in.clone()
	out.values[name] = []string{value}
	return out
}

func (in *Invocation) clone() *Invocation {
	out := *in
	out.values = make(map[string][]string, len(in.values))
	for k, v := range in.values {
		out.values[k] = append([]string(nil), v...)
	}
	out.flags = maps.Clone(in.flags)
	out.positionals = append([]string(nil), in.positionals...)
	return &out
}

// merge lays other over in: its flags and values replace, its positionals append.
func (in *Invocation) merge(other *Invocation) {
	for k, v := range other.values {
		in.values[k] = append([]string(nil), v...)
	}
	maps.Copy(in.flags, other.flags)
	if in.beforeEnd < 0 && other.beforeEnd >= 0 {
		in.beforeEnd = len(in.positionals) + other.beforeEnd
	}
	in.positionals = append(in.positionals, other.positionals...)
}

func (in *Invocation) setFlag(name string, state bool) { in.flags[name] = state }
func (in *Invocation) addValue(name, v string)         { in.values[name] = append(in.values[name], v) }
func (in *Invocation) putValue(name, v string)         { in.values[name] = []string{v} }
func (in *Invocation) addPositional(v string)          { in.positionals = append(in.positionals, v) }
func (in *Invocation) markEndOfOptions() {
	if in.beforeEnd < 0 {
		in.beforeEnd = len(in.positionals)
	}
}
