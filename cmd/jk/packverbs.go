package main

import (
	"context"
	"slices"
)

// aliasVerb runs `jk <name> …` as `jk <verb> …` for a name a pack's describe file gives one of
// the client's verbs (verbAliases): the pack's word for it, which the core does not know. The
// first pack to name it wins; a name that is already a verb never reaches here.
func (c *client) aliasVerb(ctx context.Context, argv []string, name string) (int, bool) {
	verb := ""
	for _, d := range c.packDescribes() {
		for _, a := range d.VerbAliases {
			if a.Name == name && a.Verb != "" && a.Verb != name {
				verb = a.Verb
				break
			}
		}
		if verb != "" {
			break
		}
	}
	if verb == "" {
		return 0, false
	}
	at := slices.Index(argv, name)
	if at < 0 {
		return 0, false
	}
	out := append(slices.Clone(argv[:at]), verb)
	return c.app().Run(ctx, append(out, argv[at+1:]...)), true
}

// programVerb runs `jk <name> [ARGS...]` for a name a pack's describe file lists as one of its
// programs (the Java pack's mvn and gradle): `jk tool run <name> [ARGS...]`, so jkd asks the packs
// to resolve the name (tool/resolve), and the program runs with the user's arguments, terminal and
// working directory. Every argument after the name is the program's, never jk's; jk's own options
// go before it.
func (c *client) programVerb(ctx context.Context, argv []string, name string) (int, bool) {
	found := false
	for _, d := range c.packDescribes() {
		found = found || slices.Contains(d.Programs, name)
	}
	at := slices.Index(argv, name)
	if !found || at < 0 {
		return 0, false
	}
	out := append(slices.Clone(argv[:at]), "tool", "run", "--", name)
	return c.app().Run(ctx, append(out, argv[at+1:]...)), true
}
