package tui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/term/vtscreen"
	"jumpkick.build/jk/protocol"
)

func TestProgressModeFor(t *testing.T) {
	live := output.Caps{Live: true, ANSI: true}
	for _, tc := range []struct {
		name  string
		d     output.Decision
		quiet bool
		want  ProgressMode
	}{
		{"live terminal", output.Decision{Out: live}, false, ProgressLive},
		{"no-progress", output.Decision{Out: live, NoProgress: true}, false, ProgressPlain},
		{"pipe", output.Decision{}, false, ProgressPlain},
		{"quiet", output.Decision{Out: live}, true, ProgressSilent},
		{"agent", output.Decision{Out: live, Agent: true}, false, ProgressSilent},
		{"jsonl", output.Decision{Machine: true}, false, ProgressSilent},
	} {
		if got := ProgressModeFor(tc.d, tc.quiet); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// progressClock is a clock a test moves.
type progressClock struct{ t time.Time }

func (c *progressClock) now() time.Time { return c.t }

func fetchSteps(title string, total int64) []protocol.ProgressParams {
	id := strings.ReplaceAll(title, " ", "-")
	return []protocol.ProgressParams{
		{ID: id, Title: title, Phase: protocol.PhaseDownload, Total: total, Detail: "https://jumpkick.build/releases/0.71.1/jk-pack-java-0.71.1.tar.gz"},
		{ID: id, Title: title, Phase: protocol.PhaseDownload, Done: total / 4, Total: total},
		{ID: id, Title: title, Phase: protocol.PhaseDownload, Done: total / 2, Total: total},
		{ID: id, Title: title, Phase: protocol.PhaseDownload, Done: total, Total: total},
		{ID: id, Title: title, Phase: protocol.PhaseVerify, Done: total, Total: total},
		{ID: id, Title: title, Phase: protocol.PhaseUnpack, Done: total, Total: total},
		{ID: id, Title: title, Phase: protocol.PhaseDone, Done: total, Total: total, Detail: "/home/u/.jk/pack-payloads/java/0.71.1"},
	}
}

// The view in each mode: plain prints the start and the settle line, with a heartbeat only
// when a download goes 30 s without one, each within 80 columns and never a percentage at the
// pace bytes arrive; live paints one row clipped to the terminal, reports the percentage to the
// terminal, names verify and unpack, then settles to one line; silent prints nothing; verbose
// adds where it was installed; a failed fetch lifts its row and settles nothing.
func TestProgressViewModes(t *testing.T) {
	ansi := Theme{ANSI: true, Color: true}
	long := strings.Repeat("very-long-runtime-name-", 6) + "25.0.4"
	for _, tc := range []struct {
		name    string
		mode    ProgressMode
		theme   Theme
		verbose bool
		title   string
		slow    bool // 31 s pass between the download's steps
		fail    bool
		want    []string
		absent  []string
		lines   int // human lines printed (plain), -1: not checked
	}{
		{name: "plain", mode: ProgressPlain, theme: Plain, title: "java pack 0.71.1",
			want:   []string{"jk: * Download > java pack 0.71.1: 102.6 MiB from jumpkick.build\n", "jk: + Download > java pack 0.71.1 102.6 MiB - took 3.0s\n"},
			absent: []string{"%", "pack-payloads", "\x1b"}, lines: 2},
		{name: "plain slow", mode: ProgressPlain, theme: Plain, title: "java pack 0.71.1", slow: true,
			want: []string{"jk: * Download > java pack 0.71.1: 25% of 102.6 MiB\n", "jk: * Download > java pack 0.71.1: 50% of 102.6 MiB\n"}, lines: 5},
		{name: "plain verbose", mode: ProgressPlain, theme: Plain, title: "java pack 0.71.1", verbose: true,
			want: []string{"  installed in /home/u/.jk/pack-payloads/java/0.71.1\n"}, lines: 3},
		{name: "plain long title", mode: ProgressPlain, theme: Plain, title: long, lines: 2},
		{name: "plain failed", mode: ProgressPlain, theme: Plain, title: "java pack 0.71.1", fail: true,
			absent: []string{"jk: + Download"}, lines: 1},
		{name: "live", mode: ProgressLive, theme: ansi, title: "java pack 0.71.1",
			want:   []string{term.HideCursor, "\x1b]9;4;1;25\a", "\x1b]9;4;1;50\a", "verifying", "unpack", "\x1b]9;4;0\a", term.ShowCursor, "✓ Download ", "java pack 0.71.1 102.6 MiB"},
			absent: []string{"pack-payloads"}, lines: -1},
		{name: "live long title", mode: ProgressLive, theme: ansi, title: long, lines: -1},
		{name: "live failed", mode: ProgressLive, theme: ansi, title: "java pack 0.71.1", fail: true,
			want: []string{term.ShowCursor}, absent: []string{"✓"}, lines: -1},
		{name: "silent", mode: ProgressSilent, theme: ansi, title: "java pack 0.71.1", lines: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			con := NewConsole(&out, &errb, tc.theme, tc.theme)
			clock := &progressClock{t: time.Unix(1_800_000_000, 0)}
			v := NewProgressView(con, tc.mode, tc.verbose, NewTerminalStatus(StatusOSC94), clock.now,
				func() term.Window { return term.Window{Cols: 60, Rows: 20} })
			steps := fetchSteps(tc.title, 102_600_000*1048576/1000000)
			if tc.fail {
				steps = append(steps[:3:3], protocol.ProgressParams{ID: steps[0].ID, Title: tc.title, Phase: protocol.PhaseFailed, Detail: "digest"})
			}
			for i, s := range steps {
				if i > 0 {
					if tc.slow && s.Phase == protocol.PhaseDownload {
						clock.t = clock.t.Add(31 * time.Second)
					} else {
						clock.t = clock.t.Add(500 * time.Millisecond)
					}
				}
				v.Update(s)
				if tc.mode == ProgressLive {
					// The row stays on its one line, within the 60-column terminal, with the
					// cursor on it: nothing wraps, and no empty line hangs under it.
					vt := vtscreen.New(20, 60)
					vt.MustWrite(strings.ReplaceAll(out.String(), "\n", "\r\n"))
					for r := 2; r < 20; r++ {
						if txt := strings.TrimSpace(vt.Text(r)); txt != "" {
							t.Errorf("step %d: row %d shows %q:\n%s", i, r, txt, vt)
						}
					}
					if s.Phase != protocol.PhaseDone && s.Phase != protocol.PhaseFailed && vt.Row != 1 {
						t.Errorf("step %d: the cursor rests on row %d, not the progress row:\n%s", i, vt.Row, vt)
					}
				}
			}
			v.Close()
			con.Close()
			got := out.String() + errb.String()
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("output lacks %q:\n%q", w, got)
				}
			}
			for _, w := range tc.absent {
				if strings.Contains(got, w) {
					t.Errorf("output holds %q:\n%q", w, got)
				}
			}
			if tc.mode == ProgressPlain {
				var printed []string
				for _, l := range strings.Split(strings.TrimSpace(got), "\n") {
					if l != "" {
						printed = append(printed, l)
					}
					if term.Columns(l) > PlainBudget {
						t.Errorf("plain line of %d columns: %q", term.Columns(l), l)
					}
				}
				if len(printed) != tc.lines {
					t.Errorf("%d lines, want %d:\n%s", len(printed), tc.lines, got)
				}
			}
			if tc.mode == ProgressSilent && got != "" {
				t.Errorf("silent printed %q", got)
			}
		})
	}
}
