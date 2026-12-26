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
	"runtime"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// The verb served over the daemon's HTTP surface: `jk web` (the dashboard's address). It finds the
// endpoint and its token through daemon/status (http.url, http.tokenPath).

func (c *client) webCommands() []*args.Command {
	return []*args.Command{
		{
			Name: "web", Help: "Open the dashboard in a browser, signed in, and print an address that signs in once", OutputFormats: machineFormats,
			Options: []args.Opt{
				args.Flag("Print the address only; open no browser", "-n", "--no-open"),
				args.Flag("With -O jsonl: include a sign-in address and the daemon's bearer token (for an editor)", "-T", "--with-token"),
			},
			Run: c.cmdWeb,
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

// signInCode asks the daemon for a code that signs one page in, once.
func signInCode(ctx context.Context, base, tok string) (string, error) {
	var out struct {
		Code string `json:"code"`
	}
	if err := apiCall(ctx, http.MethodPost, base, tok, "/api/signin/codes", nil, &out); err != nil {
		return "", fmt.Errorf("asking the daemon for a sign-in address: %w", err)
	}
	return out.Code, nil
}

// cmdWeb prints an address that signs one page in (`#c=<code>`), and at a terminal opens another in
// a browser. The daemon's token is in neither: an address is kept by a terminal, a transcript and
// the process list of whatever opens it. Only -T prints it.
func (c *client) cmdWeb(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	base, tok, err := c.webEndpoint(ctx)
	if err != nil {
		return c.fail(con, "Web", err.Error())
	}
	signed := func() (string, error) {
		code, err := signInCode(ctx, base, tok)
		return base + "#c=" + url.QueryEscape(code), err
	}
	if d.Machine {
		// Machine output opens nothing, and signs nobody in unless asked.
		row := map[string]string{"url": base}
		if inv.IsSet("with-token") {
			if row["signedUrl"], err = signed(); err != nil {
				return c.fail(con, "Web", err.Error())
			}
			row["token"] = tok
		}
		_ = output.NewPrinter(c.stdout).EmitObject("web", row)
		return tui.ExitOK
	}
	address, err := signed()
	if err != nil {
		return c.fail(con, "Web", err.Error())
	}
	fmt.Fprintln(c.stdout, address)
	// A browser opens for a person at a terminal only: a script reads the address.
	if inv.IsSet("no-open") || !d.Out.Live {
		return tui.ExitOK
	}
	// The browser's is another: the one printed is still good for a person who copies it.
	if address, err = signed(); err == nil {
		err = c.openBrowser(address)
	}
	if err != nil {
		con.ErrHint("no browser opened (" + err.Error() + "): copy the address above")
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
	cmd := proc.Command(argv[0], argv[1:]...)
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
