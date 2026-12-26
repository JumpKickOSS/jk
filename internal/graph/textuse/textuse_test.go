package textuse

import (
	"fmt"
	"slices"
	"testing"
)

// How text writes a renamed name as a use where a string would: qualified as comments write it, or
// called; a type's name as a word (bare) or qualified. Never inside a longer word, never another
// type's member, and only qualified in a file declaring another declaration of the name.
func TestStringUses(t *testing.T) {
	cases := []struct {
		name, body, word, qual string
		isType, own            bool
		want                   []string // offset; "q" qualified by its own type or package, "bare" a type's word alone
	}{
		{"qualified", `"Ledger.post"`, "post", "Ledger", false, false, []string{"8:q"}},
		{"lower-case owner", `"ledger.post failed"`, "post", "Ledger", false, false, []string{"8:q"}},
		{"called", `"post(%d) = %v"`, "post", "Ledger", false, false, []string{"1"}},
		{"format verb before it", `"%s.post(1)"`, "post", "Ledger", false, false, nil},
		{"the letters inside a longer word", `"postal posting repost"`, "post", "Ledger", false, false, nil},
		{"another type's member", `"Journal.post(1)"`, "post", "Ledger", false, false, nil},
		{"a value's member", `"inv.post(1)"`, "post", "Ledger", false, false, nil},
		{"the name alone", `"post it"`, "post", "Ledger", false, false, nil},
		{"a function called and qualified by its package", `"Reserve(1)", "shop.Reserve(2)", "other.Reserve(3)"`, "Reserve", "shop", false, false, []string{"1", "20:q"}},
		{"a type as a word, called, qualified", `"an Inventory", "Inventory(1)", "shop.Inventory", "Inventorying"`, "Inventory", "", true, false, []string{"4:bare", "17", "38"}},
		{"#name in its own file", `"#post"`, "post", "Ledger", false, true, []string{"2:q"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, u := range InStrings([]byte(c.body), c.word, c.qual, c.isType, c.own, nil) {
				s := fmt.Sprint(u.At)
				if u.Qualified {
					s += ":q"
				}
				if u.Bare {
					s += ":bare"
				}
				got = append(got, s)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}
