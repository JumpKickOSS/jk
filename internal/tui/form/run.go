package form

import (
	"context"

	"jumpkick.build/jk/internal/tui"
)

// Sources are what a form needs from outside itself while it is answered.
type Sources struct {
	// Derived resolves a field's DefaultFrom; nil resolves nothing.
	Derived Derived
	// Search lists the matches for query from a search field's expanded endpoint, best first;
	// nil lists nothing.
	Search func(f Field, endpoint, query string) []Option
	// Complete completes a path field; nil completes directories under the working directory.
	Complete Completer
}

// Run walks f step by step and field by field and returns the settled values.
//
// A field whose When is false is not shown and takes its default; an advanced field with a
// default takes it unasked; a field in settled (shown by an earlier walk) is taken without
// showing it again; a field in given (answered up front, from flags) is shown settled. Every
// other field is asked with the widget for its kind. A step prints its "≡ Title › Step" wedge only
// when it shows or asks something. The answers come back settled by Check.
//
// An unattended asker, or one that assumes yes, asks nothing: given and settled answer their
// fields, defaults the rest, and a field left with neither is an *UnsettledError.
func (a *Asker) Run(ctx context.Context, f Form, src Sources, given, settled Values) (Values, error) {
	if a.unattended() {
		answers := Values{}
		for k, v := range settled {
			answers[k] = v
		}
		for k, v := range given {
			answers[k] = v
		}
		return f.Check(answers, src.Derived)
	}
	values := Values{}
	for _, step := range f.Steps {
		titled := false
		for _, fl := range step.Fields {
			fallback := fl.defaultOf(src.Derived)
			if !fl.visible(values) {
				if fallback != nil {
					values[fl.Key] = fallback
				}
				continue
			}
			if earlier, ok := settled[fl.Key]; ok && earlier != nil && fl.problem(earlier) == "" {
				values[fl.Key] = earlier
				continue
			}
			preset, ok := given[fl.Key]
			fits := ok && preset != nil && fl.problem(preset) == ""
			if !fits && fl.Advanced && fallback != nil {
				values[fl.Key] = fallback
				continue
			}
			if !titled {
				a.Println(tui.MenuWedge(f.Title, step.Title).Line(a.Theme(), 0))
				titled = true
			}
			if fits {
				values[fl.Key] = preset
				a.given(fl.Label, fl.settledText(preset))
				continue
			}
			value, err := a.askField(ctx, fl, values, src, fallback)
			if err != nil {
				return nil, err
			}
			if s, isText := value.(string); !isText || s != "" || fl.Kind == KindText {
				values[fl.Key] = value
			}
		}
	}
	return f.Check(values, src.Derived)
}

// askField asks fl with the widget for its kind, given the values settled before it.
func (a *Asker) askField(ctx context.Context, fl Field, values Values, src Sources, fallback any) (any, error) {
	def := text(fallback)
	switch fl.Kind {
	case KindBool:
		d := NoDefault
		if b, ok := fallback.(bool); ok {
			d = DefaultNo
			if b {
				d = DefaultYes
			}
		}
		return ask(ctx, a, fl.Key, newYesNo(fl.Label, fl.Help, d))
	case KindChoice:
		return a.Select(ctx, Select{Key: fl.Key, Label: fl.Label, Help: fl.Help, Options: fl.Options, Default: def})
	case KindMulti:
		defaults, _ := fallback.([]string)
		return a.MultiSelect(ctx, MultiSelect{Key: fl.Key, Label: fl.Label, Help: fl.Help, Options: fl.Options, Defaults: defaults})
	case KindSearch:
		endpoint := fl.endpoint(values)
		search := func(query string) []Option {
			if src.Search == nil {
				return nil
			}
			return src.Search(fl, endpoint, query)
		}
		return a.Typeahead(ctx, Typeahead{Key: fl.Key, Label: fl.Label, Help: fl.Help, Search: search, Default: def})
	case KindPath:
		return a.Path(ctx, Path{Key: fl.Key, Label: fl.Label, Help: fl.Help, Default: def, Required: fl.required(), Complete: src.Complete})
	}
	return a.Line(ctx, Line{Key: fl.Key, Label: fl.Label, Help: fl.Help, Default: def, Pattern: fl.Pattern, Required: fl.required()})
}

// Summary prints the command that gives the same answers without asking:
// "Equivalent command  <command>" in dark gray and shell orange, or "Equivalent command: <command>"
// in plain mode.
func (a *Asker) Summary(command string) {
	if a.mode != Live {
		a.Println("Equivalent command: " + command)
		return
	}
	l := a.look
	a.Println(l.paint("Equivalent command  ", l.dark()) + l.paint(command, l.fg(rgbShellOrange)))
}
