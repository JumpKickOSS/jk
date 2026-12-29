package action

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"jumpkick.build/jk/internal/cas"
)

// Key names one action: the SHA-256 of its canonical key material. Its text form is 64
// lowercase hex digits.
type Key [32]byte

// ParseKey reads 64 hex digits as a key.
func ParseKey(s string) (Key, error) {
	d, err := cas.ParseDigest(s)
	if err != nil {
		return Key{}, fmt.Errorf("action key: %w", err)
	}
	return Key(d), nil
}

func (k Key) String() string { return hex.EncodeToString(k[:]) }

// IsZero reports whether k is the zero key, which no builder produces.
func (k Key) IsZero() bool { return k == Key{} }

// MarshalText implements encoding.TextMarshaler.
func (k Key) MarshalText() ([]byte, error) { return []byte(k.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (k *Key) UnmarshalText(b []byte) error {
	p, err := ParseKey(string(b))
	if err == nil {
		*k = p
	}
	return err
}

// Toolchain names one toolchain as every key and record spells it:
// toolchain:<kind>:<identity>. The kind is a lower-case word a pack owns (a compiler family, a
// runtime); the identity is whatever makes two installs the same toolchain to that pack (vendor,
// full version with build, a content digest), never an install path or the host it runs on.
type Toolchain struct {
	Kind     string
	Identity string
}

const toolchainPrefix = "toolchain:"

// ParseToolchain reads toolchain:<kind>:<identity>.
func ParseToolchain(s string) (Toolchain, error) {
	rest, ok := strings.CutPrefix(s, toolchainPrefix)
	if !ok {
		return Toolchain{}, fmt.Errorf("toolchain %q: does not start with %q", s, toolchainPrefix)
	}
	kind, identity, ok := strings.Cut(rest, ":")
	if !ok {
		return Toolchain{}, fmt.Errorf("toolchain %q: no identity", s)
	}
	t := Toolchain{Kind: kind, Identity: identity}
	return t, t.Validate()
}

// Validate checks the kind's shape and that the identity is one non-empty word.
func (t Toolchain) Validate() error {
	if !isNamespace(t.Kind) {
		return fmt.Errorf("toolchain kind %q: want a lower-case word [a-z][a-z0-9-]*", t.Kind)
	}
	if !isWord(t.Identity) {
		return fmt.Errorf("toolchain %q identity %q: want one word with no space or control character", t.Kind, t.Identity)
	}
	return nil
}

func (t Toolchain) String() string { return toolchainPrefix + t.Kind + ":" + t.Identity }

// HostPlatform is this host as a record's HOST and a lookup's platform spell it:
// <os>-<arch>, with os one of linux, macos, windows (else GOOS) and arch x86_64 or aarch64
// (else GOARCH).
func HostPlatform() string { return Platform(runtime.GOOS, runtime.GOARCH) }

// Platform spells a Go GOOS and GOARCH as a platform.
func Platform(goos, goarch string) string {
	switch goos {
	case "darwin":
		goos = "macos"
	}
	switch goarch {
	case "amd64":
		goarch = "x86_64"
	case "arm64":
		goarch = "aarch64"
	}
	return goos + "-" + goarch
}

// Spec is everything one action is keyed by, as a KeyBuilder assembled it, plus what a record
// says about the run beside its key. The cache writes a record's header from the same Spec that
// computed its key, so the record cannot drift from what was hashed.
type Spec struct {
	Key Key

	// Task names the step's pointer: the record LastFor finds. Keyed when set.
	Task string
	// Kind is the open, namespaced step kind (java:compile, go:link). Always keyed.
	Kind string
	// Producer is the version of the tool and rules that made the outputs. Keyed.
	Producer string
	// Toolchains the action ran, sorted. Keyed.
	Toolchains []Toolchain
	// Target is the platform the outputs are for, for an action whose outputs depend on it;
	// empty for outputs that run anywhere. Keyed when set, so it splits keys only where it must.
	Target string

	// Inputs are the keyed tokens in record spelling (name to value), for explain to diff.
	Inputs map[string]string
	// Env holds each environment variable the action read: name to the digest of its value, or
	// EnvUnset. The values themselves are never kept.
	Env map[string]string

	// Material is the canonical text that was hashed, one token per line.
	Material []string

	// Not keyed: what the run said, how long it took, and tokens its consumers key on.
	Said     []string
	Wall     int64 // milliseconds; negative when unknown
	Derived  map[string]string
	HostOnly bool // the key holds a value only this host keys alike: never shared
	ReadsOf  Key  // the stable key whose read set this key was made over (WithReads); zero otherwise
}

// EnvUnset is the value Spec.Env holds for a variable the action looked up and found unset,
// which keys differently from one set to the empty string.
const EnvUnset = "unset"

// KeyBuilder assembles an action key from ordered, named tokens. Nothing in it knows a
// language: a pack supplies the kind, its producer version, its toolchains and its inputs.
//
// Canonical material, in this order, one escaped token per line:
//
//	jk-action-key 1 record <Format>    the record format, so a jk of another never meets these keys
//	task=<task>                         when set
//	kind=<kind>
//	producer=<producer>
//	toolchain=<toolchain>               each, sorted
//	target=<platform>                   when set
//	in=<role>:<name>=<digest>           sorted by role, then name
//	value=<name>=<value>                sorted by name
//	list=<name>[<i>]=<item>             lists sorted by name, items in the order given
//	arg[<i>]=<arg>                      in the order given
//	env=<name>=<sha256(value)>|unset    sorted by name
//
// Sets are sorted so the order a caller adds them in never moves a key; lists and arguments keep
// their order because it changes what a tool does. Every field is percent-escaped (%, =, :, [,
// ], CR, LF) so no two token lists share material. A name added twice is an error.
type KeyBuilder struct {
	spec       Spec
	inputs     map[string]string // "<role>:<name>" -> digest
	values     map[string]string
	lists      map[string][]string
	args       []string
	env        map[string]string
	toolchains map[Toolchain]bool
	sealer     func(name, value string) string
	err        error
}

// NewKey starts a key for an action of the given kind.
func NewKey(kind string) *KeyBuilder {
	b := &KeyBuilder{
		inputs:     map[string]string{},
		values:     map[string]string{},
		lists:      map[string][]string{},
		env:        map[string]string{},
		toolchains: map[Toolchain]bool{},
		sealer:     plainEnvDigest,
	}
	b.spec.Kind = kind
	if !isWord(kind) {
		b.fail(fmt.Errorf("kind %q: want one word", kind))
	}
	return b
}

func plainEnvDigest(_, value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (b *KeyBuilder) fail(err error) {
	if b.err == nil {
		b.err = err
	}
}

// Task sets the step's task id, which names its pointer and is keyed. It holds its member's folder,
// so there may be spaces in it.
func (b *KeyBuilder) Task(id string) *KeyBuilder {
	if !isTask(id) {
		b.fail(fmt.Errorf("task %q: want a name with no control character", id))
	}
	b.spec.Task = id
	return b
}

// Producer sets the version of the tool and the rules that make the outputs.
func (b *KeyBuilder) Producer(version string) *KeyBuilder {
	if !isWord(version) {
		b.fail(fmt.Errorf("producer %q: want one word", version))
	}
	b.spec.Producer = version
	return b
}

// Toolchain adds a toolchain the action runs.
func (b *KeyBuilder) Toolchain(t Toolchain) *KeyBuilder {
	if err := t.Validate(); err != nil {
		b.fail(err)
	}
	if b.toolchains[t] {
		b.fail(fmt.Errorf("toolchain %s added twice", t))
	}
	b.toolchains[t] = true
	return b
}

// Target makes the platform the outputs are for a dimension of the key. Only an action whose
// outputs depend on the platform declares one.
func (b *KeyBuilder) Target(platform string) *KeyBuilder {
	if !isWord(platform) {
		b.fail(fmt.Errorf("target %q: want one word", platform))
	}
	b.spec.Target = platform
	return b
}

// Input adds a content input under a role (source, interface, content, payload, or a pack's own
// word) and a name that is stable across checkouts (a module-relative path, never an absolute
// one).
func (b *KeyBuilder) Input(role, name string, d cas.Digest) *KeyBuilder {
	return b.InputToken(role, name, d.String())
}

// InputToken adds an input valued by a token that is not a blob digest: an interface token, a
// tree hash in another spelling.
func (b *KeyBuilder) InputToken(role, name, token string) *KeyBuilder {
	if role == "" || name == "" {
		b.fail(errors.New("input needs a role and a name"))
	}
	if role == "value" || role == "list" || role == "arg" {
		b.fail(fmt.Errorf("input role %q is reserved for the record spelling of values, lists and arguments", role))
	}
	k := escape(role) + ":" + escape(name)
	if _, dup := b.inputs[k]; dup {
		b.fail(fmt.Errorf("input %s:%s added twice", role, name))
	}
	b.inputs[k] = token
	return b
}

// Value adds a named setting (a language level, an option set, a flag).
func (b *KeyBuilder) Value(name, value string) *KeyBuilder {
	if name == "" {
		b.fail(errors.New("value needs a name"))
	}
	if _, dup := b.values[name]; dup {
		b.fail(fmt.Errorf("value %s added twice", name))
	}
	b.values[name] = value
	return b
}

// List adds a named ordered list whose order matters (a search path).
func (b *KeyBuilder) List(name string, items ...string) *KeyBuilder {
	if name == "" {
		b.fail(errors.New("list needs a name"))
	}
	if _, dup := b.lists[name]; dup {
		b.fail(fmt.Errorf("list %s added twice", name))
	}
	b.lists[name] = slices.Clone(items)
	if b.lists[name] == nil {
		b.lists[name] = []string{}
	}
	return b
}

// Args appends arguments, in order. Arguments must already be free of machine paths.
func (b *KeyBuilder) Args(args ...string) *KeyBuilder {
	b.args = append(b.args, args...)
	return b
}

// Env adds an environment variable the action actually read, with the value it read. Only the
// value's digest enters the key and the record.
func (b *KeyBuilder) Env(name, value string) *KeyBuilder {
	return b.envToken(name, b.sealer(name, value))
}

// EnvUnset adds a variable the action looked up and found unset.
func (b *KeyBuilder) EnvUnset(name string) *KeyBuilder { return b.envToken(name, EnvUnset) }

func (b *KeyBuilder) envToken(name, token string) *KeyBuilder {
	if !IsEnvName(name) {
		b.fail(fmt.Errorf("env name %q: not a variable name", name))
	}
	if _, dup := b.env[name]; dup {
		b.fail(fmt.Errorf("env %s added twice", name))
	}
	b.env[name] = token
	return b
}

// SealEnv replaces how environment values are digested (a plain SHA-256 by default), for a
// caller that keys values under a secret so a short value cannot be recovered from its digest.
// Call it before Env.
func (b *KeyBuilder) SealEnv(seal func(name, value string) string) *KeyBuilder {
	b.sealer = seal
	return b
}

// HostOnly marks the key as one no other machine may see (Spec.HostOnly): what it is made of
// holds a secret, so neither the result nor the key is offered to a shared store.
func (b *KeyBuilder) HostOnly() *KeyBuilder {
	b.spec.HostOnly = true
	return b
}

// Build computes the key and returns the Spec.
func (b *KeyBuilder) Build() (Spec, error) {
	if b.err != nil {
		return Spec{}, b.err
	}
	s := b.spec
	s.Wall = -1
	s.Inputs = map[string]string{}
	s.Env = map[string]string{}
	// The record format keys too: two jk versions of different formats sharing one home (a CI
	// running the release a project's form chose beside the installed one) each find only records
	// they read, instead of discarding the other's and rebuilding in turn.
	lines := []string{"jk-action-key 1 record " + strconv.Itoa(Format)}
	add := func(name, value string) { lines = append(lines, name+"="+value) }
	if s.Task != "" {
		add("task", escape(s.Task))
	}
	add("kind", escape(s.Kind))
	add("producer", escape(s.Producer))
	for t := range b.toolchains {
		s.Toolchains = append(s.Toolchains, t)
	}
	slices.SortFunc(s.Toolchains, func(a, c Toolchain) int { return strings.Compare(a.String(), c.String()) })
	for _, t := range s.Toolchains {
		add("toolchain", escape(t.String()))
	}
	if s.Target != "" {
		add("target", escape(s.Target))
	}
	for _, k := range slices.Sorted(maps.Keys(b.inputs)) {
		add("in", k+"="+escape(b.inputs[k]))
		s.Inputs[unescape(k)] = b.inputs[k]
	}
	for _, k := range slices.Sorted(maps.Keys(b.values)) {
		add("value", escape(k)+"="+escape(b.values[k]))
		s.Inputs["value:"+k] = b.values[k]
	}
	for _, k := range slices.Sorted(maps.Keys(b.lists)) {
		items := b.lists[k]
		if len(items) == 0 {
			add("list", escape(k)+"[]=")
		}
		for i, item := range items {
			add("list", escape(k)+"["+strconv.Itoa(i)+"]="+escape(item))
			s.Inputs[fmt.Sprintf("list:%s:%04d", k, i)] = item
		}
	}
	for i, a := range b.args {
		add("arg["+strconv.Itoa(i)+"]", escape(a))
		s.Inputs[fmt.Sprintf("arg:%04d", i)] = a
	}
	for _, k := range slices.Sorted(maps.Keys(b.env)) {
		add("env", escape(k)+"="+escape(b.env[k]))
		s.Env[k] = b.env[k]
	}
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l))
		h.Write([]byte{'\n'})
	}
	h.Sum(s.Key[:0])
	s.Material = lines
	return s, nil
}

const escaped = "%=:[]\r\n"

func escape(s string) string {
	if !strings.ContainsAny(s, escaped) {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if strings.IndexByte(escaped, c) >= 0 {
			fmt.Fprintf(&sb, "%%%02X", c)
		} else {
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

// unescape reverses escape for a "<role>:<name>" pair, keeping the separating colon.
func unescape(pair string) string {
	role, name, _ := strings.Cut(pair, ":")
	return unescapeField(role) + ":" + unescapeField(name)
}

func unescapeField(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				sb.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// isTask: non-empty, with no control character. It may hold spaces, which isWord refuses.
func isTask(s string) bool {
	return s != "" && !strings.ContainsFunc(s, unicode.IsControl)
}

// isWord: non-empty, with no space, no other white space and no control character.
func isWord(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r <= ' ' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// isNamespace: [a-z][a-z0-9-]*
func isNamespace(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
