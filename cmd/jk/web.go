package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// The verbs served over the daemon's HTTP surface: `jk web` (the dashboard's address) and
// `jk decide` (the decision queue an agent's destructive call waits in). Both find the endpoint
// and its token through daemon/status (http.url, http.tokenPath).

func (c *client) webCommands() []*args.Command {
	return []*args.Command{
		{
			Name: "web", Help: "Open the dashboard in a browser, signed in, and print its address", OutputFormats: machineFormats,
			Options: []args.Opt{
				args.Flag("Print the address only; open no browser", "-n", "--no-open"),
				args.Flag("With -O jsonl: include the daemon's bearer token (for an editor)", "-T", "--with-token"),
			},
			Run: c.cmdWeb,
		},
		{
			Name: "decide", Help: "List the decisions agents' calls wait on, or answer one", OutputFormats: machineFormats,
			Params: []args.Param{{Name: "id", Help: "The decision id the agent was given (none: list them)", Arity: args.ZeroOrOne}},
			Options: []args.Opt{
				args.Flag("Accept: let the call go ahead (the global --yes does the same)", "--accept"),
				args.Flag("Decline: the call does nothing", "-d", "--decline"),
			},
			Run: c.cmdDecide,
		},
	}
}

// webEndpoint is the daemon's HTTP base URL and bearer token, starting the daemon if need be.
func (c *client) webEndpoint(ctx context.Context) (string, string, error) {
	d, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return "", "", err
	}
	defer d.Close()
	var s protocol.StatusResult
	if err := d.Call(ctx, "daemon/status", protocol.StatusParams{}, &s); err != nil {
		return "", "", errors.New(errText(err))
	}
	if s.HTTP == nil || s.HTTP.URL == "" {
		why := "not served"
		if s.HTTP != nil && s.HTTP.Error != "" {
			why = s.HTTP.Error
		}
		return "", "", errors.New("the jk daemon is not serving HTTP (" + why + "); see `jk daemon status`")
	}
	tok, err := os.ReadFile(s.HTTP.TokenPath)
	if err != nil {
		return "", "", fmt.Errorf("reading the daemon's token: %w", err)
	}
	return s.HTTP.URL, strings.TrimSpace(string(tok)), nil
}

func (c *client) cmdWeb(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	base, tok, err := c.webEndpoint(ctx)
	if err != nil {
		return c.fail(con, "Web", err.Error())
	}
	signed := base + "#t=" + url.QueryEscape(tok)
	if d.Machine {
		// Machine output opens nothing, and carries the token only when asked.
		row := map[string]string{"url": base, "signedUrl": signed}
		if inv.IsSet("with-token") {
			row["token"] = tok
		}
		_ = output.NewPrinter(c.stdout).EmitObject("web", row)
		return tui.ExitOK
	}
	fmt.Fprintln(c.stdout, signed)
	// A browser opens for a person at a terminal only: a script reads the address.
	if inv.IsSet("no-open") || !d.Out.Live {
		return tui.ExitOK
	}
	if err := c.openBrowser(signed); err != nil {
		con.Err(con.ErrTheme().Dim("  Could not open a browser (" + err.Error() + "); copy the address above."))
	}
	return tui.ExitOK
}

// openBrowser hands u to $BROWSER, else the platform's opener (open, xdg-open, rundll32 on
// Windows), without waiting for it. JK_NO_BROWSER=1 opens nothing (tests, a headless session).
func (c *client) openBrowser(u string) error {
	if v, _ := c.env("JK_NO_BROWSER"); v == "1" {
		return errors.New("JK_NO_BROWSER=1")
	}
	var argv []string
	if b, _ := c.env("BROWSER"); strings.TrimSpace(b) != "" {
		argv = append(strings.Fields(b), u)
	} else {
		switch runtime.GOOS {
		case "darwin":
			argv = []string{"open", u}
		case "windows":
			argv = []string{"rundll32", "url.dll,FileProtocolHandler", u}
		default:
			argv = []string{"xdg-open", u}
		}
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() //nolint:errcheck // the browser lives on its own
	return nil
}

// apiCall is one JSON request to the daemon's /api.
func apiCall(ctx context.Context, method, base, tok, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(base, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

type decisionRow struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Question   string   `json:"question"`
	Detail     []string `json:"detail,omitempty"`
	Yes        string   `json:"yes,omitempty"`
	State      string   `json:"state"`
	AnsweredBy string   `json:"answeredBy,omitempty"`
}

func (c *client) cmdDecide(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	id := ""
	if pos := inv.Positionals(); len(pos) > 0 {
		id = strings.TrimSpace(pos[0])
	}
	yes, no := inv.IsSet("accept") || inv.IsSet("yes"), inv.IsSet("decline")
	if id == "" {
		if yes || no {
			return c.fail(con, "Decide", "name the decision to answer: jk decide <id> --accept (jk decide lists them)")
		}
		base, tok, err := c.webEndpoint(ctx)
		if err != nil {
			return c.fail(con, "Decide", err.Error())
		}
		var list struct {
			Decisions []decisionRow `json:"decisions"`
		}
		if err := apiCall(ctx, http.MethodGet, base, tok, "/api/decisions", nil, &list); err != nil {
			return c.fail(con, "Decide", err.Error())
		}
		if d.Machine {
			p := output.NewPrinter(c.stdout)
			for _, r := range list.Decisions {
				_ = p.EmitObject("decision", r)
			}
			return tui.ExitOK
		}
		if len(list.Decisions) == 0 {
			con.Out("(no decision is waiting)")
			return tui.ExitOK
		}
		tb := tui.NewTable("Decisions", "Id", "State", "Question")
		for _, r := range list.Decisions {
			tb.Row(r.ID, r.State, r.Question)
		}
		con.Out(append(tb.Lines(con.OutTheme()), con.OutTheme().Dim("Answer one with `jk decide <id> --accept` or `--decline`."))...)
		return tui.ExitOK
	}
	if yes && no {
		return c.fail(con, "Decide", "--accept or --decline, not both")
	}
	base, tok, err := c.webEndpoint(ctx)
	if err != nil {
		return c.fail(con, "Decide", err.Error())
	}
	path := "/api/decisions/" + url.PathEscape(id)
	var row decisionRow
	if yes || no {
		action := "accept"
		if no {
			action = "decline"
		}
		err = apiCall(ctx, http.MethodPost, base, tok, path, map[string]string{"action": action}, &row)
	} else {
		err = apiCall(ctx, http.MethodGet, base, tok, path, nil, &row)
	}
	if err != nil {
		return c.fail(con, "Decide", err.Error())
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("decision", row)
		return tui.ExitOK
	}
	lines := []string{row.Question}
	for _, l := range row.Detail {
		lines = append(lines, "  "+l)
	}
	switch row.State {
	case "open":
		if row.Yes != "" {
			lines = append(lines, "Accepting: "+row.Yes)
		}
		lines = append(lines, "Answer with `jk decide "+row.ID+" --accept` or `jk decide "+row.ID+" --decline`.")
	default:
		lines = append(lines, "State: "+row.State)
	}
	con.Out(lines...)
	return tui.ExitOK
}
