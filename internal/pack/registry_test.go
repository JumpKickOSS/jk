package pack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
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
	defer off.serving("e1", callJob{env: map[string]string{"REPO_TOKEN": "made-up"}, by: second})()
	defer off.serving("e2", callJob{by: second})()
	mux := rpc.NewMux()
	first.registryMethods("toy", off, &callWatches{}, func(token, _ string) (*Manager, error) {
		if m := off.jobOf(token).by; m != nil {
			return m, nil
		}
		return first, nil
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
		{token: "", offline: true}, // it may be e2's
	} {
		got = map[string]seen{}
		if c.token == "e2" {
			defer off.begin("e2", true)()
		}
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

type answeredError int

func (e answeredError) Error() string   { return fmt.Sprintf("https://r.example/a: HTTP %d", int(e)) }
func (e answeredError) HTTPStatus() int { return int(e) }

type deniedAnswer struct{ answeredError }

// storeError is a store refusing a request the pack signed.
type storeError struct{ answeredError }

func (storeError) StoreCode() string { return "AccessDenied" }

func (deniedAnswer) LoginSaid() string { return "realm corp: no login" }

// A registry's refusal reaches the pack with its status as a field, not in the message alone; a
// failure no registry answered carries none.
func TestRegistryRefusalCarriesItsStatus(t *testing.T) {
	fail := error(nil)
	m := New(Config{PackCaches: t.TempDir(),
		Fetch: func(context.Context, string, protocol.FetchParams) (protocol.FetchResult, error) {
			return protocol.FetchResult{}, fail
		},
		Put: func(context.Context, protocol.PutParams) (protocol.PutResult, error) {
			return protocol.PutResult{}, fail
		},
	})
	mux := rpc.NewMux()
	m.registryMethods("toy", &offlineCalls{}, &callWatches{}, func(string, string) (*Manager, error) { return m, nil })(mux)
	for _, c := range []struct {
		err  error
		data string
	}{
		{answeredError(403), `{"status":403}`},
		{deniedAnswer{401}, `{"status":401,"login":"realm corp: no login"}`},
		{fmt.Errorf("sent: %w", answeredError(429)), `{"status":429}`},
		{storeError{403}, `{"status":403,"code":"AccessDenied"}`},
		{answeredError(0), ""},
		{errors.New("connection refused"), ""},
	} {
		fail = c.err
		for _, method := range []string{"fetch/get", "fetch/put"} {
			_, err := mux.Handle(context.Background(), &rpc.Request{Method: method, Params: []byte(`{"url":"https://r.example/a"}`)})
			var e *rpc.Error
			data := ""
			if errors.As(err, &e) {
				data = string(e.Data)
			}
			if data != c.data || !strings.Contains(err.Error(), c.err.Error()) {
				t.Errorf("%s failing with %q: %v, data %q, want %q", method, c.err, err, data, c.data)
			}
		}
	}
}

// A host asks for a login, or a forge's token, for the call it serves: its workspace's manager
// answers, with the call's environment and the pack to ask. A login that may not be used is the
// error, and nothing of a login is in one.
func TestHostAsksForALogin(t *testing.T) {
	p := &hostProc{name: "toy", users: map[string]*Manager{}}
	refused := errors.New("creds/repo/corp: readable by other users")
	p.users["/two"] = New(Config{
		Login: func(ctx context.Context, realm, url string) (protocol.RegistryLogin, bool, error) {
			if PackOf(ctx) != "toy" || JobEnvOf(ctx)["REPO_TOKEN"] != "made-up" {
				t.Errorf("asked for pack %q with %v", PackOf(ctx), JobEnvOf(ctx))
			}
			switch realm {
			case "corp":
				return protocol.RegistryLogin{Scheme: "basic", Username: "ci", Secret: "made-up"}, true, nil
			case "open":
				return protocol.RegistryLogin{}, false, refused
			}
			return protocol.RegistryLogin{}, false, nil
		},
		ForgeToken: func(ctx context.Context, forge, host string) (string, bool, error) {
			return "made-up", forge == "github" && host == "github.com" && JobEnvOf(ctx)["REPO_TOKEN"] == "made-up", nil
		},
	})
	p.users["/one"] = New(Config{})
	defer p.off.serving("r1", callJob{env: map[string]string{"REPO_TOKEN": "made-up"}, by: p.users["/two"]})()
	mux := rpc.NewMux()
	p.loginMethods(mux)
	for _, c := range []struct {
		method, params string
		want           protocol.CredsLookupResult
		err            string
	}{
		{"creds/login", `{"realm":"corp","url":"https://r.example/m","token":"r1"}`, protocol.CredsLookupResult{Scheme: "basic", Username: "ci", Secret: "made-up"}, ""},
		{"creds/login", `{"realm":"none","url":"https://r.example/m","token":"r1"}`, protocol.CredsLookupResult{}, ""},
		{"creds/login", `{"realm":"open","url":"https://r.example/m","token":"r1"}`, protocol.CredsLookupResult{}, "readable by other users"},
		{"creds/login", `{"realm":"corp","url":"https://r.example/m"}`, protocol.CredsLookupResult{}, "serves several"},
		{"creds/login", `{"realm":"corp","url":"https://r.example/m","token":"r9","root":"/two"}`, protocol.CredsLookupResult{}, "is not running"},
		{"creds/login", `{"realm":"corp","url":"https://r.example/m","root":"/three"}`, protocol.CredsLookupResult{}, "serves no workspace"},
		{"creds/login", `{"realm":"corp","url":"https://r.example/m","token":"r9"}`, protocol.CredsLookupResult{}, "is not running"},
		{"creds/forge", `{"forge":"github","host":"github.com","token":"r9"}`, protocol.CredsLookupResult{}, "is not running"},
		{"creds/forge", `{"forge":"github","host":"github.com","token":"r1"}`, protocol.CredsLookupResult{Scheme: "bearer", Secret: "made-up"}, ""},
		{"creds/forge", `{"forge":"github","host":"ghe.example","token":"r1"}`, protocol.CredsLookupResult{}, ""},
	} {
		got, err := mux.Handle(context.Background(), &rpc.Request{Method: c.method, Params: []byte(c.params)})
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s %s: %v, want %q", c.method, c.params, err, c.err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, any(c.want)) {
			t.Errorf("%s %s: %v %v, want %v", c.method, c.params, got, err, c.want)
		}
	}
}

// TestJobEnv: job/env answers the variables a pack names out of the environment of the job its token
// names, never of another's or of one that has ended, and none jkd withholds from packs.
func TestJobEnv(t *testing.T) {
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "no_proxy", "all_proxy"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	t.Setenv("HTTPS_PROXY", "http://jkd.invalid")
	proxies := `"HTTPS_PROXY":"http://jkd.invalid"`
	if runtime.GOOS == "windows" { // where the two spellings are one variable
		proxies += `,"https_proxy":"http://jkd.invalid"`
	}
	m := New(Config{})
	off := &offlineCalls{}
	defer off.serving("r1", callJob{env: map[string]string{"A": "one", "B": "two"}, by: m})()
	defer off.serving("r2", callJob{by: m})()
	mux := rpc.NewMux()
	m.registryMethods("toy", off, nil, func(token, _ string) (*Manager, error) {
		if by := off.jobOf(token).by; by != nil {
			return by, nil
		}
		return nil, errors.New("is not running")
	})(mux)
	for _, c := range []struct {
		params string
		want   string
	}{
		{`{"names":["A","C"],"token":"r1"}`, `{"vars":{"A":"one"}}`},
		{`{"names":["A"],"token":"r2"}`, `{"unknown":true}`},
		{`{"all":true,"token":"r1"}`, `{"vars":{"A":"one","B":"two"}}`},
		{`{"all":true,"token":"r2"}`, `{"vars":{` + proxies + `},"unknown":true}`},
		{`{"names":["A"],"token":"r9"}`, "is not running"},
	} {
		got, err := mux.Handle(context.Background(), &rpc.Request{Method: "job/env", Params: []byte(c.params)})
		b, _ := json.Marshal(got)
		if err != nil {
			b = []byte(err.Error())
		}
		if string(b) != c.want {
			t.Errorf("%s: %s, want %s", c.params, b, c.want)
		}
	}
	if s := fmt.Sprintf("%v %#v", protocol.JobEnvResult{Vars: map[string]string{"A": "one"}}, protocol.JobEnvResult{Vars: map[string]string{"A": "one"}}); strings.Contains(s, "one") {
		t.Errorf("a printed answer holds a value: %s", s)
	}
}
