package sign

import "testing"

const secret = "whsec_test"

var body = []byte(`{"id":"e1","topic":"orders.created"}`)

func TestHeader(t *testing.T) {
	const want = "t=1700000000,v1=1039cce192689ef67ff3214749083a9f76d6f3ec1c483c920b25c731566abca2"
	if got := Header(secret, body, 1_700_000_000); got != want {
		t.Errorf("Header = %s, want %s", got, want)
	}
}

func TestParse(t *testing.T) {
	if ts, v1, ok := Parse("t=12,v1=ab"); !ok || ts != 12 || len(v1) != 1 {
		t.Errorf("Parse: %d %x %v", ts, v1, ok)
	}
	for _, h := range []string{"v1=ab", "t=x,v1=ab", "t=12,v1=zz"} {
		if _, _, ok := Parse(h); ok {
			t.Errorf("Parse(%q) ok", h)
		}
	}
}

func TestVerifyOwnSignature(t *testing.T) {
	h := Header(secret, body, 1_700_000_000)
	if !Verify(secret, body, h, 1_700_000_010, DefaultTolerance) {
		t.Error("its own signature does not verify")
	}
	if Verify("other", body, h, 1_700_000_010, DefaultTolerance) || Verify(secret, append(body, ' '), h, 1_700_000_010, DefaultTolerance) {
		t.Error("another secret or body verifies")
	}
}

func TestRejectsOutsideTolerance(t *testing.T) {
	h := Header(secret, body, 1_700_000_000)
	for _, c := range []struct {
		now, tol int64
		want     bool
	}{
		{1_700_000_299, DefaultTolerance, true},
		{1_700_000_301, DefaultTolerance, false},
		{1_699_999_000, DefaultTolerance, false},
		{1_700_000_050, 60, true},
		{1_700_000_090, 60, false},
	} {
		if got := Verify(secret, body, h, c.now, c.tol); got != c.want {
			t.Errorf("Verify at %d (tolerance %d) = %v, want %v", c.now, c.tol, got, c.want)
		}
	}
}
