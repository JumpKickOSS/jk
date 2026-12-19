package args

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Help layout constants.
const (
	// HelpColumns is the help screen's width budget.
	HelpColumns = 78
	// minDescription: below this many columns a description goes under its option.
	minDescription = 24
	// belowIndent is the indent of a description placed under its option.
	belowIndent = 8
)

func width(s string) int { return utf8.RuneCountInString(s) }

// Group is a heading and the command names listed under it, in display order.
type Group struct {
	Heading string
	Names   []string
}

// RenderHelp is the help screen of one command: description, usage line, then the Parameters,
// Options, Commands and Global options sections that have rows. Hidden options, parameters and
// subcommands are left out.
func RenderHelp(c *Command, qualified string, globals []Opt, p Painter) string {
	var b strings.Builder
	desc := descLines(c.Help)
	for _, l := range desc {
		b.WriteString(l + "\n")
	}
	if len(desc) > 0 {
		b.WriteString("\n")
	}
	b.WriteString(usageLine(c, qualified, p) + "\n")

	var params []Param
	for _, prm := range c.Params {
		if !prm.Hidden {
			params = append(params, prm)
		}
	}
	if len(params) > 0 {
		b.WriteString("\n" + p.Paint(RoleSectionHeading, "Parameters:") + "\n")
		b.WriteString(parameterRows(params, p))
	}
	if opts := visible(c.Options); len(opts) > 0 {
		b.WriteString("\n" + p.Paint(RoleSectionHeading, "Options:") + "\n")
		b.WriteString(OptionRows(opts, p))
	}
	if len(c.Subcommands) > 0 {
		b.WriteString("\n" + p.Paint(RoleSectionHeading, "Commands:") + "\n")
		w := 0
		for _, s := range c.Subcommands {
			if !s.Hidden {
				w = max(w, width(s.Name))
			}
		}
		w += 2
		for _, s := range c.Subcommands {
			if s.Hidden {
				continue
			}
			b.WriteString("  " + p.Paint(RoleCommandName, s.Name) + strings.Repeat(" ", w-width(s.Name)) + firstLine(s.Help) + "\n")
		}
	}
	if g := visible(globals); len(g) > 0 {
		b.WriteString("\n" + p.Paint(RoleSectionHeading, "Global options:") + "\n")
		b.WriteString(OptionRows(g, p))
	}
	return b.String()
}

func visible(opts []Opt) []Opt {
	var out []Opt
	for _, o := range opts {
		if !o.Hidden {
			out = append(out, o)
		}
	}
	return out
}

// usageLine is "Usage: <qualified> <params...> [OPTIONS]", or " <COMMAND>" for a group.
func usageLine(c *Command, qualified string, p Painter) string {
	var suffix strings.Builder
	if c.Leaf() {
		for _, prm := range c.Params {
			if !prm.Hidden {
				suffix.WriteString(" " + prm.label())
			}
		}
	} else {
		suffix.WriteString(" <COMMAND>")
	}
	suffix.WriteString(" [OPTIONS]")
	return usage(qualified, suffix.String(), p)
}

func usage(qualified, suffix string, p Painter) string {
	return p.Paint(RoleSectionHeading, "Usage:") + " " + p.Paint(RoleCommandName, qualified) + p.Paint(RoleParamLabel, suffix)
}

func parameterRows(params []Param, p Painter) string {
	w := 0
	for _, prm := range params {
		w = max(w, width(prm.label()))
	}
	w += 2
	indent := strings.Repeat(" ", 2+w)
	var b strings.Builder
	for _, prm := range params {
		label := prm.label()
		desc := descLines(prm.Help)
		first := ""
		if len(desc) > 0 {
			first = desc[0]
		}
		b.WriteString("  " + p.Paint(RoleParamLabel, label) + strings.Repeat(" ", w-width(label)) + first + "\n")
		for i := 1; i < len(desc); i++ {
			b.WriteString(indent + desc[i] + "\n")
		}
	}
	return b.String()
}

func namePart(o *Opt) string { return strings.Join(o.Names, ", ") }

func labelPart(o *Opt) string {
	if o.TakesValue && o.AttachedOnly {
		return "[=" + o.Label + "]"
	}
	if o.TakesValue {
		return o.Label
	}
	return ""
}

// labelSep is what goes between an option's names and its label: nothing before an attached
// value ("--levels[=<N>]"), a space otherwise.
func labelSep(o *Opt) string {
	if o.AttachedOnly {
		return ""
	}
	return " "
}

func rowWidth(o *Opt) int {
	w := width(namePart(o))
	if l := labelPart(o); l != "" {
		w += width(l) + width(labelSep(o))
	}
	return w
}

// OptionRows formats options as "  -x, --xx <LABEL>   description" rows, the descriptions in one
// column. A description that would cross HelpColumns wraps under its column; when that column
// leaves fewer than 24, the description starts on the next line at an indent of 8.
func OptionRows(opts []Opt, p Painter) string {
	if len(opts) == 0 {
		return ""
	}
	w := 0
	for i := range opts {
		w = max(w, rowWidth(&opts[i]))
	}
	w += 3
	descCol := 2 + w
	below := HelpColumns-descCol < minDescription
	avail, cont := HelpColumns-descCol, strings.Repeat(" ", descCol)
	if below {
		avail, cont = HelpColumns-belowIndent, strings.Repeat(" ", belowIndent)
	}
	var b strings.Builder
	for i := range opts {
		o := &opts[i]
		desc := firstLine(o.Help)
		b.WriteString("  " + p.Paint(RoleCommandName, namePart(o)))
		if l := labelPart(o); l != "" {
			b.WriteString(labelSep(o) + p.Paint(RoleParamLabel, l))
		}
		fits := descCol+width(desc) <= HelpColumns
		lines := []string{desc}
		if !fits {
			lines = Wrap(desc, avail)
		}
		if !fits && below {
			b.WriteString("\n")
			for _, l := range lines {
				b.WriteString(cont + l + "\n")
			}
			continue
		}
		b.WriteString(strings.Repeat(" ", w-rowWidth(o)) + lines[0] + "\n")
		for _, l := range lines[1:] {
			b.WriteString(cont + l + "\n")
		}
	}
	return b.String()
}

// Wrap breaks text at spaces into lines of at most columns; a longer word stands alone.
func Wrap(text string, columns int) []string {
	var lines []string
	var line strings.Builder
	n := 0
	for _, word := range strings.Split(text, " ") {
		if n > 0 && n+1+width(word) > columns {
			lines = append(lines, line.String())
			line.Reset()
			n = 0
		}
		if n > 0 {
			line.WriteByte(' ')
			n++
		}
		line.WriteString(word)
		n += width(word)
	}
	return append(lines, line.String())
}

// FullHelp is the "jk --help" screen: tagline, usage, every visible command under its group
// (ungrouped ones last, sorted, under "Other commands:"), then the global options.
func (a *App) FullHelp(p Painter) string {
	byName := map[string]*Command{}
	var extra []Group // the headings Listed gives, in the order first met
	for _, c := range a.Commands {
		if c.Hidden {
			continue
		}
		if a.Listed != nil {
			listed, heading := a.Listed(c.Name)
			if !listed {
				continue
			}
			if heading != "" {
				i := slices.IndexFunc(extra, func(g Group) bool { return g.Heading == heading })
				if i < 0 {
					extra = append(extra, Group{Heading: heading})
					i = len(extra) - 1
				}
				extra[i].Names = append(extra[i].Names, c.Name)
			}
		}
		byName[c.Name] = c
	}
	regrouped := map[string]bool{}
	for _, g := range extra {
		for _, n := range g.Names {
			regrouped[n] = true
		}
	}
	var b strings.Builder
	b.WriteString(a.Tagline + "\n\n")
	b.WriteString(usage(a.Name, " <COMMAND> [OPTIONS]", p) + "\n")
	placed := map[string]bool{}
	rows := func(names []string) {
		w := 0
		for _, n := range names {
			w = max(w, width(n))
		}
		w += 4
		for _, n := range names {
			b.WriteString("  " + p.Paint(RoleCommandName, n) + strings.Repeat(" ", w-width(n)) + firstLine(byName[n].Help) + "\n")
			placed[n] = true
		}
	}
	for _, g := range append(slices.Clone(a.Groups), extra...) {
		var names []string
		for _, n := range g.Names {
			if _, ok := byName[n]; ok && (!regrouped[n] || slices.ContainsFunc(extra, func(x Group) bool { return x.Heading == g.Heading })) {
				names = append(names, n)
			}
		}
		if len(names) == 0 {
			continue
		}
		b.WriteString("\n" + p.Paint(RoleSectionHeading, g.Heading) + "\n")
		rows(names)
	}
	var leftover []string
	for n := range byName {
		if !placed[n] {
			leftover = append(leftover, n)
		}
	}
	if len(leftover) > 0 {
		slices.Sort(leftover)
		b.WriteString("\n" + p.Paint(RoleSectionHeading, "Other commands:") + "\n")
		rows(leftover)
	}
	b.WriteString("\n" + p.Paint(RoleSectionHeading, "Global options:") + "\n")
	b.WriteString(OptionRows(visible(a.Globals), p))
	return b.String()
}

// ShortHelp is the bare "jk" screen: tagline, usage, the curated ShortGroups, and a pointer at
// "jk --help".
func (a *App) ShortHelp(p Painter) string {
	byName := map[string]*Command{}
	for _, c := range a.Commands {
		if c.Hidden {
			continue
		}
		if a.Listed != nil {
			if listed, _ := a.Listed(c.Name); !listed {
				continue
			}
		}
		byName[c.Name] = c
	}
	nameW := 0
	for _, g := range a.ShortGroups {
		for _, n := range g.Names {
			if _, ok := byName[n]; ok {
				nameW = max(nameW, width(n))
			}
		}
	}
	descCol := 2 + nameW + 4
	var b strings.Builder
	b.WriteString(a.Tagline + "\n\n")
	b.WriteString(usage(a.Name, " <COMMAND> [OPTIONS]", p) + "\n\n")
	for i, g := range a.ShortGroups {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(p.Paint(RoleSectionHeading, g.Heading) + "\n")
		for _, n := range g.Names {
			c, ok := byName[n]
			if !ok {
				continue
			}
			b.WriteString("  " + p.Paint(RoleCommandName, n) + strings.Repeat(" ", descCol-2-width(n)) + firstLine(c.Help) + "\n")
		}
	}
	b.WriteString("\n" + p.Paint(RoleSectionHeading, "More commands:") + "\n")
	const ellipsis = "..."
	b.WriteString("  " + p.Paint(RoleParamLabel, ellipsis) + strings.Repeat(" ", max(0, descCol-2-len(ellipsis))) +
		"See all commands and options by running " + p.Paint(RoleCommandName, a.Name+" --help") + "\n")
	return b.String()
}
