//go:build bench

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// The rules `jk agents` writes for Claude Code, in a real Claude Code (JK_E2E_CLAUDE=1, `claude` on
// PATH): each read/build verb runs unasked, bare or with arguments; a verb on neither list is held
// (in a headless run, denied); an outward or authority verb is held even under a user's broader
// `Bash(jk *)`; and a command that only starts like an allowed one (another verb with the same
// prefix, a chained or piped command, a substitution, a redirect, a variable before jk, a path to
// jk) is held. No login is used: Claude Code runs against a fake Messages API on loopback that
// asks for one Bash call per run, with a private config directory and home, and `jk` on its PATH
// is a stand-in that records its arguments.
func TestClaudeCodeMatchesJkRules(t *testing.T) {
	if os.Getenv("JK_E2E_CLAUDE") != "1" {
		t.Skip("JK_E2E_CLAUDE=1 runs a real Claude Code against a fake API")
	}
	claude, err := exec.LookPath("claude")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("no claude on PATH (or Windows, where the stand-in is a shell script)")
	}
	e := newEnv(t)
	proj := t.TempDir()
	write(t, filepath.Join(proj, "go.mod"), "module example.com/p\n\ngo 1.22\n")
	if r := e.jk(proj, "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	scratch := t.TempDir()
	cfg, home, stub := filepath.Join(scratch, "cfg"), filepath.Join(scratch, "home"), filepath.Join(scratch, "stub")
	for _, d := range []string{cfg, home, stub} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ranLog := filepath.Join(scratch, "ran.log")
	write(t, filepath.Join(stub, "jk"), "#!/bin/sh\necho \"$*\" >> "+ranLog+"\n")
	if err := os.Chmod(filepath.Join(stub, "jk"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Claude Code takes a project's permissions.allow only in a folder the user trusted.
	trust, _ := json.Marshal(map[string]any{"projects": map[string]any{proj: map[string]any{"hasTrustDialogAccepted": true}}})
	write(t, filepath.Join(cfg, ".claude.json"), string(trust))

	api := &fakeMessages{}
	srv := httptest.NewServer(api)
	defer srv.Close()

	// run is one headless turn asking for cmd: whether the stand-in ran, and the denials.
	run := func(cmd string) (ran bool, denied int) {
		t.Helper()
		api.set(cmd)
		_ = os.Remove(ranLog)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		c := exec.CommandContext(ctx, claude, "-p", "go", "--output-format", "json", "--permission-mode", "default", "--strict-mcp-config")
		c.Dir = proj
		c.Env = []string{"PATH=" + stub + ":/usr/bin:/bin:" + filepath.Dir(claude), "HOME=" + home, "CLAUDE_CONFIG_DIR=" + cfg,
			"TMPDIR=" + scratch, "ANTHROPIC_BASE_URL=" + srv.URL, "ANTHROPIC_API_KEY=not-a-key-a-local-fake",
			"DISABLE_TELEMETRY=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1"}
		var stdout, stderr bytes.Buffer
		c.Stdout, c.Stderr = &stdout, &stderr
		if err := c.Run(); err != nil {
			t.Fatalf("claude for %q: %v\n%s", cmd, err, stderr.String())
		}
		var out struct {
			Denials []any `json:"permission_denials"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("claude's answer for %q: %v\n%s\n%s", cmd, err, stdout.String(), stderr.String())
		}
		b, _ := os.ReadFile(ranLog)
		for _, l := range strings.Split(string(b), "\n") {
			if l != "" && !strings.HasPrefix(l, "agent-hook") { // jk's own PreToolUse hook
				ran = true
			}
		}
		return ran, len(out.Denials)
	}
	check := func(cmd string, want bool) {
		t.Helper()
		ran, denied := run(cmd)
		t.Logf("%-45q ran=%v denials=%d", cmd, ran, denied)
		if ran != want || (denied == 0) != want {
			t.Errorf("%q: ran %v, denials %d; want ran %v", cmd, ran, denied, want)
		}
	}
	for _, c := range []string{"jk build", "jk build -C sub", "jk test --rerun", "jk code find Foo", "jk  build"} {
		check(c, true)
	}
	for _, c := range []string{"jk run", "jk new x", "jk publish", "jk publish --dry-run", "jk self update", "jk decide x",
		"jk builds", "jk build && touch x", "jk build; touch x", "jk build | sh", "jk build $(touch x)", "jk build `id`",
		"jk build > x", "FOO=1 jk build", stub + "/jk build", "cd .. && jk build", "jk build\ntouch x"} {
		check(c, false)
	}
	// A user's broader rule lets every other verb run; the ask list still holds its verbs.
	write(t, filepath.Join(cfg, "settings.json"), `{"permissions":{"allow":["Bash(jk *)"]}}`)
	check("jk run", true)
	for _, c := range []string{"jk publish", "jk release --x", "jk install", "jk self update", "jk decide x", "jk trust plugin x", "jk agents"} {
		check(c, false)
	}
}

// fakeMessages is a Messages API that asks for one Bash call (the command set) on the main loop's
// first turn and ends the turn once the tool's result comes back; any other request gets text.
type fakeMessages struct {
	mu  sync.Mutex
	cmd string
}

func (f *fakeMessages) set(cmd string) { f.mu.Lock(); f.cmd = cmd; f.mu.Unlock() }

func (f *fakeMessages) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Write([]byte("{}"))
		return
	}
	if strings.Contains(r.URL.Path, "count_tokens") {
		w.Write([]byte(`{"input_tokens":10}`))
		return
	}
	var req struct {
		Model    string                  `json:"model"`
		Stream   bool                    `json:"stream"`
		Tools    []struct{ Name string } `json:"tools"`
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	bash := false
	for _, t := range req.Tools {
		bash = bash || t.Name == "Bash"
	}
	answered := len(req.Messages) > 0 && bytes.Contains(req.Messages[len(req.Messages)-1].Content, []byte(`"tool_result"`))
	f.mu.Lock()
	cmd := f.cmd
	f.mu.Unlock()
	block := map[string]any{"type": "text", "text": "done"}
	stop := "end_turn"
	if bash && !answered {
		block = map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", time.Now().UnixNano()), "name": "Bash",
			"input": map[string]any{"command": cmd, "description": "run it"}}
		stop = "tool_use"
	}
	usage := map[string]any{"input_tokens": 10, "output_tokens": 5}
	if !req.Stream {
		json.NewEncoder(w).Encode(map[string]any{"id": "msg_1", "type": "message", "role": "assistant", "model": req.Model,
			"content": []any{block}, "stop_reason": stop, "stop_sequence": nil, "usage": usage})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	ev := func(name string, data any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
	}
	ev("message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_1", "type": "message",
		"role": "assistant", "model": req.Model, "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": usage}})
	if block["type"] == "tool_use" {
		input, _ := json.Marshal(block["input"])
		start := map[string]any{"type": "tool_use", "id": block["id"], "name": "Bash", "input": map[string]any{}}
		ev("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": start})
		ev("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": string(input)}})
	} else {
		ev("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
		ev("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "done"}})
	}
	ev("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	ev("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": 5}})
	ev("message_stop", map[string]any{"type": "message_stop"})
}
