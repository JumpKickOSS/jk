package refactor

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
)

// An interface's method with an object written for it (its member sets the interface's, which the
// type checker's facts say), one that leaves its last parameter out, a class that only has its
// members, and an object of another type.
const sigShapes = `export interface Mailer { send(to: string, subject: string): string }
export const typed: Mailer = { send(to, subject) { return to + subject } }
export const short: Mailer = { send(to) { return to } }
export class Fits { send(to: string, subject: string) { return to + subject } }
export interface Radio { send(to: string, subject: string): string; tune(): void }
`

// TestSignatureOfAShape: a change of an interface method's parameters edits the objects written for
// it, and names what may stand for it by its members alone.
func TestSignatureOfAShape(t *testing.T) {
	const m = "lang . . . src/mail/"
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("src/mail.ts", sigShapes, graph.Exact)
	decl := func(sym, name, parent, sub string, kind graph.DeclKind, line int) {
		f.Decls = append(f.Decls, graph.Decl{Symbol: m + sym, Kind: kind, Name: name, Parent: parent, Subkind: sub, Span: span(sigShapes, line, name, 0)})
	}
	decl("Mailer#", "Mailer", "", "", graph.KindInterface, 1)
	decl("Mailer#send().", "send", m+"Mailer#", "type-member", graph.KindMethod, 1)
	decl("typed.", "typed", "", "", graph.KindConstant, 2)
	decl("typed.send().", "send", m+"typed.", "literal-property", graph.KindMethod, 2)
	decl("short.", "short", "", "", graph.KindConstant, 3)
	decl("short.send().", "send", m+"short.", "literal-property", graph.KindMethod, 3)
	decl("Fits#", "Fits", "", "", graph.KindType, 4)
	decl("Fits#send().", "send", m+"Fits#", "", graph.KindMethod, 4)
	decl("Radio#", "Radio", "", "", graph.KindInterface, 5)
	decl("Radio#send().", "send", m+"Radio#", "type-member", graph.KindMethod, 5)
	decl("Radio#tune().", "tune", m+"Radio#", "type-member", graph.KindMethod, 5)
	for _, l := range []struct {
		from string
		line int
	}{{"typed.send().", 2}, {"short.send().", 3}} {
		f.Refs = append(f.Refs, graph.Ref{From: m + l.from, To: m + "Mailer#send().", Rel: graph.RelWrite, Span: span(sigShapes, l.line, "send", 0)})
	}
	p, err := planSignature(tr.graph(), tr.root, "Mailer.send", []string{"subject", "to"}, noneBuilt, nil, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.NewReplacer("Mailer { send(to: string, subject: string)", "Mailer { send(subject: string, to: string)",
		"{ send(to, subject)", "{ send(subject, to)", "{ send(to)", "{ send(_subject, to)").Replace(sigShapes)
	if got := sigApplied(t, tr.root, p)["src/mail.ts"]; got != want {
		t.Errorf("edited:\n%s\nwant:\n%s", got, want)
	}
	if !slices.ContainsFunc(p.notDone, func(s sigSite) bool { return s.line == 4 && strings.Contains(s.why, "by its members") }) {
		t.Errorf("the class that fits is not named: %+v", p.notDone)
	}
	if slices.ContainsFunc(p.notDone, func(s sigSite) bool { return s.line == 2 || s.line == 3 }) {
		t.Errorf("an edited object is named too: %+v", p.notDone)
	}
}
