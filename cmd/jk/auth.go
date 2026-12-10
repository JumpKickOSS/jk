package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
)

// `jk auth` logs jk in to a git forge (GitHub, GitLab, Gitea/Forgejo, Bitbucket): a token for
// its API and its HTTPS git remotes, stored by host in <home>/creds/forge (internal/creds, the Java
// engine's TokenStore layout, owner-only). The token is read from stdin (--with-token), never
// from an argument; the OAuth device flow the Java jk offered is not built here and says so. As
// with jk repo login, the client writes the store itself: no secret crosses the daemon's socket.
// Status and token find a token as the Java jk did: JK_<KIND>_TOKEN, the forge's own variables,
// its own CLI (gh, glab), then the store.

func (c *client) authCommands() []*args.Command {
	provider := args.Param{Name: "provider", Help: "github, gitlab, gitea (Forgejo, Codeberg) or bitbucket", Arity: args.One}
	host := args.Value("<HOST>", "The forge's host (required for Gitea/Forgejo; default the public instance)", "-s", "--host")
	return []*args.Command{{
		Name: "auth", Help: "Log in to a git forge (GitHub, GitLab, Gitea/Forgejo, Bitbucket)",
		Subcommands: []*args.Command{
			{
				Name: "login", Help: "Store a forge token (on stdin, with --with-token)", OutputFormats: machineFormats,
				Params: []args.Param{provider},
				Options: []args.Opt{host,
					args.Flag("Read the token from stdin (the device flow is not available in this jk)", "--with-token")},
				Run: c.cmdAuthLogin,
			},
			{
				Name: "logout", Help: "Remove a stored forge token", OutputFormats: machineFormats,
				Params: []args.Param{provider}, Options: []args.Opt{host},
				Run: c.cmdAuthLogout,
			},
			{
				Name: "status", Help: "Which forges jk has a token for, and where it comes from", OutputFormats: machineFormats,
				Params:  []args.Param{{Name: "provider", Help: "Limit to one provider (default: all)", Arity: args.ZeroOrOne}},
				Options: []args.Opt{host},
				Run:     c.cmdAuthStatus,
			},
			{
				Name: "token", Help: "Print the token jk would use for a forge (for scripts)",
				Params: []args.Param{provider}, Options: []args.Opt{host},
				Run: c.cmdAuthToken,
			},
		},
	}}
}

// forgeStore reads the verb's environment, never the process's: its token variables, its
// JK_FORGE_CLI, and the PATH a forge's own CLI is found on and run with.
func (c *client) forgeStore() creds.ForgeStore {
	return creds.ForgeStore{Dir: creds.ForgeDir(c.credStore().Dir), Env: c.environ()}
}

// forgeTarget is the forge and host an auth verb names.
func forgeTarget(inv *args.Invocation) (creds.Forge, string, error) {
	f, err := creds.ForgeByID(inv.Positionals()[0])
	if err != nil {
		return f, "", err
	}
	h, _ := inv.Value("host")
	host, err := creds.ForgeHost(f, h)
	return f, host, err
}

func (c *client) cmdAuthLogin(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	f, host, err := forgeTarget(inv)
	if err != nil {
		return c.fail(con, "Auth", err.Error())
	}
	if !inv.Has("with-token") {
		return c.fail(con, "Auth", "the browser (device flow) login is not available in this jk: pipe a token in, "+
			"printf %s \"$TOKEN\" | jk auth login "+f.ID+" --with-token")
	}
	in := c.stdin
	if in == nil {
		in = os.Stdin
	}
	b, err := io.ReadAll(io.LimitReader(in, 1<<20))
	if err != nil {
		return c.fail(con, "Auth", "could not read the token from stdin: "+err.Error())
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" || strings.ContainsAny(tok, "\r\n") {
		return c.fail(con, "Auth", "no token on stdin (one line: printf %s \"$TOKEN\" | jk auth login "+f.ID+" --with-token)")
	}
	s := c.forgeStore()
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return c.fail(con, "Auth", err.Error())
	}
	_, had, _ := s.Read(host)
	if err := transport.WriteOwnerOnly(s.Path(host), []byte(tok+"\n")); err != nil {
		return c.fail(con, "Auth", err.Error())
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("auth", map[string]any{"action": "login", "provider": f.ID, "host": host, "replaced": had})
		return tui.ExitOK
	}
	verb := "Stored"
	if had {
		verb = "Replaced"
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Auth", fmt.Sprintf("%s the %s token for %s", verb, f.Display, host)))
	if r, ok, _ := s.Resolve(f, host); ok && r.Source != creds.SourceStore {
		con.Hint(sourceText(r) + " wins over the stored token while set")
	}
	return tui.ExitOK
}

func (c *client) cmdAuthLogout(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	f, host, err := forgeTarget(inv)
	if err != nil {
		return c.fail(con, "Auth", err.Error())
	}
	ok, err := c.forgeStore().Clear(host)
	if err != nil {
		return c.fail(con, "Auth", err.Error())
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("auth", map[string]any{"action": "logout", "provider": f.ID, "host": host, "removed": ok})
		return tui.ExitOK
	}
	msg := "Removed the stored " + f.Display + " token for " + host + " (variables and the forge's own CLI are left alone)"
	if !ok {
		msg = "No " + f.Display + " token stored for " + host
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Auth", msg))
	return tui.ExitOK
}

func sourceText(t creds.ForgeToken) string {
	switch t.Source {
	case creds.SourceJkEnv, creds.SourceNativeEnv:
		return "$" + t.Var
	case creds.SourceNativeCLI:
		return "the forge's own CLI"
	}
	return "jk's store"
}

// cmdAuthStatus exits 0 when any forge checked has a token, else 1 (the Java jk's contract).
func (c *client) cmdAuthStatus(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	forges := creds.Forges
	if pos := inv.Positionals(); len(pos) == 1 {
		f, err := creds.ForgeByID(pos[0])
		if err != nil {
			return c.fail(con, "Auth", err.Error())
		}
		forges = []creds.Forge{f}
	}
	h, _ := inv.Value("host")
	s := c.forgeStore()
	found := false
	for _, f := range forges {
		row := map[string]any{"provider": f.ID}
		host, err := creds.ForgeHost(f, h)
		if err != nil {
			row["host"] = nil
			if d.Machine {
				_ = output.NewPrinter(c.stdout).EmitObject("auth", row)
			} else {
				con.Out(fmt.Sprintf("  %-14s (pass --host to check)", f.Display))
			}
			continue
		}
		row["host"] = host
		t, ok, err := s.Resolve(f, host)
		if ok {
			found = true
			row["source"] = t.Source
		}
		if err != nil {
			row["problem"] = err.Error()
		}
		if d.Machine {
			_ = output.NewPrinter(c.stdout).EmitObject("auth", row)
			continue
		}
		state := "not authenticated"
		if ok {
			state = "authenticated (" + sourceText(t) + ")"
		}
		if err != nil {
			state += " (" + err.Error() + ")"
		}
		con.Out(fmt.Sprintf("  %-14s %s: %s", f.Display, host, state))
	}
	if found {
		return tui.ExitOK
	}
	return 1
}

func (c *client) cmdAuthToken(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, false)
	con := c.console(d)
	defer con.Close()
	f, host, err := forgeTarget(inv)
	if err != nil {
		return c.fail(con, "Auth", err.Error())
	}
	t, ok, err := c.forgeStore().Resolve(f, host)
	if err != nil {
		return c.fail(con, "Auth", err.Error())
	}
	if !ok {
		return c.fail(con, "Auth", "no "+f.Display+" token for "+host+": jk auth login "+f.ID+" --with-token")
	}
	fmt.Fprintln(c.stdout, t.Token())
	return tui.ExitOK
}
