package notices

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// ReadTexts names each file once, by the directory it is listed in: on a case-insensitive file
// system a licenses/ directory must not be read a second time as LICENSES/.
func TestReadTexts(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  []string
	}{
		{"top level only", []string{"LICENSE", "NOTICE.txt", "main.go"}, []string{"LICENSE", "NOTICE.txt"}},
		{"lower-case licenses", []string{"LICENSE", "licenses/grammars.json"}, []string{"LICENSE", "licenses/grammars.json"}},
		{"upper-case LICENSES", []string{"COPYING", "LICENSES/MIT.txt"}, []string{"COPYING", "LICENSES/MIT.txt"}},
		{"another directory", []string{"LICENSE", "docs/LICENSE"}, []string{"LICENSE"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range c.files {
				p := filepath.Join(dir, filepath.FromSlash(f))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("text of "+f), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			ts, err := ReadTexts(dir)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, x := range ts {
				got = append(got, x.Name)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("names %v, want %v", got, c.want)
			}
		})
	}
}

// The Go distribution's licence beside GOROOT when a package manager moved it there (Homebrew's
// libexec), and GOROOT's own when it has one.
func TestGoTexts(t *testing.T) {
	bsd := "Copyright 2009 The Go Authors.\n\nRedistribution and use in source and binary forms, with or without modification, are permitted provided that the following conditions are met:\n"
	for _, c := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"in GOROOT", map[string]string{"libexec/LICENSE": bsd, "libexec/PATENTS": "p", "LICENSE": bsd}, []string{"LICENSE", "PATENTS"}},
		{"beside GOROOT", map[string]string{"libexec/PATENTS": "p", "LICENSE": bsd}, []string{"LICENSE", "PATENTS"}},
		{"nowhere", map[string]string{"libexec/PATENTS": "p"}, []string{"PATENTS"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for f, body := range c.files {
				p := filepath.Join(dir, filepath.FromSlash(f))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			ts, err := goTexts(filepath.Join(dir, "libexec"))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, x := range ts {
				got = append(got, x.Name)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("texts %v, want %v", got, c.want)
			}
		})
	}
}

// The notices name the Go the release builds with, which go.mod pins, whatever Go this machine
// runs: TestNoticesUpToDate failed on the Mac (Homebrew's 1.27.4) and on Windows (jk's 1.27.4)
// against a file generated with go.mod's 1.27.3 (JK-JX8T4).
func TestReleaseGo(t *testing.T) {
	for _, c := range []struct{ gomod, want string }{
		{"module m\n\ngo 1.27.3\n", "1.27.3"},
		{"module m\n\ngo 1.27.3\n\ntoolchain go1.27.5\n", "1.27.5"},
		{"module m\ngo 1.27\n", ""},
		{"module m\n", ""},
		{"module m\r\ngo 1.27.3\r\n", "1.27.3"},
	} {
		if got := releaseGo(c.gomod); got != c.want {
			t.Errorf("releaseGo(%q) = %q, want %q", c.gomod, got, c.want)
		}
	}
}

func TestGoEnvLines(t *testing.T) {
	for _, c := range []struct {
		out  string
		want []string
	}{
		{"/usr/lib/golang\ngo1.27.3\n", []string{"/usr/lib/golang", "go1.27.3"}},
		{"C:\\Program Files\\Go\r\ngo1.27.4\r\n", []string{"C:\\Program Files\\Go", "go1.27.4"}},
	} {
		if got := goEnvLines(c.out); !slices.Equal(got, c.want) {
			t.Errorf("goEnvLines(%q) = %q, want %q", c.out, got, c.want)
		}
	}
}
