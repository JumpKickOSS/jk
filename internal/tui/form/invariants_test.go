package form

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/tui"
)

// What each mode may write, held for every widget: plain no escape byte and ASCII only, ANSI no
// private-use glyph, and nerd answering as ANSI does.
func TestModeInvariants(t *testing.T) {
	options := []Option{{ID: "a", Label: "Alpha"}, {ID: "b"}}
	dir := t.TempDir()
	widgets := []struct {
		name string
		ask  func(context.Context, *Asker) (any, error)
	}{
		{"line", func(ctx context.Context, a *Asker) (any, error) {
			return a.Line(ctx, Line{Label: "Name", Help: "help", Default: "x", Required: true})
		}},
		{"confirm", func(ctx context.Context, a *Asker) (any, error) {
			return a.Confirm(ctx, Confirm{Label: "Proceed", Help: "help", Default: DefaultYes})
		}},
		{"select", func(ctx context.Context, a *Asker) (any, error) {
			return a.Select(ctx, Select{Label: "Pick", Help: "help", Options: options, Default: "a"})
		}},
		{"multi", func(ctx context.Context, a *Asker) (any, error) {
			return a.MultiSelect(ctx, MultiSelect{Label: "Tick", Help: "help", Options: options, Defaults: []string{"b"}})
		}},
		{"typeahead", func(ctx context.Context, a *Asker) (any, error) {
			return a.Typeahead(ctx, Typeahead{Label: "Find", Help: "help", Search: func(string) []Option { return options }, Default: "a"})
		}},
		{"path", func(ctx context.Context, a *Asker) (any, error) {
			return a.Path(ctx, Path{Label: "Dir", Help: "help", Default: ".", Required: true, Complete: Directories(dir, dir)})
		}},
		{"inline", func(ctx context.Context, a *Asker) (any, error) { return a.InlineConfirm(ctx, "Go — now?", true) }},
	}
	for _, w := range widgets {
		t.Run(w.name, func(t *testing.T) {
			p := script(t, plain, "", "\n", w.ask)
			if p.err != nil {
				t.Errorf("plain: %v", p.err)
			}
			if strings.ContainsRune(p.written, 0x1b) || !strings.Contains(p.written, settledPlain) {
				t.Errorf("plain wrote %q", p.written)
			}
			for _, r := range p.written {
				if r >= 0x80 {
					t.Errorf("plain wrote non-ASCII %q in %q", r, p.written)
				}
			}

			a := script(t, ansi, enter, "", w.ask)
			n := script(t, nerd, enter, "", w.ask)
			if !strings.Contains(a.written, "\x1b[") || strings.Contains(a.written, tui.PillLeftNerd) {
				t.Errorf("ansi wrote %q", a.written)
			}
			for _, r := range a.written {
				if r >= 0xE000 && r <= 0xF8FF {
					t.Errorf("ansi wrote private-use %U", r)
				}
			}
			if a.err != nil || n.err != nil || !reflect.DeepEqual(a.answer, n.answer) {
				t.Errorf("ansi %v, %v; nerd %v, %v", a.answer, a.err, n.answer, n.err)
			}
			if !reflect.DeepEqual(a.last(), n.last()) {
				t.Errorf("settled rows differ: ansi %q, nerd %q", a.last(), n.last())
			}
			for _, row := range a.last() {
				if strings.Contains(row, glyphArrow) && !strings.Contains(a.written, "\x1b[3;") {
					t.Errorf("the settled answer is not italic: %q", a.written)
				}
			}
		})
	}
}
