package mcp

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestNegotiateAndModes(t *testing.T) {
	for _, tc := range []struct {
		asked string
		want  Revision
	}{{"2024-11-05", Rev20241105}, {" 2025-06-18 ", Rev20250618}, {"", Latest}, {"2030-01-01", Latest}} {
		if got := Negotiate(tc.asked); got != tc.want {
			t.Errorf("Negotiate(%q) = %s, want %s", tc.asked, got, tc.want)
		}
	}
	if !Rev20250326.Batches() || Rev20250618.Batches() {
		t.Error("batches end at 2025-06-18")
	}
	caps := func(e map[string]any) map[string]any { return map[string]any{"elicitation": e} }
	for _, tc := range []struct {
		name string
		caps any
		rev  Revision
		want ElicitModes
	}{
		{"none declared", map[string]any{}, Latest, ElicitModes{}},
		{"before form mode", caps(map[string]any{}), Rev20250326, ElicitModes{}},
		{"empty is form", caps(map[string]any{}), Latest, ElicitModes{Form: true}},
		{"form only before url", caps(map[string]any{"url": map[string]any{}}), Rev20250618, ElicitModes{Form: true}},
		{"url alone", caps(map[string]any{"url": map[string]any{}}), Latest, ElicitModes{URL: true}},
		{"both", caps(map[string]any{"url": map[string]any{}, "form": map[string]any{}}), Latest, ElicitModes{Form: true, URL: true}},
	} {
		if got := declaredModes(tc.caps, tc.rev); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestArgumentReaders(t *testing.T) {
	var args map[string]any
	dec := json.NewDecoder(strings.NewReader(`{"n":42,"f":"7","big":99999,"neg":-5,"list":["a"," ","b"],"csv":"x, y,,z","yes":"on","no":0,"junk":"maybe","float":2.5}`))
	dec.UseNumber()
	if err := dec.Decode(&args); err != nil {
		t.Fatal(err)
	}
	c := &Call{Args: args}
	for _, tc := range []struct {
		key           string
		fb, lo, hi, w int
	}{{"n", 1, 1, 100, 42}, {"f", 1, 1, 100, 7}, {"big", 1, 1, 400, 400}, {"neg", 1, 1, 400, 1}, {"absent", 9, 1, 400, 9}, {"junk", 9, 1, 400, 9}} {
		if got := c.Count(tc.key, tc.fb, tc.lo, tc.hi); got != tc.w {
			t.Errorf("Count(%s) = %d, want %d", tc.key, got, tc.w)
		}
	}
	if _, ok := c.Int("float"); ok {
		t.Error("2.5 is not an integer")
	}
	if got := c.List("list"); len(got) != 2 || got[1] != "b" {
		t.Errorf("List(list) = %q", got)
	}
	if got := c.List("csv"); len(got) != 3 || got[2] != "z" {
		t.Errorf("List(csv) = %q", got)
	}
	if !c.Flag("yes") || c.FlagOr("no", true) || c.Tri("junk") != nil || !c.FlagOr("absent", true) {
		t.Error("flags")
	}
	if c.Str("n") != "42" {
		t.Errorf("Str of a number: %q", c.Str("n"))
	}
}

func TestProgressAlwaysRises(t *testing.T) {
	var sent []float64
	c := &Call{Token: "t", out: sinkFunc(func(b []byte) error {
		var m struct {
			Params struct {
				Progress float64 `json:"progress"`
			} `json:"params"`
		}
		_ = json.Unmarshal(b, &m)
		sent = append(sent, m.Params.Progress)
		return nil
	}), sent: -1}
	for _, p := range []float64{10, 10, math.NaN(), 5, 50, 50} {
		c.Progress(p, "x")
	}
	for i := 1; i < len(sent); i++ {
		if sent[i] <= sent[i-1] {
			t.Fatalf("progress fell or stood: %v", sent)
		}
	}
	if sent[0] != 10 || sent[4] != 50 {
		t.Errorf("values %v", sent)
	}
	// No token: nothing is sent.
	quiet := &Call{out: sinkFunc(func([]byte) error { t.Error("sent without a token"); return nil }), sent: -1}
	quiet.Progress(1, "x")
}

type sinkFunc func([]byte) error

func (f sinkFunc) send(b []byte) error { return f(b) }

func TestIDKeys(t *testing.T) {
	if idKey(json.RawMessage("5")) != idKey(json.RawMessage("5.0")) {
		t.Error("5 and 5.0 are one id")
	}
	if idKey(json.RawMessage(`"5"`)) == idKey(json.RawMessage("5")) {
		t.Error("a string id is never a number")
	}
	if tokenKey(json.Number("3")) != tokenKey(float64(3)) {
		t.Error("token 3 two ways")
	}
}
