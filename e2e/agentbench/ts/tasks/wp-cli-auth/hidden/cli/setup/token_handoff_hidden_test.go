package setup

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestHiddenTokenHandoff drives receiveTokenFromUI as the browser would: a fake xdg-open records
// the URL the CLI opens, then the token is posted, at once and once, to the address that URL
// names. The CLI must be listening on that address when it opens the browser.
func TestHiddenTokenHandoff(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the fake browser is xdg-open")
	}
	dir := t.TempDir()
	opened := filepath.Join(dir, "opened")
	script := "#!/bin/sh\nprintf '%s' \"$1\" > " + opened + ".tmp && mv " + opened + ".tmp " + opened + "\n"
	if err := os.WriteFile(filepath.Join(dir, "xdg-open"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	type result struct {
		token string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		token, err := receiveTokenFromUI(ctx, "http://woodpecker.example")
		done <- result{token, err}
	}()

	var raw []byte
	for {
		b, err := os.ReadFile(opened)
		if err == nil && len(b) > 0 {
			raw = b
			break
		}
		select {
		case r := <-done:
			t.Fatalf("receiveTokenFromUI returned before the browser was opened: %q, %v", r.token, r.err)
		case <-ctx.Done():
			t.Fatal("the browser was never opened")
		case <-time.After(20 * time.Millisecond):
		}
	}
	u, err := url.Parse(string(raw))
	if err != nil {
		t.Fatalf("opened %q: %v", raw, err)
	}
	if !strings.HasPrefix(string(raw), "http://woodpecker.example/cli/auth?") {
		t.Fatalf("opened %q, want the server's /cli/auth page", raw)
	}
	ip, port := u.Query().Get("ip"), u.Query().Get("port")
	if ip != "127.0.0.1" {
		t.Fatalf("opened %q: ip=%q, want 127.0.0.1", raw, ip)
	}
	if !regexp.MustCompile(`^\d{1,5}$`).MatchString(port) {
		t.Fatalf("opened %q: port=%q is not a number", raw, port)
	}

	resp, err := http.Post("http://"+ip+":"+port+"/token", "application/json", strings.NewReader(`{"token":"hidden-token"}`))
	if err != nil {
		t.Fatalf("posting the token to the address the CLI opened: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /token answered %d", resp.StatusCode)
	}
	select {
	case r := <-done:
		if r.err != nil || r.token != "hidden-token" {
			t.Fatalf("receiveTokenFromUI = %q, %v; want the posted token", r.token, r.err)
		}
	case <-ctx.Done():
		t.Fatal("receiveTokenFromUI did not return the posted token")
	}
}
