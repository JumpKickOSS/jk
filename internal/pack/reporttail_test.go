package pack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

func BenchmarkReportTick(b *testing.B) {
	for name, content := range map[string]string{"nothing new": `{"type":"test-case"}` + "\n", "4 MiB line unfinished": strings.Repeat("x", 4<<20)} {
		b.Run(name, func(b *testing.B) {
			p := filepath.Join(b.TempDir(), "r.jsonl")
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				b.Fatal(err)
			}
			t := &reportTail{files: []*reportFile{{path: p}}, br: reportBuffer(), emit: func(protocol.WorkerEvent) {}}
			t.read(false)
			b.ReportAllocs()
			for b.Loop() {
				t.read(false)
			}
		})
	}
}

// The lines of a report each reach the client once, however the writer's writes fall, and a
// writer that breaks the contract is said to.
func TestReportFollowed(t *testing.T) {
	c := func(name string) string {
		return `{"type":"test-case","result":{"test":{"container":["a"],"case":"` + name + `"},"outcome":"passed"}}` + "\n"
	}
	long := strings.Repeat("n", 200<<10) // more than one buffer
	type write struct {
		text  string
		whole bool // replaces the file rather than appending to it
	}
	for _, tc := range []struct {
		name   string
		writes []write
		want   []string // cases, and the codes of the warnings
	}{
		{"line by line", []write{{c("1"), false}, {c("2") + c("3"), false}}, []string{"1", "2", "3"}},
		{"a line in three parts", []write{{c(long)[:9], false}, {c(long)[9 : 100<<10], false}, {c(long)[100<<10:] + c("2"), false}}, []string{long, "2"}},
		{"no last newline", []write{{c("1"), false}, {strings.TrimSpace(c("2")), false}}, []string{"1", "2"}},
		{"killed in a line", []write{{c("1"), false}, {c("2")[:20], false}}, []string{"1"}},
		{"truncated", []write{{c("1") + c("2"), false}, {c("3"), true}, {c("4"), false}}, []string{"1", "2", CodeReportRewritten, "3", "4"}},
		{"truncated in its last write", []write{{c("1") + c("2"), false}, {c("3"), true}}, []string{"1", "2", CodeReportRewritten, "3"}},
		{"rewritten each time", []write{{c("1") + c("2"), true}, {c("1"), true}, {c("1") + c("2") + c("3"), true}, {c("1"), true}}, []string{"1", "2", CodeReportRewritten, "1"}},
		{"lines that are no records", []write{{c("1") + "half\n", false}, {"}\n" + c("2"), false}}, []string{"1", CodeReportLine, "2"}},
		{"a type unknown", []write{{`{"type":"later"}` + "\n" + c("1"), false}}, []string{"1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "r.jsonl")
			var got []string
			tail := &reportTail{files: []*reportFile{{path: p}}, br: reportBuffer(), emit: func(ev protocol.WorkerEvent) {
				if d := ev.Diagnostic; d != nil {
					got = append(got, d.Code)
				} else {
					got = append(got, ev.Case.Test.Case)
				}
			}}
			tail.read(false) // before the writer made it
			for _, w := range tc.writes {
				how := os.O_CREATE | os.O_WRONLY | os.O_APPEND
				if w.whole {
					how = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
				}
				f, err := os.OpenFile(p, how, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.WriteString(w.text); err != nil {
					t.Fatal(err)
				}
				f.Close()
				tail.read(false)
			}
			tail.read(true)
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %.200q, want %.200q", got, tc.want)
			}
		})
	}
}
