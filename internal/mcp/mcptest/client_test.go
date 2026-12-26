package mcptest

import (
	"testing"
)

func TestToolResultOf(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		text    string
		isError bool
		code    int
	}{
		{`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"OK"}]}}`, "OK", false, 0},
		{`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"no"}],"isError":true}}`, "no", true, 0},
		{`{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"unknown tool: x"}}`, "", false, -32602},
	} {
		m, err := parse([]byte(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		r := ToolResultOf(m)
		code := 0
		if r.Err != nil {
			code = r.Err.Code
		}
		if r.Text != tc.text || r.IsError != tc.isError || code != tc.code {
			t.Errorf("%s: %+v", tc.raw, r)
		}
	}
}
