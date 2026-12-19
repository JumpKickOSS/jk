package front

import (
	"slices"
	"testing"

	"jumpkick.build/jk/internal/journal"
)

// A run's Ran is the kinds of its steps that ran or came from the cache, once each, in the
// record's order: what a refactoring's proof says it ran (and so which check steps it did not).
func TestRanKinds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		members []journal.MemberRecord
		want    []string
	}{
		{"ran and cached, once each", []journal.MemberRecord{
			{Steps: []journal.StepRecord{{Kind: "a:build", Status: "succeeded"}, {Kind: "a:test", Status: "cached"}}},
			{Steps: []journal.StepRecord{{Kind: "a:build", Status: "succeeded"}}}},
			[]string{"a:build", "a:test"}},
		{"skipped, failed and unstarted are not ran", []journal.MemberRecord{
			{Steps: []journal.StepRecord{{Kind: "a:vet", Status: "skipped"}, {Kind: "a:link", Status: "failed"}, {Kind: "a:x"}, {Status: "succeeded"}}}},
			nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ranKinds(&journal.Record{Members: tc.members}); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
