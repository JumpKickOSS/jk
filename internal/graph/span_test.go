package graph

import (
	"encoding/json"
	"testing"
)

func TestSpanJSON(t *testing.T) {
	tests := []struct {
		span Span
		json string
	}{
		{LineSpan(7), "[7]"},
		{SpanOn(3, 5, 9), "[3,5,9]"},
		{Span{Pos{3, 5}, Pos{4, 2}}, "[3,5,4,2]"},
		{Span{Pos{3, 0}, Pos{9, 0}}, "[3,0,9,0]"},
	}
	for _, tt := range tests {
		b, err := json.Marshal(tt.span)
		if err != nil || string(b) != tt.json {
			t.Errorf("Marshal(%v) = %s, %v; want %s", tt.span, b, err, tt.json)
		}
		var back Span
		if err := json.Unmarshal(b, &back); err != nil || back != tt.span {
			t.Errorf("Unmarshal(%s) = %v, %v", b, back, err)
		}
	}
	for _, bad := range []string{"[]", "[1,2]", "[1,2,3,4,5]", "[3,5,2,1]", "[-1]", `"x"`} {
		var s Span
		if err := json.Unmarshal([]byte(bad), &s); err == nil {
			t.Errorf("Unmarshal(%s) accepted: %v", bad, s)
		}
	}
}

func TestSpanOrderAndContains(t *testing.T) {
	s := Span{Pos{2, 3}, Pos{4, 1}}
	for p, want := range map[Pos]bool{{2, 3}: true, {3, 99}: true, {4, 1}: false, {2, 2}: false} {
		if s.Contains(p) != want {
			t.Errorf("Contains(%v) != %v", p, want)
		}
	}
	if !SpanOn(1, 1, 2).Less(SpanOn(1, 1, 3)) || SpanOn(2, 1, 2).Less(SpanOn(1, 9, 9)) {
		t.Error("Less")
	}
	if got := s.String(); got != "2:3-4:1" {
		t.Errorf("String() = %q", got)
	}
	if (Span{}).Known() {
		t.Error("zero span known")
	}
}
