package pipeline

import (
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// A pack host serves every terminal with the environment of the one that started jkd: what a request
// asks of the environment is its own terminal's. A secret of it is in no answer, nor in jkd's log.
func TestAPackAnswersInTheEnvironmentOfItsAsker(t *testing.T) {
	const token = "s3cr3t-of-the-asker"
	host := &includingHost{d: protocol.Descriptor{Pack: "demo", Version: "1", Contract: protocol.ContractVersion, Depth: protocol.DepthIntercept, Resolution: "none",
		NativeFiles: []protocol.NativeFile{{Pattern: "other.build", Role: "import"}}, Methods: []string{"project/import", "project/templates", "project/new", "tool/resolve"}}}
	var got protocol.JobEnvResult
	var sent json.RawMessage
	ask := func(ctx context.Context, params json.RawMessage) {
		sent, got = params, protocol.JobEnvResult{}
		var p struct{ Token string }
		if err := json.Unmarshal(params, &p); err != nil {
			t.Error(err)
		}
		if err := host.jkd().Call(ctx, "job/env", protocol.JobEnvParams{All: true, Token: p.Token}, &got); err != nil {
			t.Error(err)
		}
	}
	host.more = func(mux *rpc.Mux) {
		mux.Register("project/import", rpc.Typed(func(ctx context.Context, raw json.RawMessage) (protocol.ImportResult, error) {
			ask(ctx, raw)
			return protocol.ImportResult{Exit: 1, Error: "401 for " + got.Vars["REPO_TOKEN"], Issues: []string{"proxy http://ci:pr0xy-pass@p.invalid:1"}}, nil
		}))
		mux.Register("project/templates", rpc.Typed(func(ctx context.Context, raw json.RawMessage) (protocol.TemplatesResult, error) {
			ask(ctx, raw)
			return protocol.TemplatesResult{}, nil
		}))
		mux.Register("tool/resolve", rpc.Typed(func(ctx context.Context, raw json.RawMessage) (protocol.ToolResolveResult, error) {
			ask(ctx, raw)
			return protocol.ToolResolveResult{Argv: []string{"x"}}, nil
		}))
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"other.build": "x\n"})
	held := secrets.New()
	var p *Pipeline
	open := func() {
		// Of its own for each method: the test's host keeps the connection it was given last.
		var err error
		p, err = New(Config{Home: t.TempDir(), HelperDir: t.TempDir(), Held: held, InProcess: []InProcessPack{{Descriptor: host.d, New: func() InProcessHost { return host }}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	env := map[string]string{"PATH": "/bin", "OTHER_TOOL_HOME": "/of/the/asker", "REPO_TOKEN": token, "HTTPS_PROXY": "http://ci:pr0xy-pass@p.invalid:1"}
	for name, call := range map[string]func(env map[string]string) error{
		"import": func(env map[string]string) error {
			r, err := p.ProjectImport(ctx, protocol.ImportParams{Dir: dir, Out: filepath.Join(t.TempDir(), "jk.toml"), Env: env})
			if b, _ := json.Marshal(r); env != nil && (strings.Contains(string(b), token) || strings.Contains(string(b), "pr0xy-pass") || !strings.Contains(r.Error, "401 for ***")) {
				t.Errorf("the answer: %s", b)
			}
			return err
		},
		"templates": func(env map[string]string) error {
			_, err := p.ProjectTemplates(ctx, protocol.TemplatesParams{Dir: dir, Env: env})
			return err
		},
		"tool": func(env map[string]string) error {
			_, err := p.ResolveTool(ctx, protocol.ToolResolveParams{Spec: "x", Dir: dir, Env: env})
			return err
		},
	} {
		open()
		if err := call(env); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Unknown || !maps.Equal(got.Vars, env) {
			t.Errorf("%s: the pack is told %v", name, got.Vars)
		}
		if strings.Contains(string(sent), token) || strings.Contains(string(sent), "of/the/asker") {
			t.Errorf("%s: the request itself carries the environment: %s", name, sent)
		}
		if err := call(nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !got.Unknown {
			t.Errorf("%s: an asker without an environment is answered with one: %v", name, got.Vars)
		}
		p.Close(ctx)
	}
	if log := held.String("x " + token + " pr0xy-pass"); strings.Contains(log, token) || strings.Contains(log, "pr0xy-pass") {
		t.Errorf("jkd's log would hold %q", log)
	}
}
