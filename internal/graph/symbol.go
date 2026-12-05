package graph

import (
	"errors"
	"fmt"
	"strings"
)

// A Symbol is a language-neutral, SCIP-shaped symbol id: a scheme naming the
// language or indexer, a package (manager, name, version) and a descriptor path
// from the package root to the symbol. Two languages that declare the same name
// differ by scheme; two overloads of a method differ by their descriptor's
// disambiguator, which the pack defines (an arity, an erased signature, a hash).
//
// The text form is SCIP's (https://github.com/sourcegraph/scip, scip.proto,
// "Symbol"):
//
//	<symbol>     ::= <scheme> ' ' <manager> ' ' <package> ' ' <version> ' ' <descriptor>+
//	               | 'local ' <local-id>
//	<descriptor> ::= <name> '/'                     namespace
//	               | <name> '#'                     type
//	               | <name> '.'                     term (field, constant, variable)
//	               | <name> ':'                     meta
//	               | <name> '!'                     macro
//	               | <name> '(' <disambiguator>? ').'  method
//	               | '[' <name> ']'                 type parameter
//	               | '(' <name> ')'                 parameter
//	<name>       ::= <simple> | '`' (any char, '`' doubled)+ '`'
//	<simple>     ::= ( '_' | '+' | '-' | '$' | ASCII letter or digit )+
//
// The package fields are any text with a space written as two spaces, and an
// empty field written '.'. Two restrictions over SCIP: the scheme must match
// [a-z][a-z0-9+._-]* (so a node id can tell a symbol from an anchor, see
// [NodeType]), and a method disambiguator may be escaped like a name (SCIP allows
// only a simple identifier), so a pack can use any string.
type Symbol struct {
	Scheme      string
	Manager     string
	Package     string
	Version     string
	Descriptors []Descriptor
	// Local is the id of a document-local symbol ("local 12"); when set every
	// other field is empty. Local symbols never leave their file.
	Local string
}

// DescriptorKind is the suffix class of one descriptor.
type DescriptorKind uint8

// The descriptor kinds of SCIP.
const (
	Namespace DescriptorKind = iota + 1
	Type
	Term
	Method
	TypeParameter
	Parameter
	Meta
	Macro
)

var descriptorKindNames = [...]string{"", "namespace", "type", "term", "method", "type-parameter", "parameter", "meta", "macro"}

func (k DescriptorKind) String() string {
	if int(k) < len(descriptorKindNames) {
		return descriptorKindNames[k]
	}
	return fmt.Sprintf("DescriptorKind(%d)", k)
}

// A Descriptor is one step of a symbol's path. Disambiguator is used by
// [Method] only.
type Descriptor struct {
	Kind          DescriptorKind
	Name          string
	Disambiguator string
}

// LocalSymbol is the symbol "local <id>".
func LocalSymbol(id string) Symbol { return Symbol{Local: id} }

// IsLocal reports whether s is a document-local symbol.
func (s Symbol) IsLocal() bool { return s.Local != "" }

// IsZero reports whether s is the zero Symbol.
func (s Symbol) IsZero() bool {
	return s.Local == "" && s.Scheme == "" && len(s.Descriptors) == 0
}

// String is the SCIP text form; [ParseSymbol] reads it back.
func (s Symbol) String() string {
	if s.Local != "" {
		return "local " + s.Local
	}
	var b strings.Builder
	b.WriteString(s.Scheme)
	for _, f := range [...]string{s.Manager, s.Package, s.Version} {
		b.WriteByte(' ')
		writePackageField(&b, f)
	}
	b.WriteByte(' ')
	for _, d := range s.Descriptors {
		writeDescriptor(&b, d)
	}
	return b.String()
}

// Validate reports why s cannot be written as a symbol, or nil.
func (s Symbol) Validate() error {
	if s.Local != "" {
		if !isSimple(s.Local) {
			return fmt.Errorf("local id %q is not a simple identifier", s.Local)
		}
		return nil
	}
	if !validScheme(s.Scheme) {
		return fmt.Errorf("scheme %q must match [a-z][a-z0-9+._-]* and not be \"local\"", s.Scheme)
	}
	if len(s.Descriptors) == 0 {
		return errors.New("a global symbol needs at least one descriptor")
	}
	for _, d := range s.Descriptors {
		if d.Kind < Namespace || d.Kind > Macro {
			return fmt.Errorf("descriptor %q has no kind", d.Name)
		}
		if d.Name == "" {
			return fmt.Errorf("empty %s name", d.Kind)
		}
		if d.Disambiguator != "" && d.Kind != Method {
			return fmt.Errorf("%s %q cannot carry a disambiguator", d.Kind, d.Name)
		}
	}
	return nil
}

// Name is the last descriptor's name: what the symbol is called in source.
func (s Symbol) Name() string {
	if s.Local != "" {
		return s.Local
	}
	if len(s.Descriptors) == 0 {
		return ""
	}
	return s.Descriptors[len(s.Descriptors)-1].Name
}

// Owner is s without its last descriptor, and false when that leaves nothing.
func (s Symbol) Owner() (Symbol, bool) {
	if s.Local != "" || len(s.Descriptors) < 2 {
		return Symbol{}, false
	}
	o := s
	o.Descriptors = s.Descriptors[:len(s.Descriptors)-1]
	return o, true
}

// Child is s with one more descriptor.
func (s Symbol) Child(d Descriptor) Symbol {
	c := s
	c.Descriptors = append(append(make([]Descriptor, 0, len(s.Descriptors)+1), s.Descriptors...), d)
	return c
}

// Qualified is every namespace, type, term, method, meta and macro name joined
// with '.', without disambiguators: "com.acme.Shop.total" for
// com/acme/Shop#total(+1). — the name a qualified mention is matched against.
func (s Symbol) Qualified() string {
	if s.Local != "" {
		return s.Local
	}
	var b strings.Builder
	for _, d := range s.Descriptors {
		if d.Kind == Parameter || d.Kind == TypeParameter {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(d.Name)
	}
	return b.String()
}

// Display is the short form an answer shows: the enclosing types and the
// member, a method with its disambiguator in parentheses ("Shop.Cart.total()",
// "Shop.total(+1)"). Namespaces are dropped when a type follows; otherwise the
// innermost namespace is kept ("fmt.Println()").
func (s Symbol) Display() string {
	if s.Local != "" {
		return "local " + s.Local
	}
	first := 0
	hasType := false
	for i, d := range s.Descriptors {
		if d.Kind == Namespace {
			first = i + 1
		} else if d.Kind == Type {
			hasType = true
		}
	}
	if !hasType && first > 0 {
		first--
	}
	var b strings.Builder
	for _, d := range s.Descriptors[first:] {
		switch d.Kind {
		case TypeParameter:
			b.WriteString("[" + d.Name + "]")
			continue
		case Parameter:
			b.WriteString("(" + d.Name + ")")
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(d.Name)
		if d.Kind == Method {
			b.WriteString("(" + d.Disambiguator + ")")
		}
	}
	return b.String()
}

// MustParseSymbol is [ParseSymbol] for literals known to be valid; it panics otherwise.
func MustParseSymbol(text string) Symbol {
	s, err := ParseSymbol(text)
	if err != nil {
		panic(err)
	}
	return s
}

// ParseSymbol reads the SCIP text form written by [Symbol.String].
func ParseSymbol(text string) (Symbol, error) { return parseSymbol(text, true) }

// checkSymbol is [ParseSymbol]'s error alone. It allocates nothing for a valid symbol: checking
// every symbol of every fragment put was 0.58 of the 5.8 GB a first index of jk's Java tree
// allocated, which the collector paid for at the index's low GOGC.
func checkSymbol(text string) error {
	_, err := parseSymbol(text, false)
	return err
}

// parseSymbol is ParseSymbol; without keep it leaves the descriptors out of the result.
func parseSymbol(text string, keep bool) (Symbol, error) {
	if rest, ok := strings.CutPrefix(text, "local "); ok {
		if !isSimple(rest) {
			return Symbol{}, fmt.Errorf("symbol %q: local id is not a simple identifier", text)
		}
		return Symbol{Local: rest}, nil
	}
	p := symParser{s: text}
	var fields [4]string
	for i := range fields {
		f, err := p.packageField()
		if err != nil {
			return Symbol{}, fmt.Errorf("symbol %q: %w", text, err)
		}
		fields[i] = f
	}
	sym := Symbol{Scheme: fields[0], Manager: fields[1], Package: fields[2], Version: fields[3]}
	if !validScheme(sym.Scheme) {
		return Symbol{}, fmt.Errorf("symbol %q: scheme %q must match [a-z][a-z0-9+._-]*", text, sym.Scheme)
	}
	n := 0
	for p.i < len(p.s) {
		d, err := p.descriptor()
		if err != nil {
			return Symbol{}, fmt.Errorf("symbol %q: %w", text, err)
		}
		if keep {
			sym.Descriptors = append(sym.Descriptors, d)
		}
		n++
	}
	if n == 0 {
		return Symbol{}, fmt.Errorf("symbol %q: no descriptor", text)
	}
	return sym, nil
}

type symParser struct {
	s string
	i int
}

// packageField reads up to the next single space; "  " is a literal space and
// "." alone is empty. A field without a literal space is a substring of the symbol.
func (p *symParser) packageField() (string, error) {
	for j := p.i; j < len(p.s); j++ {
		if p.s[j] != ' ' {
			continue
		}
		if j+1 < len(p.s) && p.s[j+1] == ' ' {
			break // a literal space: built below
		}
		f := p.s[p.i:j]
		p.i = j + 1
		if f == "." {
			f = ""
		}
		return f, nil
	}
	var b strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c == ' ' {
			if p.i+1 < len(p.s) && p.s[p.i+1] == ' ' {
				b.WriteByte(' ')
				p.i += 2
				continue
			}
			p.i++
			f := b.String()
			if f == "." {
				f = ""
			}
			return f, nil
		}
		b.WriteByte(c)
		p.i++
	}
	return "", errors.New("missing package field")
}

func (p *symParser) descriptor() (Descriptor, error) {
	switch p.s[p.i] {
	case '[':
		p.i++
		n, err := p.name()
		if err != nil {
			return Descriptor{}, err
		}
		if err := p.expect(']'); err != nil {
			return Descriptor{}, err
		}
		return Descriptor{Kind: TypeParameter, Name: n}, nil
	case '(':
		p.i++
		n, err := p.name()
		if err != nil {
			return Descriptor{}, err
		}
		if err := p.expect(')'); err != nil {
			return Descriptor{}, err
		}
		return Descriptor{Kind: Parameter, Name: n}, nil
	}
	n, err := p.name()
	if err != nil {
		return Descriptor{}, err
	}
	if p.i >= len(p.s) {
		return Descriptor{}, fmt.Errorf("name %q has no descriptor suffix", n)
	}
	c := p.s[p.i]
	p.i++
	switch c {
	case '/':
		return Descriptor{Kind: Namespace, Name: n}, nil
	case '#':
		return Descriptor{Kind: Type, Name: n}, nil
	case '.':
		return Descriptor{Kind: Term, Name: n}, nil
	case ':':
		return Descriptor{Kind: Meta, Name: n}, nil
	case '!':
		return Descriptor{Kind: Macro, Name: n}, nil
	case '(':
		var dis string
		if p.i < len(p.s) && p.s[p.i] != ')' {
			if dis, err = p.name(); err != nil {
				return Descriptor{}, err
			}
		}
		if err := p.expect(')'); err != nil {
			return Descriptor{}, err
		}
		if err := p.expect('.'); err != nil {
			return Descriptor{}, err
		}
		return Descriptor{Kind: Method, Name: n, Disambiguator: dis}, nil
	}
	return Descriptor{}, fmt.Errorf("unexpected %q after name %q", c, n)
}

func (p *symParser) expect(c byte) error {
	if p.i >= len(p.s) || p.s[p.i] != c {
		return fmt.Errorf("expected %q at offset %d", c, p.i)
	}
	p.i++
	return nil
}

func (p *symParser) name() (string, error) {
	if p.i < len(p.s) && p.s[p.i] == '`' {
		// Without a doubled backtick the name is a substring of the symbol.
		if j := strings.IndexByte(p.s[p.i+1:], '`'); j > 0 && (p.i+j+2 >= len(p.s) || p.s[p.i+j+2] != '`') {
			n := p.s[p.i+1 : p.i+1+j]
			p.i += j + 2
			return n, nil
		}
		var b strings.Builder
		p.i++
		for p.i < len(p.s) {
			c := p.s[p.i]
			p.i++
			if c == '`' {
				if p.i < len(p.s) && p.s[p.i] == '`' {
					b.WriteByte('`')
					p.i++
					continue
				}
				if b.Len() == 0 {
					return "", errors.New("empty escaped name")
				}
				return b.String(), nil
			}
			b.WriteByte(c)
		}
		return "", errors.New("unterminated escaped name")
	}
	start := p.i
	for p.i < len(p.s) && isSimpleByte(p.s[p.i]) {
		p.i++
	}
	if p.i == start {
		return "", fmt.Errorf("expected a name at offset %d", start)
	}
	return p.s[start:p.i], nil
}

func writePackageField(b *strings.Builder, f string) {
	if f == "" {
		b.WriteByte('.')
		return
	}
	b.WriteString(strings.ReplaceAll(f, " ", "  "))
}

func writeDescriptor(b *strings.Builder, d Descriptor) {
	switch d.Kind {
	case TypeParameter:
		b.WriteByte('[')
		writeName(b, d.Name)
		b.WriteByte(']')
		return
	case Parameter:
		b.WriteByte('(')
		writeName(b, d.Name)
		b.WriteByte(')')
		return
	}
	writeName(b, d.Name)
	switch d.Kind {
	case Namespace:
		b.WriteByte('/')
	case Type:
		b.WriteByte('#')
	case Term:
		b.WriteByte('.')
	case Meta:
		b.WriteByte(':')
	case Macro:
		b.WriteByte('!')
	case Method:
		b.WriteByte('(')
		if d.Disambiguator != "" {
			writeName(b, d.Disambiguator)
		}
		b.WriteString(").")
	}
}

// EscapeName is name as a descriptor writes it: bare when it is a simple
// identifier, else in backticks with every backtick doubled.
func EscapeName(name string) string {
	var b strings.Builder
	writeName(&b, name)
	return b.String()
}

func writeName(b *strings.Builder, n string) {
	if isSimple(n) {
		b.WriteString(n)
		return
	}
	b.WriteByte('`')
	b.WriteString(strings.ReplaceAll(n, "`", "``"))
	b.WriteByte('`')
}

func isSimple(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isSimpleByte(s[i]) {
			return false
		}
	}
	return true
}

func isSimpleByte(c byte) bool {
	return c == '_' || c == '+' || c == '-' || c == '$' ||
		'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

func validScheme(s string) bool {
	if s == "" || s == "local" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '+' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
