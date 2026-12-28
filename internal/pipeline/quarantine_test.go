package pipeline

import (
	"testing"

	"jumpkick.build/jk/internal/quarantine"
	"jumpkick.build/jk/internal/secrets"
)

// A run's test names come with the secrets masked, so a password that is a common word ("postgres")
// changes the name of a class that has it: the class stays in quarantine, and no other joins it.
func TestQuarantineHoldsAMaskedName(t *testing.T) {
	held := secrets.New("postgres")
	holds := maskedHolds(quarantine.Quarantine{Entries: []quarantine.Entry{
		{Container: "com.acme.postgres.StoreTest", Member: "db"}, {Container: "com.acme.WebTest"},
	}}, held)
	for _, tc := range []struct {
		member, container string
		want              bool
	}{
		{"db", "com.acme.postgres.StoreTest", true},
		{"web", "com.acme.postgres.StoreTest", false},
		{"db", "com.acme.postgres.OtherTest", false},
		{"web", "com.acme.WebTest", true},
	} {
		if got := holds(tc.member, held.String(tc.container)); got != tc.want {
			t.Errorf("%s %s: held %v, want %v", tc.member, tc.container, got, tc.want)
		}
	}
}
