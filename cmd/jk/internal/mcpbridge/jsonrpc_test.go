package mcpbridge

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"testing"
)

func TestWithProgressToken(t *testing.T) {
	big := `{"jsonrpc":"2.0","id":9007199254740993,"method":"tools/call","params":` +
		`{"name":"q\"}","arguments":{"n":12345678901234567891,"f":1.50e3,"l":[1, {}]}}}`
	tests := []struct {
		name, line, want string
	}{
		{"no params", `{"id":1}`, `{"params":{"_meta":{"progressToken":"t"}},"id":1}`},
		{"empty params", `{"id":1,"params":{}}`, `{"id":1,"params":{"_meta":{"progressToken":"t"}}}`},
		{"meta without token", `{"params":{"_meta":{"other":2}}}`, `{"params":{"_meta":{"progressToken":"t","other":2}}}`},
		{"token replaced", `{"params":{"_meta":{"progressToken":7}}}`, `{"params":{"_meta":{"progressToken":"t"}}}`},
		{"params not an object", `{"params":[1]}`, `{"params":{"_meta":{"progressToken":"t"}}}`},
		{"meta not an object", `{"params":{"_meta":null}}`, `{"params":{"_meta":{"progressToken":"t"}}}`},
		{"repeated key: the last", `{"params":{},"params":{"a":1}}`, `{"params":{},"params":{"_meta":{"progressToken":"t"},"a":1}}`},
		{
			"integral arguments and id untouched",
			`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"quick","arguments":{"timeout_s":60}}}`,
			`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"_meta":{"progressToken":"t"},"name":"quick","arguments":{"timeout_s":60}}}`,
		},
		{
			"numbers past 2^53 and odd spellings byte for byte", big,
			`{"jsonrpc":"2.0","id":9007199254740993,"method":"tools/call","params":{"_meta":{"progressToken":"t"},` +
				`"name":"q\"}","arguments":{"n":12345678901234567891,"f":1.50e3,"l":[1, {}]}}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := withProgressToken(tt.line, `"t"`); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}

	t.Run("whitespace", func(t *testing.T) {
		got := withProgressToken(` { "id" : 3 , "params" : { "_meta" : { } } } `, `"t"`)
		var v struct {
			Params struct {
				Meta map[string]string `json:"_meta"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(got), &v); err != nil || v.Params.Meta["progressToken"] != "t" {
			t.Errorf("got %s (%v)", got, err)
		}
	})
}

func TestIDKey(t *testing.T) {
	tests := []struct {
		id   string
		want string
		ok   bool
	}{
		{`5`, "n:5", true},
		{`5.0`, "n:5", true},
		{`5e0`, "n:5", true},
		{`"5"`, "s:5", true},
		{`9007199254740993`, "n:9007199254740993", true},
		{`1.5`, "n:1.5", true},
		{`null`, "", false},
		{``, "", false},
	}
	for _, tt := range tests {
		got, ok := idKey(json.RawMessage(tt.id))
		if got != tt.want || ok != tt.ok {
			t.Errorf("idKey(%s) = %q, %v; want %q, %v", tt.id, got, ok, tt.want, tt.ok)
		}
	}
}

func TestErrorReply(t *testing.T) {
	tests := []struct {
		name, line, want string
	}{
		{"numeric id", `{"jsonrpc":"2.0","id":3,"method":"ping"}`, `{"jsonrpc":"2.0","id":3,"error":{"code":-32603,"message":"boom <x>"}}`},
		{"string id", `{"id":"a","method":"ping"}`, `{"jsonrpc":"2.0","id":"a","error":{"code":-32603,"message":"boom <x>"}}`},
		{"notification", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, ``},
		{"not JSON", `{nope`, `{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"boom <x>"}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := errorReply(tt.line, "boom <x>"); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestNeverDelivered(t *testing.T) {
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"connection refused", &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Err: errors.New("refused")}}, true},
		{"connect timeout", dial, true},
		{"read timeout", &url.Error{Op: "Post", Err: &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}}, false},
		{"reset", &net.OpError{Op: "read", Err: errors.New("connection reset by peer")}, false},
		{"discovery", discoveryError{errors.New("no daemon")}, false},
	}
	for _, tt := range tests {
		if got := neverDelivered(tt.err); got != tt.want {
			t.Errorf("%s: neverDelivered = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestOneLine(t *testing.T) {
	if got := oneLine("{\"a\":1,\r\n\"b\":2}"); got != `{"a":1,"b":2}` {
		t.Errorf("got %q", got)
	}
}
