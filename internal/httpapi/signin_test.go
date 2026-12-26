package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// signInAt posts code and returns the status and the token answered.
func signInAt(t *testing.T, ts *httptest.Server, body string, h map[string]string) (int, string) {
	t.Helper()
	if h == nil {
		h = map[string]string{}
	}
	h["Authorization"] = "" // the page has no token yet
	resp := req(t, ts, "POST", "/api/signin", body, h)
	text := readAll(t, resp)
	if resp.StatusCode != 200 && strings.Contains(text, testToken) {
		t.Errorf("a refusal carries the token: %s", text)
	}
	var out struct{ Token string }
	_ = json.Unmarshal([]byte(text), &out)
	return resp.StatusCode, out.Token
}

// A code, which only the token's holder gets, signs one page in once, for two minutes, and only a
// page of this daemon's own.
func TestSignInCodes(t *testing.T) {
	s, ts, _ := testServer(t, nil)
	at := time.UnixMilli(1_800_000_000_000)
	s.codes.now = func() time.Time { return at }
	mint := func() string {
		t.Helper()
		resp := req(t, ts, "POST", "/api/signin/codes", "", map[string]string{"Authorization": "Bearer " + testToken})
		var out struct{ Code string }
		if err := json.Unmarshal([]byte(readAll(t, resp)), &out); err != nil || resp.StatusCode != 200 || len(out.Code) < 40 || out.Code == testToken {
			t.Fatalf("a code: %d %v", resp.StatusCode, err)
		}
		return out.Code
	}
	if resp := req(t, ts, "POST", "/api/signin/codes", "", map[string]string{"Authorization": ""}); resp.StatusCode != 401 {
		t.Errorf("a code without the token: %d", resp.StatusCode)
	}
	code := mint()
	body := `{"code":"` + code + `"}`
	if status, _ := signInAt(t, ts, body, map[string]string{"Origin": "http://evil.example"}); status != 403 {
		t.Errorf("another page's sign-in: %d", status)
	}
	if status, token := signInAt(t, ts, body, nil); status != 200 || token != testToken {
		t.Errorf("the first use: %d, the token %v", status, token == testToken)
	}
	if status, _ := signInAt(t, ts, body, nil); status != 401 {
		t.Errorf("the second use: %d", status)
	}
	for _, b := range []string{`{}`, `{"code":""}`, `{"code":7}`, `{"code":"` + testToken + `"}`, `{"code":"nope"}`} {
		if status, _ := signInAt(t, ts, b, nil); status != 401 {
			t.Errorf("%s: %d", b, status)
		}
	}
	old := mint()
	at = at.Add(signInTTL)
	if status, _ := signInAt(t, ts, `{"code":"`+old+`"}`, nil); status != 401 {
		t.Errorf("a code %s old: %d", signInTTL, status)
	}
	first := mint()
	for range maxSignInCodes {
		mint()
	}
	if n := len(s.codes.held); n != maxSignInCodes {
		t.Errorf("%d codes held", n)
	}
	if status, _ := signInAt(t, ts, `{"code":"`+first+`"}`, nil); status != 401 {
		t.Errorf("the code pushed out: %d", status)
	}
}
