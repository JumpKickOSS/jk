package toolchain

import (
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/protocol"
)

// Comparison operators of a Requirement.
const (
	OpPrefix = ""   // a bare version: the versions it is a prefix of (softened to its level unless exact)
	OpEq     = "="  // numerically equal (and the same pre-release tag)
	OpGt     = ">"  //
	OpGe     = ">=" //
	OpLt     = "<"  //
	OpLe     = "<=" //
)

// Comparator is one version test.
type Comparator struct {
	Op string
	V  Version
}

func (c Comparator) String() string { return c.Op + c.V.String() }

// Requirement is what a member asks of one toolchain kind, in a grammar generic enough for every
// kind:
//
//	""                    anything (the kind's default)
//	25, 1.27, 25.0.4.1    a version line: a prefix of the version
//	temurin-25            a vendor and a line (also SDKMAN order: 25.0.4-graalce)
//	temurin               a vendor alone
//	lts, latest           a channel the catalog defines ("latest" is built in)
//	>=22 <25              comparators, space- or comma-separated, all of which hold
//	>=1.24 || 1.22        alternatives
//	=temurin-25.0.4.1     a leading "=" makes the whole request exact
//
// By default a requirement is soft: a vendor and a bare version only rank installs, and a bare
// version binds no more than its level (the descriptor's LevelRule: a floor, or the same line).
// Comparators always bind. An exact requirement (leading "=" or the caller's opt-in) binds the
// vendor and the bare version as written.
type Requirement struct {
	Raw     string
	Vendor  string
	Channel string
	Any     [][]Comparator // alternatives, each a conjunction; empty: no version test
	Exact   bool
}

// LevelRule says how a soft request for a version line is satisfied by other lines: Components
// leading numbers name a level (default 1), and Compat is "floor" (any level at or above the
// requested one may serve it; the default) or "same" (only the requested level).
type LevelRule = protocol.ToolchainLevel

// Level compatibility modes.
const (
	CompatFloor = "floor"
	CompatSame  = "same"
)

func levelComponents(l LevelRule) int {
	if l.Components <= 0 {
		return 1
	}
	return l.Components
}

// ChannelLatest is the channel every kind has: the newest stable release.
const ChannelLatest = "latest"

// ParseRequirement parses a request. channels are the words the kind's descriptor treats as
// channels rather than vendors ("lts", "stable"); "latest" is always one.
func ParseRequirement(s string, channels []string) (Requirement, error) {
	r := Requirement{Raw: strings.TrimSpace(s)}
	t := r.Raw
	if strings.HasPrefix(t, "=") && !strings.HasPrefix(t, "==") {
		r.Exact = true
		t = strings.TrimSpace(t[1:])
		if t == "" {
			return r, fmt.Errorf("toolchain: request %q names nothing to pin", s)
		}
	}
	if t == "" {
		return r, nil
	}
	if strings.ContainsAny(t, "<>|, ") || strings.HasPrefix(t, "==") || (!r.Exact && strings.HasPrefix(t, "=")) {
		return parseRange(r, t, channels)
	}
	return parseSimple(r, t, channels, s)
}

// MustRequirement parses a requirement and panics on error. For literals in tests and tables.
func MustRequirement(s string, channels ...string) Requirement {
	r, err := ParseRequirement(s, channels)
	if err != nil {
		panic(err)
	}
	return r
}

func isChannel(w string, channels []string) bool {
	return w == ChannelLatest || slices.Contains(channels, w)
}

func parseSimple(r Requirement, t string, channels []string, orig string) (Requirement, error) {
	tok := strings.Split(t, "-")
	at := -1
	for i, x := range tok {
		if x != "" && (isDigit(x[0]) || (len(x) > 1 && (x[0] == 'v' || x[0] == 'V') && isDigit(x[1]))) {
			at = i
			break
		}
	}
	if at < 0 {
		words := tok
		if last := strings.ToLower(tok[len(tok)-1]); isChannel(last, channels) {
			r.Channel = last
			words = tok[:len(tok)-1]
		}
		r.Vendor = strings.ToLower(strings.Join(words, "-"))
		if r.Vendor == "" && r.Channel == "" {
			return r, fmt.Errorf("toolchain: request %q is empty", orig)
		}
		return r, nil
	}
	end := at + 1
	for end < len(tok) && tok[end] != "" && (isDigit(tok[end][0]) || isPreTag(tok[end])) {
		end++
	}
	vs := strings.Join(tok[at:end], "-")
	v, err := ParseVersion(vs)
	if err != nil {
		return r, err
	}
	vendor := strings.Join(tok[:at], "-")
	if vendor == "" {
		vendor = strings.Join(tok[end:], "-") // SDKMAN order: 25.2.4-graalce
	} else if end < len(tok) {
		return r, fmt.Errorf("toolchain: request %q: text after the version", orig)
	}
	r.Vendor = strings.ToLower(vendor)
	r.Any = [][]Comparator{{{Op: OpPrefix, V: v}}}
	return r, nil
}

func parseRange(r Requirement, t string, channels []string) (Requirement, error) {
	for alt := range strings.SplitSeq(t, "||") {
		fields := strings.FieldsFunc(alt, func(c rune) bool { return c == ' ' || c == ',' || c == '\t' })
		var group []Comparator
		for i := 0; i < len(fields); i++ {
			f := fields[i]
			op := ""
			for _, o := range []string{">=", "<=", "==", ">", "<", "="} {
				if strings.HasPrefix(f, o) {
					op = o
					break
				}
			}
			rest := f[len(op):]
			if rest == "" && op != "" && i+1 < len(fields) { // ">= 22"
				i++
				rest = fields[i]
			}
			if op == "==" {
				op = OpEq
			}
			if op == "" && rest != "" && !isDigit(rest[0]) && !(len(rest) > 1 && (rest[0] == 'v' || rest[0] == 'V') && isDigit(rest[1])) {
				w := strings.ToLower(rest)
				switch {
				case isChannel(w, channels) && r.Channel == "":
					r.Channel = w
				case r.Vendor == "" && len(r.Any) == 0 && len(group) == 0:
					r.Vendor = w
				default:
					return r, fmt.Errorf("toolchain: request %q: unexpected %q", r.Raw, f)
				}
				continue
			}
			v, err := ParseVersion(rest)
			if err != nil {
				return r, fmt.Errorf("toolchain: request %q: %w", r.Raw, err)
			}
			group = append(group, Comparator{Op: op, V: v})
		}
		if len(group) == 0 {
			if len(r.Any) == 0 && (r.Vendor != "" || r.Channel != "") && !strings.Contains(t, "||") {
				continue
			}
			return r, fmt.Errorf("toolchain: request %q has an empty alternative", r.Raw)
		}
		r.Any = append(r.Any, group)
	}
	return r, nil
}

// IsZero reports whether the requirement asks for nothing in particular.
func (r Requirement) IsZero() bool {
	return r.Vendor == "" && r.Channel == "" && len(r.Any) == 0
}

// String is the request as written.
func (r Requirement) String() string { return r.Raw }

// Line is the version line a simple request names (25 of temurin-25), or the zero Version.
func (r Requirement) Line() Version {
	if len(r.Any) == 1 && len(r.Any[0]) == 1 && r.Any[0][0].Op == OpPrefix {
		return r.Any[0][0].V
	}
	return Version{}
}

func (r Requirement) mentionsPre() bool {
	for _, g := range r.Any {
		for _, c := range g {
			if c.V.Prerelease() {
				return true
			}
		}
	}
	return false
}

// Candidate is what a requirement is matched against.
type Candidate struct {
	Version  Version
	Vendor   string
	Channels []string
}

// Satisfied reports whether c meets r. exact makes the request exact whatever r says; rule is the
// kind's level rule. Pre-releases satisfy only a request that names one, or when allowPre.
func (r Requirement) Satisfied(c Candidate, exact bool, rule LevelRule, allowPre bool) bool {
	exact = exact || r.Exact
	if c.Version.Prerelease() && !allowPre && !r.mentionsPre() {
		return false
	}
	if exact && r.Vendor != "" && !strings.EqualFold(r.Vendor, c.Vendor) {
		return false
	}
	if r.Channel != "" && r.Channel != ChannelLatest && len(r.Any) == 0 && !slices.Contains(c.Channels, r.Channel) {
		return false
	}
	if len(r.Any) == 0 {
		return true
	}
	for _, g := range r.Any {
		if groupHolds(g, c.Version, exact, rule) {
			return true
		}
	}
	return false
}

func groupHolds(g []Comparator, v Version, exact bool, rule LevelRule) bool {
	for _, c := range g {
		if !c.holds(v, exact, rule) {
			return false
		}
	}
	return true
}

func (c Comparator) holds(v Version, exact bool, rule LevelRule) bool {
	switch c.Op {
	case OpPrefix:
		if exact {
			return v.HasPrefix(c.V)
		}
		n := min(levelComponents(rule), max(c.V.Components(), 1))
		lvl := c.V.Level(n)
		if rule.Compat == CompatSame {
			return v.HasPrefix(lvl)
		}
		return v.Level(n).CompareNums(lvl) >= 0
	case OpEq:
		return v.CompareNums(c.V) == 0 && v.pre == c.V.pre && (c.V.build == "" || v.build == c.V.build)
	case OpGt:
		return v.Compare(c.V) > 0
	case OpGe:
		return v.Compare(c.V) >= 0
	case OpLt:
		return v.Compare(c.V) < 0
	case OpLe:
		return v.Compare(c.V) <= 0
	}
	return false
}

// prefers ranks how closely c matches what r names, among installs that satisfy it: 4 the vendor
// and the line as written, 3 the vendor on another line, 2 the line from another vendor, 1 the
// line when no vendor was named, 0 neither.
func (r Requirement) prefers(c Candidate) int {
	line := r.Line()
	lineOK := !line.IsZero() && c.Version.HasPrefix(line)
	vendorOK := r.Vendor != "" && strings.EqualFold(r.Vendor, c.Vendor)
	switch {
	case lineOK && vendorOK:
		return 4
	case vendorOK:
		return 3
	case lineOK && r.Vendor != "":
		return 2
	case lineOK:
		return 1
	}
	return 0
}

// withLine returns r with its version test replaced by the line v (a resolved channel).
func (r Requirement) withLine(v Version) Requirement {
	r.Any = [][]Comparator{{{Op: OpPrefix, V: v}}}
	return r
}
