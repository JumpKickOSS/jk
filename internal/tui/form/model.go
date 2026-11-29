package form

import (
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Kind is what a field asks for.
type Kind uint8

const (
	// KindText is a string, optionally matched against a pattern.
	KindText Kind = iota
	// KindBool is true or false.
	KindBool
	// KindChoice is one of the field's options.
	KindChoice
	// KindMulti is a subset of the field's options, in option order.
	KindMulti
	// KindSearch is one of a large, dynamic list served by the field's source.
	KindSearch
	// KindPath is a local directory.
	KindPath
)

func (k Kind) String() string {
	switch k {
	case KindText:
		return "text"
	case KindBool:
		return "bool"
	case KindChoice:
		return "choice"
	case KindMulti:
		return "multi"
	case KindSearch:
		return "search"
	case KindPath:
		return "path"
	}
	return "Kind(" + strconv.Itoa(int(k)) + ")"
}

// Values are a form's answers by key: a string (text, choice, search, path), a bool (bool) or a
// []string of option ids (multi).
type Values map[string]any

// Field is one question of a form.
type Field struct {
	// Key names the answer.
	Key         string
	Label, Help string
	Kind        Kind
	// Options are a choice's or a multi's.
	Options []Option
	// Default is a literal default; DefaultFrom names one Sources.Derived supplies (such as
	// "git-email"). Default wins when both are set.
	Default     any
	DefaultFrom string
	// Optional allows an empty answer. A field is required exactly when it is not optional and
	// has no default.
	Optional bool
	// Pattern is a text field's RE2 expression the whole answer must match.
	Pattern string
	// When shows the field only when it holds for the answers settled before it; a hidden field
	// takes its default. Nil always shows it.
	When func(Values) bool
	// Advanced fields are not asked: the default applies unless an answer is given up front.
	Advanced bool
	// Source is a search field's endpoint; "{key}" is replaced by an earlier answer, URL-encoded.
	Source string
}

// Step is an ordered group of fields under one title.
type Step struct {
	Title  string
	Fields []Field
}

// Form is a titled list of steps. Keys are unique across the whole form.
type Form struct {
	Title string
	Steps []Step
}

// Derived resolves a field's DefaultFrom name to a value.
type Derived func(name string) (any, bool)

func (f Form) fields() []Field {
	var out []Field
	for _, s := range f.Steps {
		out = append(out, s.Fields...)
	}
	return out
}

func (f Field) required() bool {
	return !f.Optional && f.Default == nil && f.DefaultFrom == ""
}

// defaultOf is the field's default: the literal, else the derived one; nil when none.
func (f Field) defaultOf(derived Derived) any {
	if f.Default != nil {
		return f.Default
	}
	if f.DefaultFrom != "" && derived != nil {
		if v, ok := derived(f.DefaultFrom); ok {
			return v
		}
	}
	return nil
}

func (f Field) visible(values Values) bool { return f.When == nil || f.When(values) }

// problem is why value is not an answer to f: its type for the kind, its options, its pattern.
// Whether a value is required is not checked here.
func (f Field) problem(value any) string {
	switch f.Kind {
	case KindBool:
		if _, ok := value.(bool); !ok {
			return f.Key + " must be true or false"
		}
	case KindText:
		text, ok := value.(string)
		if !ok {
			return f.Key + " must be a string"
		}
		if f.Pattern != "" {
			re, err := regexp.Compile(`^(?:` + f.Pattern + `)$`)
			if err != nil || !re.MatchString(text) {
				return f.Key + " must match " + f.Pattern + "; got '" + text + "'"
			}
		}
	case KindChoice:
		if id, ok := value.(string); !ok || indexOf(f.Options, id) < 0 {
			return f.notAnOption(value)
		}
	case KindMulti:
		list, ok := value.([]string)
		if !ok {
			return f.Key + " must be a list of " + f.ids()
		}
		seen := map[string]bool{}
		for _, id := range list {
			if indexOf(f.Options, id) < 0 {
				return f.notAnOption(id)
			}
			if seen[id] {
				return f.Key + " lists an option twice"
			}
			seen[id] = true
		}
	case KindSearch, KindPath:
		if text, ok := value.(string); !ok || text == "" {
			return f.Key + " must be a non-empty string"
		}
	}
	return ""
}

func (f Field) notAnOption(value any) string {
	return f.Key + " must be one of " + f.ids() + "; got '" + fmt.Sprint(value) + "'"
}

func (f Field) ids() string {
	ids := make([]string, len(f.Options))
	for i, o := range f.Options {
		ids[i] = o.ID
	}
	return strings.Join(ids, ", ")
}

var sourceKey = regexp.MustCompile(`\{([A-Za-z][A-Za-z0-9_]*)\}`)

// endpoint is the field's source with each {key} replaced by that earlier answer, URL-encoded.
func (f Field) endpoint(values Values) string {
	return sourceKey.ReplaceAllStringFunc(f.Source, func(m string) string {
		v, ok := values[m[1:len(m)-1]]
		if !ok || v == nil {
			return ""
		}
		return url.QueryEscape(text(v))
	})
}

// settledText is how an answer to f reads in a settled row.
func (f Field) settledText(v any) string {
	switch f.Kind {
	case KindBool:
		b, _ := v.(bool)
		return yesNoText(b)
	case KindChoice:
		return display(f.Options, text(v))
	case KindMulti:
		ids, _ := v.([]string)
		if len(ids) == 0 {
			return "(none)"
		}
		labels := make([]string, len(ids))
		for i, id := range ids {
			labels[i] = display(f.Options, id)
		}
		return strings.Join(labels, ", ")
	case KindSearch:
		return text(v)
	}
	return orNone(text(v))
}

// text is how an answer reads as text: a multi joins on commas, a bool is true or false.
func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []string:
		return strings.Join(x, ",")
	}
	return fmt.Sprint(v)
}

// settlement is a form's answers settled field by field.
type settlement struct {
	values   Values
	hidden   map[string]bool
	problems []Problem
}

// settle settles answers in form order: a hidden field takes its default whatever was answered; a
// shown one takes its answer, which must fit, or else its default; a required field left with
// neither is a problem, and so is a key the form does not have.
func (f Form) settle(answers Values, derived Derived) settlement {
	s := settlement{values: Values{}, hidden: map[string]bool{}}
	fields := f.fields()
	var unknown []string
	for key := range answers {
		if !slices.ContainsFunc(fields, func(fl Field) bool { return fl.Key == key }) {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)
	for _, key := range unknown {
		s.problems = append(s.problems, Problem{key, "'" + key + "' is not a field of this form"})
	}
	for _, fl := range fields {
		fallback := fl.defaultOf(derived)
		if !fl.visible(s.values) {
			s.hidden[fl.Key] = true
			if fallback != nil {
				s.values[fl.Key] = fallback
			}
			continue
		}
		answer := answers[fl.Key]
		if t, ok := answer.(string); ok && t == "" && fl.required() {
			answer = nil
		}
		switch {
		case answer != nil:
			if p := fl.problem(answer); p != "" {
				s.problems = append(s.problems, Problem{fl.Key, p})
			} else {
				s.values[fl.Key] = inOptionOrder(fl, answer)
			}
		case fallback != nil:
			s.values[fl.Key] = fallback
		case fl.required():
			s.problems = append(s.problems, Problem{fl.Key, fl.Key + " needs a value"})
		}
	}
	return s
}

func inOptionOrder(f Field, answer any) any {
	picked, ok := answer.([]string)
	if !ok {
		return answer
	}
	out := []string{}
	for _, o := range f.Options {
		if slices.Contains(picked, o.ID) {
			out = append(out, o.ID)
		}
	}
	return out
}

// Check settles answers against the form: the settled values in full, or an *UnsettledError
// naming each field left without a fitting answer or default.
func (f Form) Check(answers Values, derived Derived) (Values, error) {
	s := f.settle(answers, derived)
	if len(s.problems) > 0 {
		return nil, &UnsettledError{Problems: s.problems}
	}
	return s.values, nil
}

// Flag is how a field is spelled on the command line that reproduces a form's answers.
type Flag struct {
	// Name is the option ("--lang", "-t"); a bool is Name when true and Name=false when false.
	Name string
	// Positional spells the value as a bare argument after the command, in form order.
	Positional bool
}

// Command is command followed by the arguments that give answers without asking: a field with a
// Flag is spelled with it, every other one as "-p key=value" (a multi joined on commas).
// Positional arguments come first, then the rest in form order. Hidden fields and values equal to
// their default are left out. Words are quoted for a POSIX shell.
func (f Form) Command(command string, answers Values, flags map[string]Flag, derived Derived) (string, error) {
	s := f.settle(answers, derived)
	if len(s.problems) > 0 {
		return "", fmt.Errorf("answers do not settle the form: %s", s.problems[0].Message)
	}
	var positional, named []string
	for _, fl := range f.fields() {
		value, ok := s.values[fl.Key]
		if !ok || value == nil || s.hidden[fl.Key] || reflect.DeepEqual(value, fl.defaultOf(derived)) {
			continue
		}
		flag, flagged := flags[fl.Key]
		switch {
		case !flagged:
			named = append(named, "-p", Quote(fl.Key+"="+text(value)))
		case flag.Positional:
			positional = append(positional, Quote(text(value)))
		default:
			if on, isBool := value.(bool); isBool {
				if on {
					named = append(named, flag.Name)
				} else {
					named = append(named, flag.Name+"=false")
				}
			} else {
				named = append(named, flag.Name, Quote(text(value)))
			}
		}
	}
	return strings.Join(append(append([]string{command}, positional...), named...), " "), nil
}

var bareWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// Quote is word as a POSIX shell word: bare when safe, else single-quoted.
func Quote(word string) string {
	if bareWord.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
