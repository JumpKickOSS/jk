// Package args is jk's argument parser and dispatcher: a declarative command model, a
// recursive-descent argv parser with unique-prefix abbreviation, help rendering, and dispatch to
// a handler.
//
// The model knows no verbs of its own. Callers register commands, global options and verb
// aliases on an App; the parser and dispatcher apply the same grammar to whatever is registered.
//
// # Grammar
//
//   - A token that does not start with "-", or is exactly "-", is positional.
//   - "--" ends option parsing; everything after it is positional.
//   - "--name" and "--name=value" name a long option. The name may be any unique prefix of an
//     option's names; an exact name always wins over a prefix, and names that
//     bind the same option never make a prefix ambiguous.
//   - "--no-name" turns off a negatable flag "--name" (exact or unique prefix of it).
//   - A flag given an inline value reads it as a boolean (true/false, yes/no, on/off, 1/0).
//   - "-abc" is a cluster of short flags; a value-taking short option ends the cluster and takes
//     the rest of the token, or the next token. Short names are never prefix-matched.
//   - A value is never taken from a following token that looks like an option ("-x", "--x");
//     the error names the spelling that carries it ("--opt=-v", "-m-core").
//   - An option without a value but with a fallback takes the fallback. An attached one
//     ("--levels[=<N>]") takes its value only as "--levels=N", never from the next token; a number
//     there is refused, being its value or a positional.
//
// Commands and subcommands resolve by exact name, alias, or unique prefix the same way.
// Verb aliases are an exact rewrite of the command word only and never join prefix matching.
package args
