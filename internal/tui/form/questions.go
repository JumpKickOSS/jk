package form

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"jumpkick.build/jk/internal/term"
)

// Option is one option of a choice: the id is the answer, the label (the id when empty) what a
// person reads, the help a hint beside it.
type Option struct {
	ID, Label, Help string
}

// Display is the label, or the id when there is none.
func (o Option) Display() string {
	if o.Label == "" {
		return o.ID
	}
	return o.Label
}

// Default is a yes/no question's default.
type Default uint8

const (
	// NoDefault has no default: an empty plain line asks again, and Enter on a live terminal
	// takes No, which holds the focus.
	NoDefault Default = iota
	DefaultYes
	DefaultNo
)

// Confirm is a yes/no question. y and n answer at once; ← → and Tab move between Yes and No and
// Enter takes the focused one, which starts on the default.
type Confirm struct {
	Key, Label, Help string
	Default          Default
}

// Line is a line of text, checked against Pattern (an RE2 expression the whole answer must
// match). The default shows as a placeholder: Enter on an empty line takes it, Tab or → types
// it in for editing. A required line refuses an empty answer.
type Line struct {
	Key, Label, Help string
	Default          string
	Pattern          string
	Required         bool
}

// Select is one of a list. Up to five options that fit the width are one inline row moved with
// ← →; more are a vertical list moved with ↑ ↓, ten rows at a time. Enter takes the focused one,
// which starts on the default.
type Select struct {
	Key, Label, Help string
	Options          []Option
	Default          string
}

// MultiSelect is any subset of a list: ↑ ↓ move, Space toggles, a toggles all, Enter takes the
// ticked ones in option order. The defaults start ticked.
type MultiSelect struct {
	Key, Label, Help string
	Options          []Option
	Defaults         []string
}

// Typeahead is one of a large, dynamic list: each edit of the query asks Search for matches,
// best first, and the first eight are listed.
type Typeahead struct {
	Key, Label, Help string
	Search           func(query string) []Option
	Default          string
}

// Path is a directory, typed as a line with Tab completion: one candidate is filled in, several
// fill their common prefix and are listed. Complete nil completes directories under the working
// directory.
type Path struct {
	Key, Label, Help string
	Default          string
	Required         bool
	Complete         Completer
}

// Confirm asks a yes/no question. An unattended asker declines (false, nil) unless it assumes
// yes; there is no question nobody can answer.
func (a *Asker) Confirm(ctx context.Context, q Confirm) (bool, error) {
	if a.assumeYes {
		return true, nil
	}
	if a.mode == Unattended {
		return false, nil
	}
	return ask(ctx, a, nameOf(q.Key, q.Label), newYesNo(q.Label, q.Help, q.Default))
}

// Line asks for a line of text.
func (a *Asker) Line(ctx context.Context, q Line) (string, error) {
	var pattern *regexp.Regexp
	if q.Pattern != "" {
		var err error
		if pattern, err = regexp.Compile(`^(?:` + q.Pattern + `)$`); err != nil {
			return "", fmt.Errorf("%s: pattern %s: %w", q.Label, q.Pattern, err)
		}
	}
	return ask(ctx, a, nameOf(q.Key, q.Label), &linePrompt{
		lbl: q.Label, hlp: q.Help, def: q.Default, source: q.Pattern, pattern: pattern, required: q.Required,
	})
}

// Select asks for one of q.Options and returns its id.
func (a *Asker) Select(ctx context.Context, q Select) (string, error) {
	if len(q.Options) == 0 {
		return "", fmt.Errorf("%s: no options", q.Label)
	}
	ls := &listSelect{lbl: q.Label, hlp: q.Help, options: q.Options, def: q.Default}
	ls.focus = max(0, indexOf(q.Options, q.Default))
	return ask(ctx, a, nameOf(q.Key, q.Label), ls)
}

// MultiSelect asks for any subset of q.Options and returns their ids in option order.
func (a *Asker) MultiSelect(ctx context.Context, q MultiSelect) ([]string, error) {
	if len(q.Options) == 0 {
		return nil, fmt.Errorf("%s: no options", q.Label)
	}
	tl := &toggleList{lbl: q.Label, hlp: q.Help, options: q.Options, defaults: q.Defaults, ticked: map[string]bool{}}
	for _, d := range q.Defaults {
		tl.ticked[d] = true
	}
	return ask(ctx, a, nameOf(q.Key, q.Label), tl)
}

// Typeahead asks for one of a searched list and returns its id.
func (a *Asker) Typeahead(ctx context.Context, q Typeahead) (string, error) {
	search := q.Search
	if search == nil {
		search = func(string) []Option { return nil }
	}
	ta := &typeahead{lbl: q.Label, hlp: q.Help, search: search, def: q.Default}
	ta.matches = ta.top("")
	ta.focus = max(0, indexOf(ta.matches, q.Default))
	return ask(ctx, a, nameOf(q.Key, q.Label), ta)
}

// Path asks for a directory.
func (a *Asker) Path(ctx context.Context, q Path) (string, error) {
	complete := q.Complete
	if complete == nil {
		complete = Directories(".", "")
	}
	return ask(ctx, a, nameOf(q.Key, q.Label), &pathPrompt{
		lbl: q.Label, hlp: q.Help, def: q.Default, required: q.Required, complete: complete,
	})
}

// --- yes/no ---------------------------------------------------------------

type yesNo struct {
	lbl, hlp string
	def      Default
	focusYes bool
}

func newYesNo(label, help string, def Default) *yesNo {
	return &yesNo{lbl: label, hlp: help, def: def, focusYes: def == DefaultYes}
}

func (q *yesNo) label() string { return q.lbl }
func (q *yesNo) help() string  { return q.hlp }

func (q *yesNo) body(l look, _ int) []string {
	return []string{indent + q.segments(l)}
}

func (q *yesNo) segments(l look) string {
	return l.segment("Yes", q.focusYes) + " " + l.segment("No", !q.focusYes)
}

func (q *yesNo) key(k term.Key) reply[bool] {
	switch k.Kind {
	case term.KeyChar:
		switch unicode.ToLower(k.Rune) {
		case 'y':
			return answer(true)
		case 'n':
			return answer(false)
		}
	case term.KeyLeft, term.KeyRight, term.KeyTab:
		q.focusYes = !q.focusYes
	case term.KeyEnter:
		return answer(q.focusYes)
	case term.KeyEscape:
		return backOut[bool]()
	}
	return keepAsking[bool]()
}

func (q *yesNo) menu() []string { return nil }

func (q *yesNo) cue() string {
	switch q.def {
	case DefaultYes:
		return "[Y/n]"
	case DefaultNo:
		return "[y/N]"
	}
	return "[y/n]"
}

func (q *yesNo) line(s string) reply[bool] {
	switch strings.ToLower(s) {
	case "y", "yes":
		return answer(true)
	case "n", "no":
		return answer(false)
	case "":
		switch q.def {
		case DefaultYes:
			return answer(true)
		case DefaultNo:
			return answer(false)
		}
	}
	return again[bool]("Answer y or n.")
}

func (q *yesNo) settled(v bool) string { return yesNoText(v) }

func yesNoText(v bool) string {
	if v {
		return "Yes"
	}
	return "No"
}

// --- line -----------------------------------------------------------------

type linePrompt struct {
	lbl, hlp, def string
	source        string
	pattern       *regexp.Regexp
	required      bool
	typed         []rune
	err           string
}

func (q *linePrompt) label() string { return q.lbl }
func (q *linePrompt) help() string  { return q.hlp }

func (q *linePrompt) body(l look, _ int) []string {
	rows := []string{l.input(string(q.typed), q.def)}
	if q.err != "" {
		rows = append(rows, l.errorRow(q.err))
	}
	return rows
}

func (q *linePrompt) key(k term.Key) reply[string] {
	switch k.Kind {
	case term.KeyEnter:
		r := q.accept(string(q.typed))
		if r.state == retry {
			q.err = r.lines[0]
			return keepAsking[string]()
		}
		return r
	case term.KeyEscape:
		return backOut[string]()
	case term.KeyBackspace:
		q.typed = dropLast(q.typed)
	case term.KeyTab, term.KeyRight:
		if len(q.typed) == 0 {
			q.typed = []rune(q.def)
		}
	case term.KeySpace:
		q.typed = append(q.typed, ' ')
	case term.KeyChar:
		q.typed = append(q.typed, k.Rune)
	default:
		return keepAsking[string]()
	}
	q.err = ""
	return keepAsking[string]()
}

func (q *linePrompt) menu() []string { return nil }

func (q *linePrompt) cue() string {
	if q.def == "" {
		return ""
	}
	return "[" + q.def + "]"
}

func (q *linePrompt) line(s string) reply[string] { return q.accept(s) }

func (q *linePrompt) accept(text string) reply[string] {
	value := text
	if value == "" {
		value = q.def
	}
	if value == "" {
		if q.required {
			return again[string]("A value is needed.")
		}
		return answer(value)
	}
	if q.pattern != nil && !q.pattern.MatchString(value) {
		return again[string]("'" + value + "' does not match " + q.source + ".")
	}
	return answer(value)
}

func (q *linePrompt) settled(v string) string { return orNone(v) }

func orNone(v string) string {
	if v == "" {
		return "(none)"
	}
	return v
}

func dropLast(r []rune) []rune {
	if len(r) == 0 {
		return r
	}
	return r[:len(r)-1]
}

// --- single choice --------------------------------------------------------

const (
	inlineMax  = 5  // the most options an inline row holds
	listRows   = 10 // visible rows of a vertical list
	shownMatch = 8  // typeahead matches listed at once
	listedPath = 6  // path candidates listed after an ambiguous Tab
)

type listSelect struct {
	lbl, hlp string
	options  []Option
	def      string
	focus    int
}

func (q *listSelect) label() string { return q.lbl }
func (q *listSelect) help() string  { return q.hlp }

// inline reports whether the options fit one row of a terminal cols wide.
func (q *listSelect) inline(cols int) bool {
	if len(q.options) > inlineMax {
		return false
	}
	width := len(indent)
	for _, o := range q.options {
		width += term.Columns(o.Display()) + 3
	}
	return width < cols
}

func (q *listSelect) body(l look, cols int) []string {
	if q.inline(cols) {
		var row strings.Builder
		row.WriteString(indent)
		for i, o := range q.options {
			if i > 0 {
				row.WriteByte(' ')
			}
			row.WriteString(l.segment(o.Display(), i == q.focus))
		}
		rows := []string{row.String()}
		if h := q.options[q.focus].Help; h != "" {
			rows = append(rows, l.hint(h))
		}
		return rows
	}
	start := windowStart(q.focus, len(q.options), listRows)
	end := min(len(q.options), start+listRows)
	var rows []string
	for i := start; i < end; i++ {
		o := q.options[i]
		rows = append(rows, indent+l.radio(o.Display(), i == q.focus, i == q.focus, o.Help))
	}
	if end-start < len(q.options) {
		rows = append(rows, l.hint(strconv.Itoa(q.focus+1)+" of "+strconv.Itoa(len(q.options))))
	}
	return rows
}

func (q *listSelect) key(k term.Key) reply[string] {
	switch k.Kind {
	case term.KeyLeft, term.KeyUp:
		q.focus = wrap(q.focus-1, len(q.options))
	case term.KeyRight, term.KeyDown, term.KeyTab:
		q.focus = wrap(q.focus+1, len(q.options))
	case term.KeyEnter:
		return answer(q.options[q.focus].ID)
	case term.KeyEscape:
		return backOut[string]()
	}
	return keepAsking[string]()
}

func (q *listSelect) menu() []string {
	bodies := make([]string, len(q.options))
	for i, o := range q.options {
		bodies[i] = plainRadio(o.Display(), i == q.focus, o.Help)
	}
	return numbered(bodies)
}

func (q *listSelect) cue() string {
	if d := indexOf(q.options, q.def); d >= 0 {
		return "Select [" + strconv.Itoa(d+1) + "]"
	}
	return "Select"
}

func (q *listSelect) line(s string) reply[string] {
	if s == "" {
		if q.def == "" {
			return again[string](pickRange(q.options))
		}
		return answer(q.def)
	}
	if o, ok := pick(q.options, s); ok {
		return answer(o.ID)
	}
	return again[string](pickRange(q.options))
}

func (q *listSelect) settled(v string) string { return display(q.options, v) }

// --- multiple choice ------------------------------------------------------

type toggleList struct {
	lbl, hlp string
	options  []Option
	defaults []string
	ticked   map[string]bool
	focus    int
}

func (q *toggleList) label() string { return q.lbl }
func (q *toggleList) help() string  { return q.hlp }

func (q *toggleList) body(l look, _ int) []string {
	start := windowStart(q.focus, len(q.options), listRows)
	end := min(len(q.options), start+listRows)
	var rows []string
	for i := start; i < end; i++ {
		o := q.options[i]
		rows = append(rows, indent+l.checkbox(o.Display(), q.ticked[o.ID], i == q.focus, o.Help))
	}
	n := 0
	for _, o := range q.options {
		if q.ticked[o.ID] {
			n++
		}
	}
	return append(rows, l.hint(fmt.Sprintf("%d of %d selected · space toggles · a all", n, len(q.options))))
}

func (q *toggleList) key(k term.Key) reply[[]string] {
	switch k.Kind {
	case term.KeyUp:
		q.focus = wrap(q.focus-1, len(q.options))
	case term.KeyDown:
		q.focus = wrap(q.focus+1, len(q.options))
	case term.KeySpace:
		id := q.options[q.focus].ID
		q.ticked[id] = !q.ticked[id]
	case term.KeyChar:
		if unicode.ToLower(k.Rune) == 'a' {
			all := true
			for _, o := range q.options {
				all = all && q.ticked[o.ID]
			}
			for _, o := range q.options {
				q.ticked[o.ID] = !all
			}
		}
	case term.KeyEnter:
		return answer(q.inOrder(q.ticked))
	case term.KeyEscape:
		return backOut[[]string]()
	}
	return keepAsking[[]string]()
}

// inOrder is the ids in set, in option order; never nil.
func (q *toggleList) inOrder(set map[string]bool) []string {
	out := []string{}
	for _, o := range q.options {
		if set[o.ID] {
			out = append(out, o.ID)
		}
	}
	return out
}

func (q *toggleList) menu() []string {
	bodies := make([]string, len(q.options))
	for i, o := range q.options {
		bodies[i] = plainCheckbox(o.Display(), slices.Contains(q.defaults, o.ID), o.Help)
	}
	return numbered(bodies)
}

func (q *toggleList) cue() string {
	var at []string
	for _, id := range q.defaults {
		if i := indexOf(q.options, id); i >= 0 {
			at = append(at, strconv.Itoa(i+1))
		}
	}
	cue := "Select (e.g. 1 3, all, none)"
	if len(at) > 0 {
		cue += " [" + strings.Join(at, " ") + "]"
	}
	return cue
}

func (q *toggleList) line(s string) reply[[]string] {
	set := map[string]bool{}
	switch strings.ToLower(s) {
	case "":
		for _, d := range q.defaults {
			set[d] = true
		}
		return answer(q.inOrder(set))
	case "all":
		for _, o := range q.options {
			set[o.ID] = true
		}
		return answer(q.inOrder(set))
	case "none":
		return answer([]string{})
	}
	for _, token := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		o, ok := pick(q.options, token)
		if !ok {
			return again[[]string](pickRange(q.options))
		}
		set[o.ID] = true
	}
	return answer(q.inOrder(set))
}

func (q *toggleList) settled(v []string) string {
	if len(v) == 0 {
		return "(none)"
	}
	labels := make([]string, len(v))
	for i, id := range v {
		labels[i] = display(q.options, id)
	}
	return strings.Join(labels, ", ")
}

// --- typeahead ------------------------------------------------------------

type typeahead struct {
	lbl, hlp string
	search   func(string) []Option
	def      string
	query    []rune
	matches  []Option
	focus    int
	err      string
}

func (q *typeahead) top(query string) []Option {
	all := q.search(query)
	return slices.Clone(all[:min(shownMatch, len(all))])
}

func (q *typeahead) label() string { return q.lbl }
func (q *typeahead) help() string  { return q.hlp }

func (q *typeahead) body(l look, _ int) []string {
	rows := []string{l.input(string(q.query), "type to search")}
	if len(q.matches) == 0 {
		rows = append(rows, l.hint("no match"))
	}
	for i, o := range q.matches {
		rows = append(rows, indent+l.radio(o.Display(), i == q.focus, i == q.focus, o.Help))
	}
	if q.err != "" {
		rows = append(rows, l.errorRow(q.err))
	}
	return rows
}

func (q *typeahead) key(k term.Key) reply[string] {
	switch k.Kind {
	case term.KeyUp:
		q.focus = wrap(q.focus-1, len(q.matches))
	case term.KeyDown:
		q.focus = wrap(q.focus+1, len(q.matches))
	case term.KeyEnter:
		if len(q.matches) > 0 {
			return answer(q.matches[q.focus].ID)
		}
		q.err = "Nothing matches '" + string(q.query) + "'."
	case term.KeyEscape:
		return backOut[string]()
	case term.KeyBackspace:
		if len(q.query) > 0 {
			q.edit(dropLast(q.query))
		}
	case term.KeySpace:
		q.edit(append(q.query, ' '))
	case term.KeyChar:
		q.edit(append(q.query, k.Rune))
	}
	return keepAsking[string]()
}

func (q *typeahead) edit(next []rune) {
	q.query = next
	q.matches = q.top(string(next))
	q.focus = 0
	q.err = ""
}

func (q *typeahead) menu() []string { return nil }

func (q *typeahead) cue() string {
	if q.def == "" {
		return "(type to search)"
	}
	return "[" + q.def + "]"
}

func (q *typeahead) line(s string) reply[string] {
	if s == "" {
		if q.def == "" {
			return again[string]("Type part of a name to search.")
		}
		return answer(q.def)
	}
	if allDigits(s) && len(q.matches) > 0 {
		if o, ok := pick(q.matches, s); ok {
			return answer(o.ID)
		}
	}
	found := q.top(s)
	for _, o := range found {
		if o.ID == s {
			return answer(o.ID)
		}
	}
	if len(found) == 1 {
		return answer(found[0].ID)
	}
	q.matches = found
	if len(found) == 0 {
		return again[string]("Nothing matches '" + s + "'.")
	}
	names := make([]string, len(found))
	for i, o := range found {
		names[i] = o.Display()
	}
	return again[string](append(numbered(names), "Pick 1-"+strconv.Itoa(len(found))+", or search again.")...)
}

func (q *typeahead) settled(v string) string { return v }

// --- choices --------------------------------------------------------------

// pick is the option token names: a 1-based position, or an id or label without case.
func pick(options []Option, token string) (Option, bool) {
	if n, err := strconv.Atoi(token); err == nil {
		if n >= 1 && n <= len(options) {
			return options[n-1], true
		}
		return Option{}, false
	}
	for _, o := range options {
		if strings.EqualFold(o.ID, token) || strings.EqualFold(o.Display(), token) {
			return o, true
		}
	}
	return Option{}, false
}

func pickRange(options []Option) string {
	return "Pick 1-" + strconv.Itoa(len(options)) + " or a listed id."
}

func indexOf(options []Option, id string) int {
	if id == "" {
		return -1
	}
	return slices.IndexFunc(options, func(o Option) bool { return o.ID == id })
}

// display is the label of the option with id, or id itself.
func display(options []Option, id string) string {
	if i := indexOf(options, id); i >= 0 {
		return options[i].Display()
	}
	return id
}

// wrap is i modulo n, never negative; 0 when n is 0.
func wrap(i, n int) int {
	if n == 0 {
		return 0
	}
	return ((i % n) + n) % n
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
