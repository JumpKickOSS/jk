// Package graphask carries what a graph question asks of the facts it is answered from on its
// context: whether jkd may first bring stale facts up to date (compile what an edit left
// stale, within a time budget: internal/front), and the question's scope, so that only what the
// question touches is compiled. Every graph question and every refactoring goes through the
// same step; a caller that wants the answer from the facts as they are says Off.
package graphask

import "context"

// Ask is a question's request of its facts.
type Ask struct {
	// Off: answer from the facts as they are, compiling nothing first.
	Off bool
	// Names, when set, are the bare names the question is about: only changed files that spell
	// one are in its scope. Files, when set, are workspace paths the question is about. Neither:
	// every changed file is.
	Names, Files []string
}

type key struct{}

// With is ctx carrying a.
func With(ctx context.Context, a Ask) context.Context { return context.WithValue(ctx, key{}, a) }

// Of is the Ask ctx carries; the zero Ask (bring every changed file up to date) when none.
func Of(ctx context.Context) Ask {
	a, _ := ctx.Value(key{}).(Ask)
	return a
}

// Name is the bare name a question's address ends in: without a signature, owner, anchor kind
// or annotation mark ("Hashing.sha256Hex(Path)" → "sha256Hex"); "" for a pattern with
// wildcards or nothing.
func Name(address string) string {
	a := address
	if i := indexByte(a, '('); i >= 0 {
		a = a[:i]
	}
	for i := len(a) - 1; i >= 0; i-- {
		if c := a[i]; c == '.' || c == '/' || c == ':' || c == '#' {
			a = a[i+1:]
			break
		}
	}
	for len(a) > 0 && (a[0] == '@' || a[0] == ' ') {
		a = a[1:]
	}
	for len(a) > 0 && a[len(a)-1] == ' ' {
		a = a[:len(a)-1]
	}
	for i := 0; i < len(a); i++ {
		if a[i] == '*' || a[i] == '?' || a[i] == '[' {
			return ""
		}
	}
	return a
}

func indexByte(s string, c byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return i
		}
	}
	return -1
}
