// Package completion generates shell completion scripts from an [args.Completion] tree.
//
// Scripts are static: everything they offer (commands, aliases, nested subcommands, options,
// negated forms, choices, file and directory slots) is read from the tree when the script is
// generated, and the scripts never call back into the program. Regenerate them when the command
// set changes.
package completion

import (
	"fmt"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
)

// Shells are the shells a script can be generated for, in the order they are documented.
var Shells = []string{"bash", "zsh", "fish", "powershell"}

// Script returns the completion script of c for shell. "pwsh" is accepted for "powershell".
// The output is deterministic: the same tree always yields the same bytes.
func Script(shell string, c args.Completion) (string, error) {
	switch normalize(shell) {
	case "bash":
		return bashScript(c), nil
	case "zsh":
		return zshScript(c), nil
	case "fish":
		return fishScript(c), nil
	case "powershell":
		return powershellScript(c), nil
	}
	return "", unsupported(shell)
}

// FileName is the name a shell expects the script to be saved under: bash `<program>`, zsh
// `_<program>`, fish `<program>.fish` and PowerShell `<program>.ps1`.
func FileName(shell, program string) (string, error) {
	switch normalize(shell) {
	case "bash":
		return program, nil
	case "zsh":
		return "_" + program, nil
	case "fish":
		return program + ".fish", nil
	case "powershell":
		return program + ".ps1", nil
	}
	return "", unsupported(shell)
}

// Subdir is the directory name, under the completions root, that holds shell's script. It is
// "pwsh" for PowerShell.
func Subdir(shell string) (string, error) {
	switch s := normalize(shell); s {
	case "bash", "zsh", "fish":
		return s, nil
	case "powershell":
		return "pwsh", nil
	}
	return "", unsupported(shell)
}

// InstallHint returns the snippet that wires the scripts saved under dir/<Subdir>/ into the
// shell's startup file. dir is a shell expression for the completions root, for example
// "$HOME/.jk/store/completions". The snippet ends with a newline.
func InstallHint(shell string, program string, dir string) string {
	switch normalize(shell) {
	case "bash":
		file := dir + "/bash/" + program
		return "[ -f \"" + file + "\" ] && . \"" + file + "\"\n"
	case "zsh":
		return "fpath=(\"" + dir + "/zsh\" $fpath)\n"
	case "fish":
		d := dir + "/fish"
		return "if test -d \"" + d + "\"\n    set -gp fish_complete_path \"" + d + "\"\nend\n"
	case "powershell":
		file := dir + "/pwsh/" + program + ".ps1"
		return "if (Test-Path -LiteralPath \"" + file + "\") { . \"" + file + "\" }\n"
	}
	return ""
}

func normalize(shell string) string {
	if shell == "pwsh" {
		return "powershell"
	}
	return shell
}

func unsupported(shell string) error {
	return fmt.Errorf("unsupported shell `%s` (supported: %s, pwsh)", shell, strings.Join(Shells, ", "))
}

// node is one command in the flattened tree; the root has an empty path.
type node struct {
	path []string
	cmd  args.CompletionCommand
}

// key is the node's canonical path as one space-separated string, "" for the root.
func (n node) key() string { return strings.Join(n.path, " ") }

// flatten lists the root and every command below it, parents before children, in declaration
// order.
func flatten(c args.Completion) []node {
	var out []node
	var walk func(path []string, cmd args.CompletionCommand)
	walk = func(path []string, cmd args.CompletionCommand) {
		out = append(out, node{path: path, cmd: cmd})
		for _, s := range cmd.Subcommands {
			walk(append(append([]string(nil), path...), s.Name), s)
		}
	}
	walk(nil, args.CompletionCommand{Subcommands: c.Commands})
	return out
}

// names are a command's name followed by its aliases.
func names(c args.CompletionCommand) []string {
	return append([]string{c.Name}, c.Aliases...)
}

// negated is the "--no-" form of a negatable option, built on its longest "--" name; empty when
// the option is not negatable or has no long name.
func negated(o args.CompletionOption) string {
	if !o.Negatable {
		return ""
	}
	long := ""
	for _, n := range o.Names {
		if strings.HasPrefix(n, "--") && len(n) > len(long) {
			long = n
		}
	}
	if long == "" {
		return ""
	}
	return "--no-" + long[2:]
}

// optionWords are every spelling of o a script offers.
func optionWords(o args.CompletionOption) []string {
	w := append([]string(nil), o.Names...)
	if n := negated(o); n != "" {
		w = append(w, n)
	}
	return w
}

// allOptionWords lists the spellings of every option in opts.
func allOptionWords(opts []args.CompletionOption) []string {
	var w []string
	for _, o := range opts {
		w = append(w, optionWords(o)...)
	}
	return w
}

// valueKind says what follows an option or fills a parameter slot.
type valueKind int

const (
	kindAny     valueKind = iota // free text: offer nothing
	kindChoices                  // one of a fixed list
	kindFile                     // a file path
	kindDir                      // a directory path
)

// kind classifies a value slot. Choices win over Complete, as a fixed list is the stronger hint.
func kind(choices []string, c args.Complete) valueKind {
	switch {
	case len(choices) > 0:
		return kindChoices
	case c == args.CompleteFile:
		return kindFile
	case c == args.CompleteDir:
		return kindDir
	}
	return kindAny
}

// paramSlots maps positional index (0-based) to its parameter; a variadic last parameter covers
// every later position, reported by the second result.
func paramSlots(c args.CompletionCommand) (slots []args.CompletionParam, variadicTail bool) {
	for i, p := range c.Params {
		slots = append(slots, p)
		if p.Variadic && i == len(c.Params)-1 {
			variadicTail = true
		}
	}
	return slots, variadicTail
}

// ident turns s into a shell identifier fragment.
func ident(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// posixQuote single-quotes s for sh, bash and zsh.
func posixQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// fishQuote single-quotes s for fish, where only \ and ' escape inside single quotes.
func fishQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return "'" + strings.ReplaceAll(s, "'", `\'`) + "'"
}

// psQuote single-quotes s for PowerShell.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
