package gopack

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestQuoteField(t *testing.T) {
	tests := []struct{ s, sub, want string }{
		{"/opt/jk/jk-gocacheprog", "", "/opt/jk/jk-gocacheprog"},
		{"${pack}/jk-gocacheprog", "/opt/jk", "${pack}/jk-gocacheprog"},
		{"${pack}/jk-gocacheprog", "/Program Files/jk", `"${pack}/jk-gocacheprog"`},
		{"/home/a b/cache", "", `"/home/a b/cache"`},
		{`/odd "dir"`, "", `'/odd "dir"'`},
	}
	for _, tt := range tests {
		if got := quoteField(tt.s, tt.sub); got != tt.want {
			t.Errorf("quoteField(%q, %q) = %s, want %s", tt.s, tt.sub, got, tt.want)
		}
	}
}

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
		{"helper and offer", true, true, true, "${pack}/jk-gocacheprog -dir /c/go/gocacheprog -cas /c/cas", "<dir>/jk-gocacheprog -dir /c/go/gocacheprog -cas /c/cas"},
		{"no helper", false, true, true, "", ""},
		{"no offer", true, false, true, "", ""},
		{"not opted in", true, true, false, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.helper {
				if err := os.WriteFile(filepath.Join(dir, exeName(CacheHelper)), []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			p := New(Options{Dir: dir, CacheThroughCAS: c.optIn})
			in := protocol.DescribeParams{JkdVersion: "1", Platform: linuxAmd64}
			if c.offer {
				in.Cache = &protocol.PackCache{Dir: "/c/go", CAS: "/c/cas"}
			}
			if _, err := p.describe(context.Background(), in); err != nil {
				t.Fatal(err)
			}
			// The paths are the platform's (\c\go\gocacheprog and jk-gocacheprog.exe on Windows).
			graph, build := c.graph, c.build
			index := filepath.Join("/c/go", "gocacheprog")
			if graph != "" {
				graph = filepath.Join(dir, exeName(CacheHelper)) + " -dir " + index + " -cas /c/cas"
			}
			if build != "" {
				build = filepath.Join("${pack}", exeName(CacheHelper)) + " -dir " + index + " -cas /c/cas"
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
