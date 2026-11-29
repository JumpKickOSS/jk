package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
)

// `jk repo login <id>` stores a package repository's login in jkd's credential store
// (<home>/creds, internal/creds: the Java engine's record format, owner-only), bound to the
// repository's URLs: jkd sends it only to those origins, on a download or upload a pack names by
// the repository's id (its realm). The secret is read from stdin, never from an argument; with
// --username it is the password of a basic login, else a bearer token. `jk repo logout <id>`
// removes it; `jk repo list` shows the stored logins, never a secret. The client writes the store
// itself: no secret crosses the daemon's socket.

func (c *client) repoCommands() []*args.Command {
	return []*args.Command{{
		Name: "repo", Help: "Store and remove package repository logins",
		Subcommands: []*args.Command{
			{
				Name: "login", Help: "Store a repository's login (the secret on stdin)", OutputFormats: machineFormats,
				Params: []args.Param{{Name: "id", Help: "The repository's id (as the project's manifest names it), or its host", Arity: args.One}},
				Options: []args.Opt{
					args.Value("<USER>", "A basic login's username (stdin is then the password; else a token)", "-s", "--username"),
					args.Value("<URL>", "A URL the login is for (repeatable; default https://<id> when the id is a host)", "-U", "--url").Repeat(),
				},
				Run: c.cmdRepoLogin,
			},
			{
				Name: "logout", Help: "Remove a repository's stored login", OutputFormats: machineFormats,
				Params: []args.Param{{Name: "id", Help: "The repository's id", Arity: args.One}},
				Run:    c.cmdRepoLogout,
			},
			{
				Name: "list", Aliases: []string{"status"}, Help: "The stored logins (never a secret)", OutputFormats: machineFormats,
				Run: c.cmdRepoList,
			},
		},
	}}
}

func (c *client) credStore() creds.Store {
	return creds.Store{Dir: filepath.Join(c.jkHome(), "creds")}
}

// hostAsURL is https://<id> when the id reads as a host (a dotted name or host:port), else "".
func hostAsURL(id string) string {
	if !strings.ContainsAny(id, ".:") || strings.ContainsAny(id, "/@ ") {
		return ""
	}
	return "https://" + id
}

func (c *client) cmdRepoLogin(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	id := inv.Positionals()[0]
	urls := inv.Values("url")
	if len(urls) == 0 {
		if u := hostAsURL(id); u != "" {
			urls = []string{u}
		}
	}
	if len(urls) == 0 {
		return c.fail(con, "Repo", "say which URL the login for '"+id+"' is for: --url <repository-url> (jkd does not read a pack's repository tables for it)")
	}
	in := c.stdin
	if in == nil {
		in = os.Stdin
	}
	b, err := io.ReadAll(io.LimitReader(in, 1<<20))
	if err != nil {
		return c.fail(con, "Repo", "could not read the secret from stdin: "+err.Error())
	}
	user, _ := inv.Value("username")
	user = strings.TrimSpace(user)
	secret := strings.TrimRight(string(b), "\r\n")
	if user == "" {
		secret = strings.TrimSpace(secret)
	}
	if strings.TrimSpace(secret) == "" {
		what := "token"
		if user != "" {
			what = "password"
		}
		return c.fail(con, "Repo", "no "+what+" on stdin (pipe it in: printf %s \"$TOKEN\" | jk repo login "+id+")")
	}
	s := c.credStore()
	path, err := s.RepoPath(id)
	if err != nil {
		return c.fail(con, "Repo", err.Error())
	}
	rec, origins, err := creds.Record(creds.Login{Username: user, Secret: secret}, urls)
	if err != nil {
		return c.fail(con, "Repo", err.Error())
	}
	if err := transport.WriteOwnerOnly(path, rec); err != nil {
		return c.fail(con, "Repo", err.Error())
	}
	kind := "token"
	if user != "" {
		kind = "basic"
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("login", creds.Stored{Kind: "repo", Name: id, Scheme: map[bool]string{true: "basic", false: "bearer"}[user != ""], Origins: origins})
		return tui.ExitOK
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Login",
		fmt.Sprintf("Stored %s credentials for repository '%s', sent only to %s", kind, id, strings.Join(origins, ", "))))
	return tui.ExitOK
}

func (c *client) cmdRepoLogout(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	id := inv.Positionals()[0]
	ok, err := c.credStore().Remove(id)
	if err != nil {
		return c.fail(con, "Repo", err.Error())
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("logout", map[string]any{"name": id, "removed": ok})
		return tui.ExitOK
	}
	msg := "Removed the stored login for repository '" + id + "'"
	if !ok {
		msg = "No login stored for repository '" + id + "'"
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Logout", msg))
	return tui.ExitOK
}

func (c *client) cmdRepoList(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	ls, err := c.credStore().List()
	if err != nil {
		return c.fail(con, "Repo", err.Error())
	}
	if d.Machine {
		for _, l := range ls {
			_ = output.NewPrinter(c.stdout).EmitObject("login", l)
		}
		return tui.ExitOK
	}
	for _, l := range ls {
		line := fmt.Sprintf("  %-4s %-24s %-6s %s", l.Kind, l.Name, l.Scheme, strings.Join(l.Origins, " "))
		if l.Problem != "" {
			line += "  (" + l.Problem + ")"
		}
		con.Out(line)
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Repo", fmt.Sprintf("%d stored logins in %s", len(ls), c.credStore().Dir)))
	return tui.ExitOK
}
