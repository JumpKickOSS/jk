package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunArguments(t *testing.T) {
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
			if code := run(tt.args); code != tt.code {
				t.Errorf("exit %d, want %d", code, tt.code)
			}
		})
	}
}

func TestServeUntilEndOfInput(t *testing.T) {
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
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = in, out
	code := run([]string{"-dir", filepath.Join(dir, "cache"), "-stats", stats})
	os.Stdin, os.Stdout = oldIn, oldOut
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
