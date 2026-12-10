package cacheprog

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMainArguments(t *testing.T) {
	t.Setenv("JK_GOCACHEPROG_DIR", "")
	tests := []struct {
		name string
		args []string
		code int
	}{
		{"no directory", nil, 2},
		{"bad flag", []string{"-nope"}, 2},
		{"a subcommand is an argument too many", []string{"-dir", t.TempDir(), "capture"}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code := Main(tt.args, strings.NewReader(""), io.Discard, io.Discard); code != tt.code {
				t.Errorf("exit %d, want %d", code, tt.code)
			}
		})
	}
}

func TestMainServesUntilEndOfInput(t *testing.T) {
	dir := t.TempDir()
	stats := filepath.Join(dir, "stats.jsonl")
	in, err := os.CreateTemp(dir, "in")
	if err != nil {
		t.Fatal(err)
	}
	in.WriteString(`{"ID":1,"Command":"get","ActionID":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}` + "\n\n" + `{"ID":2,"Command":"close"}` + "\n\n")
	in.Seek(0, 0)
	out, _ := os.CreateTemp(dir, "out")
	defer in.Close() // open files keep Windows from removing the directory
	defer out.Close()
	code := Main([]string{"-dir", filepath.Join(dir, "cache"), "-stats", stats}, in, out, io.Discard)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	got, _ := os.ReadFile(out.Name())
	want := `{"ID":0,"KnownCommands":["get","put","close"]}` + "\n" + `{"ID":1,"Miss":true}` + "\n" + `{"ID":2}` + "\n"
	if string(got) != want {
		t.Errorf("output\n%s\nwant\n%s", got, want)
	}
	s, _ := os.ReadFile(stats)
	if len(s) == 0 {
		t.Error("no stats line")
	}
}
