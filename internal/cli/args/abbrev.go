package args

import (
	"sort"
	"strings"
)

// MatchKind is how a token resolved against a name table.
type MatchKind int

// Resolution outcomes.
const (
	None MatchKind = iota
	Exact
	UniquePrefix
	Ambiguous
)

// Match is the outcome of Resolve.
type Match[T comparable] struct {
	Kind MatchKind
	// Value is the target for Exact and UniquePrefix, else the zero value.
	Value T
	// Candidates are the matching names, sorted: the token for an exact hit, every prefix match
	// otherwise, none for None.
	Candidates []string
}

// Resolved reports whether one target was selected.
func (m Match[T]) Resolved() bool { return m.Kind == Exact || m.Kind == UniquePrefix }

// Resolve matches token against byName: an exact name wins, else a unique prefix, else ambiguous
// or none. Names bound to the same target (aliases) collapse, so they never make a prefix
// ambiguous.
func Resolve[T comparable](token string, byName map[string]T) Match[T] {
	if v, ok := byName[token]; ok {
		return Match[T]{Kind: Exact, Value: v, Candidates: []string{token}}
	}
	var names []string
	var distinct []T
	for name, v := range byName {
		if !strings.HasPrefix(name, token) {
			continue
		}
		names = append(names, name)
		seen := false
		for _, d := range distinct {
			if d == v {
				seen = true
				break
			}
		}
		if !seen {
			distinct = append(distinct, v)
		}
	}
	if len(distinct) == 0 {
		return Match[T]{Kind: None}
	}
	sort.Strings(names)
	if len(distinct) == 1 {
		return Match[T]{Kind: UniquePrefix, Value: distinct[0], Candidates: names}
	}
	return Match[T]{Kind: Ambiguous, Candidates: names}
}
