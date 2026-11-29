package mcptest

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
)

// echoServer answers every request with its method and answers server
// requests nobody makes; it is just enough to drive the client.
func echoServer(_ context.Context, r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		m, err := parse(sc.Bytes())
		if err != nil || m.ID == nil {
			continue
		}
		if m.Method == "notify-me" {
			fmt.Fprintf(w, `{"jsonrpc":"2.0","method":"notifications/message","params":{"n":1}}`+"\n")
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"method":%q}}`+"\n", m.ID, m.Method)
	}
	return sc.Err()
}

func TestStdioClient(t *testing.T) {
	c, s := NewStdio(t, echoServer)
	for _, method := range []string{"ping", "tools/list", "notify-me"} {
		m := c.Request(method, nil)
		if !m.IsResponse() || m.ResultMap()["method"] != method {
			t.Errorf("%s: %s", method, m.Raw)
		}
	}
	if n := <-c.Notes; n.Method != "notifications/message" {
		t.Errorf("note %s", n.Raw)
	}
	if m := s.Raw(`{"jsonrpc":"2.0","id":"x","method":"raw"}`, `"x"`); !strings.Contains(string(m.Raw), `"raw"`) {
		t.Errorf("raw: %s", m.Raw)
	}
	if err := s.CloseInput(); err != nil {
		t.Fatal(err)
	}
}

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
