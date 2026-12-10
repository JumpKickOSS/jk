package gopack

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestQuoteField(t *testing.T) {
	tests := []struct{ s, sub, want string }{
		{"/opt/jk/jk", "", "/opt/jk/jk"},
		{"${pack}/jk", "/opt/jk", "${pack}/jk"},
		{"${pack}/jk", "/Program Files/jk", `"${pack}/jk"`},
		{"/home/a b/cache", "", `"/home/a b/cache"`},
		{`/odd "dir"`, "", `'/odd "dir"'`},
	}
	for _, tt := range tests {
		if got := quoteField(tt.s, tt.sub); got != tt.want {
			t.Errorf("quoteField(%q, %q) = %s, want %s", tt.s, tt.sub, got, tt.want)
		}
	}
}

// The go command splits GOCACHEPROG as cmd/internal/quoted.Split does: fields at spaces, a field
// that starts with a single or double quote runs to the matching one. A jk in a directory with a
// space (C:\Users\Jane Doe\.jk\bin\jk.exe), with a quote, or with neither, comes back as one field,
// and the sub-command and flags after it as the rest.
func TestCacheProgLineSplitsAsTheGoCommandDoes(t *testing.T) {
	for _, exe := range []string{
		`C:\Users\Jane Doe\.jk\bin\jk.exe`,
		"/home/jane doe/.jk/bin/jk",
		`/odd "dir"/jk`,
		"/usr/local/bin/jk",
	} {
		line := cacheProgLine(exe, "", "/c/my cache/gocacheprog", "/c/cas")
		got, err := quotedSplit(line)
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		want := []string{exe, "gocacheprog", "-dir", "/c/my cache/gocacheprog", "-cas", "/c/cas"}
		if !slices.Equal(got, want) {
			t.Errorf("%s splits to %q, want %q", line, got, want)
		}
		if progField(line) != exe {
			t.Errorf("progField(%s) = %q, want %q", line, progField(line), exe)
		}
	}
}

// quotedSplit is cmd/internal/quoted.Split (Go 1.27), which the go command splits GOCACHEPROG
// with: copied, since the package is internal to the go command.
func quotedSplit(s string) ([]string, error) {
	var f []string
	for len(s) > 0 {
		for len(s) > 0 && isSpaceByte(s[0]) {
			s = s[1:]
		}
		if len(s) == 0 {
			break
		}
		if s[0] == '"' || s[0] == '\'' {
			quote := s[0]
			s = s[1:]
			i := 0
			for i < len(s) && s[i] != quote {
				i++
			}
			if i >= len(s) {
				return nil, fmt.Errorf("unterminated %c string", quote)
			}
			f = append(f, s[:i])
			s = s[i+1:]
			continue
		}
		i := 0
		for i < len(s) && !isSpaceByte(s[i]) {
			i++
		}
		f = append(f, s[:i])
		s = s[i:]
	}
	return f, nil
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// The pack reaches jkd's cache as every pack does, through pack/describe's offer: opted in, with
// its helper shipped in its directory, builds run go with GOCACHEPROG on the offered directory and
// CAS, and the exact pass with the same line expanded; without the helper, without an offer, or
// not opted in (the default: the cache program cost the go command's own cold build, test step
// and replay), the go command keeps its own cache (review N1).
func TestCacheOfferMakesGOCACHEPROG(t *testing.T) {
	cases := []struct {
		name         string
		helper       bool
		offer        bool
		optIn        bool
		build, graph string
	}{
		{"helper and offer", true, true, true, "${pack}/jk gocacheprog -dir /c/go/gocacheprog -cas /c/cas", "<dir>/jk gocacheprog -dir /c/go/gocacheprog -cas /c/cas"},
		{"no executable", false, true, true, "", ""},
		{"no offer", true, false, true, "", ""},
		{"not opted in", true, true, false, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			exe := ""
			if c.helper {
				exe = filepath.Join(dir, exeName("jk"))
			}
			p := New(Options{Exe: exe, CacheThroughCAS: c.optIn})
			in := protocol.DescribeParams{JkdVersion: "1", Platform: linuxAmd64}
			if c.offer {
				in.Cache = &protocol.PackCache{Dir: "/c/go", CAS: "/c/cas"}
			}
			if _, err := p.describe(context.Background(), in); err != nil {
				t.Fatal(err)
			}
			// The paths are the platform's (\c\go\gocacheprog and jk.exe on Windows).
			graph, build := c.graph, c.build
			index := filepath.Join("/c/go", "gocacheprog")
			if graph != "" {
				graph = exe + " gocacheprog -dir " + index + " -cas /c/cas"
			}
			if build != "" {
				build = filepath.Join("${pack}", exeName("jk")) + " gocacheprog -dir " + index + " -cas /c/cas"
			}
			if p.cacheProg() != build {
				t.Errorf("build GOCACHEPROG %q, want %q", p.cacheProg(), build)
			}
			if p.opts.GraphCacheProg != graph {
				t.Errorf("graph GOCACHEPROG %q, want %q", p.opts.GraphCacheProg, graph)
			}
			if c.offer && p.opts.CacheDir != "/c/go" {
				t.Errorf("cache dir %q, want the offered one", p.opts.CacheDir)
			}
		})
	}
}
