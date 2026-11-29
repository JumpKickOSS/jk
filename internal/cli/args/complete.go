package args

// CompletionOption is one option as a shell completion script offers it.
type CompletionOption struct {
	Names      []string `json:"names"`
	Help       string   `json:"help,omitempty"`
	TakesValue bool     `json:"takesValue,omitempty"`
	Label      string   `json:"label,omitempty"`
	Negatable  bool     `json:"negatable,omitempty"`
	Repeatable bool     `json:"repeatable,omitempty"`
	Choices    []string `json:"choices,omitempty"`
	Complete   Complete `json:"complete,omitempty"`
}

// CompletionParam is one positional parameter as a completion script offers it.
type CompletionParam struct {
	Name     string   `json:"name"`
	Variadic bool     `json:"variadic,omitempty"`
	Choices  []string `json:"choices,omitempty"`
	Complete Complete `json:"complete,omitempty"`
}

// CompletionCommand is one command and everything below it, hidden entries left out.
type CompletionCommand struct {
	Name        string              `json:"name"`
	Aliases     []string            `json:"aliases,omitempty"`
	Help        string              `json:"help,omitempty"`
	Options     []CompletionOption  `json:"options,omitempty"`
	Params      []CompletionParam   `json:"params,omitempty"`
	Subcommands []CompletionCommand `json:"subcommands,omitempty"`
	Passthrough bool                `json:"passthrough,omitempty"`
}

// Completion is the whole tree a completion script is generated from: the visible commands
// (with their aliases, which complete like their names) and the visible globals. Verb aliases are
// left out, as they are from help.
type Completion struct {
	Program  string              `json:"program"`
	Globals  []CompletionOption  `json:"globals,omitempty"`
	Commands []CompletionCommand `json:"commands"`
}

// Completion builds the completion tree.
func (a *App) Completion() Completion {
	return Completion{Program: a.Name, Globals: completionOptions(a.Globals), Commands: completionCommands(a.Commands)}
}

// TopLevelNames are the visible commands' names and aliases, in registration order.
func (a *App) TopLevelNames() []string {
	var out []string
	for _, c := range a.Commands {
		if c.Hidden {
			continue
		}
		out = append(out, c.Name)
		out = append(out, c.Aliases...)
	}
	return out
}

func completionCommands(cmds []*Command) []CompletionCommand {
	var out []CompletionCommand
	for _, c := range cmds {
		if c.Hidden {
			continue
		}
		cc := CompletionCommand{
			Name: c.Name, Aliases: c.Aliases, Help: firstLine(c.Help),
			Options: completionOptions(c.Options), Subcommands: completionCommands(c.Subcommands),
			Passthrough: c.Passthrough,
		}
		for _, p := range c.Params {
			if !p.Hidden {
				cc.Params = append(cc.Params, CompletionParam{Name: p.Name, Variadic: p.Arity.Variadic(), Choices: p.Choices, Complete: p.Complete})
			}
		}
		out = append(out, cc)
	}
	return out
}

func completionOptions(opts []Opt) []CompletionOption {
	var out []CompletionOption
	for _, o := range opts {
		if o.Hidden {
			continue
		}
		out = append(out, CompletionOption{
			Names: o.Names, Help: firstLine(o.Help), TakesValue: o.TakesValue, Label: o.Label,
			Negatable: o.Negatable, Repeatable: o.Repeatable, Choices: o.Choices, Complete: o.Complete,
		})
	}
	return out
}
