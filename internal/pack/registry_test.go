package pack

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// A registry request names the call it serves, and is answered for that call's job: its workspace's
// manager, with its environment (a login a variable names) and its pack to ask for one; an offline
// call's sends nothing. An upload as a fetch.
func TestRegistryRequestsAreAnsweredForTheirJob(t *testing.T) {
	type seen struct{ pack, token string }
	var got map[string]seen
	note := func(root, what string) func(context.Context) {
		return func(ctx context.Context) { got[root+" "+what] = seen{PackOf(ctx), JobEnvOf(ctx)["REPO_TOKEN"]} }
	}
	mgr := func(root string) *Manager {
		c := Config{WorkspaceRoot: root, PackCaches: t.TempDir()}
		c.Fetch = func(ctx context.Context, _ string, _ protocol.FetchParams) (protocol.FetchResult, error) {
			note(root, "get")(ctx)
			return protocol.FetchResult{}, nil
		}
		c.Put = func(ctx context.Context, _ protocol.PutParams) (protocol.PutResult, error) {
			note(root, "put")(ctx)
			return protocol.PutResult{}, nil
		}
		return New(c)
	}
	first, second := mgr("/one"), mgr("/two")
	off := &offlineCalls{}
	defer off.serving("e1", callJob{env: map[string]string{"REPO_TOKEN": "made-up"}, root: "/two"})()
	defer off.serving("e2", callJob{root: "/two"})()
	defer off.begin("e2", true)()
	mux := rpc.NewMux()
	first.registryMethods("toy", off, &callWatches{}, func(root string) *Manager {
		if root == "/two" {
			return second
		}
		return first
	})(mux)
	call := func(method string, p any) error {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		_, err = mux.Handle(context.Background(), &rpc.Request{Method: method, Params: raw})
		return err
	}
	file := filepath.Join(t.TempDir(), "f")
	for _, c := range []struct {
		token, root string
		want        seen
		offline     bool
	}{
		{token: "e1", root: "/two", want: seen{"toy", "made-up"}},
		{token: "", root: "/one", want: seen{"toy", ""}},
		{token: "e2", offline: true},
	} {
		got = map[string]seen{}
		for what, err := range map[string]error{
			"get": call("fetch/get", protocol.FetchParams{URL: "https://r.example/a?k=made-up", Token: c.token}),
			"put": call("fetch/put", protocol.PutParams{URL: "https://r.example/a?k=made-up", Token: c.token, Path: file}),
		} {
			if c.offline {
				if err == nil || !strings.Contains(err.Error(), "offline") || strings.Contains(err.Error(), "made-up") || len(got) != 0 {
					t.Errorf("%s of an offline call: %v, sent %v", what, err, got)
				}
				continue
			}
			if err != nil || got[c.root+" "+what] != c.want {
				t.Errorf("%s under %q: %v, answered as %v, want %s %v", what, c.token, err, got, c.root, c.want)
			}
		}
	}
}
