package main

import (
	"bytes"
	"crypto/sha256"
	"os"
	"sync"
	"testing"

	ts "github.com/odvcencio/gotreesitter"
)

type corpus struct {
	s     spec
	srcs  [][]byte
	bytes int64
}

func load(tb testing.TB) []corpus {
	var out []corpus
	for _, s := range specs {
		c := corpus{s: s}
		for _, f := range s.files() {
			b, err := os.ReadFile(f)
			if err != nil {
				tb.Fatal(err)
			}
			c.srcs = append(c.srcs, b)
			c.bytes += int64(len(b))
		}
		if len(c.srcs) == 0 {
			tb.Skipf("no corpus for %s under %s", s.name, corpusDir())
		}
		out = append(out, c)
	}
	return out
}

// BenchmarkParse parses every corpus file of a language once per iteration
// with one reused parser; MB/s is source bytes.
func BenchmarkParse(b *testing.B) {
	for _, c := range load(b) {
		b.Run(c.s.name, func(b *testing.B) {
			p := ts.NewParser(c.s.lang())
			b.SetBytes(c.bytes)
			b.ReportAllocs()
			for b.Loop() {
				for _, src := range c.srcs {
					t, err := p.Parse(src)
					if err != nil {
						b.Fatal(err)
					}
					t.Release()
				}
			}
		})
	}
}

// BenchmarkParseNewParser is BenchmarkParse with a new parser per file, the
// cost a caller pays without pooling.
func BenchmarkParseNewParser(b *testing.B) {
	for _, c := range load(b) {
		b.Run(c.s.name, func(b *testing.B) {
			lang := c.s.lang()
			b.SetBytes(c.bytes)
			b.ReportAllocs()
			for b.Loop() {
				for _, src := range c.srcs {
					t, err := ts.NewParser(lang).Parse(src)
					if err != nil {
						b.Fatal(err)
					}
					t.Release()
				}
			}
		})
	}
}

// BenchmarkIncremental times Edit+ParseIncremental after a one-byte insertion
// into the largest file of each language; the old tree is built off the clock.
func BenchmarkIncremental(b *testing.B) {
	for _, c := range load(b) {
		src := c.srcs[0]
		for _, s := range c.srcs {
			if len(s) > len(src) {
				src = s
			}
		}
		ns, edit := editOnce(src)
		b.Run(c.s.name+"/incremental", func(b *testing.B) {
			p := ts.NewParser(c.s.lang())
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				old, _ := p.Parse(src)
				b.StartTimer()
				old.Edit(edit)
				nt, err := p.ParseIncremental(ns, old)
				if err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
				nt.Release()
				old.Release()
				b.StartTimer()
			}
		})
		b.Run(c.s.name+"/full", func(b *testing.B) {
			p := ts.NewParser(c.s.lang())
			b.ReportAllocs()
			for b.Loop() {
				t, _ := p.Parse(ns)
				t.Release()
			}
		})
	}
}

// BenchmarkQuery runs the declaration query over pre-parsed trees.
func BenchmarkQuery(b *testing.B) {
	for _, c := range load(b) {
		lang := c.s.lang()
		q, err := ts.NewQuery(c.s.query, lang)
		if err != nil {
			b.Fatal(err)
		}
		p := ts.NewParser(lang)
		var trees []*ts.Tree
		for _, src := range c.srcs {
			t, _ := p.Parse(src)
			trees = append(trees, t)
		}
		b.Run(c.s.name, func(b *testing.B) {
			b.SetBytes(c.bytes)
			b.ReportAllocs()
			for b.Loop() {
				for i, t := range trees {
					decls(q, t, lang, c.srcs[i])
				}
			}
		})
		for _, t := range trees {
			t.Release()
		}
	}
}

func fingerprint(t *ts.Tree, lang *ts.Language) [32]byte {
	return sha256.Sum256([]byte(t.RootNode().SExpr(lang)))
}

// TestConcurrentParsers parses every file on 8 goroutines, each with its own
// parser but sharing the Language and the Query, and checks every tree and
// declaration list equals the sequential result. Run it with -race.
func TestConcurrentParsers(t *testing.T) {
	type job struct {
		c   corpus
		src []byte
		fp  [32]byte
		n   int
	}
	var jobs []job
	queries := map[string]*ts.Query{}
	for _, c := range load(t) {
		lang := c.s.lang()
		q, err := ts.NewQuery(c.s.query, lang)
		if err != nil {
			t.Fatal(err)
		}
		queries[c.s.name] = q
		p := ts.NewParser(lang)
		for _, src := range c.srcs {
			tr, _ := p.Parse(src)
			jobs = append(jobs, job{c, src, fingerprint(tr, lang), len(decls(q, tr, lang, src))})
			tr.Release()
		}
	}
	const workers = 8
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			parsers := map[string]*ts.Parser{}
			for i := range jobs {
				j := jobs[(i+w)%len(jobs)]
				lang := j.c.s.lang()
				p := parsers[j.c.s.name]
				if p == nil {
					p = ts.NewParser(lang)
					parsers[j.c.s.name] = p
				}
				tr, err := p.Parse(j.src)
				if err != nil {
					t.Error(err)
					return
				}
				if fingerprint(tr, lang) != j.fp {
					t.Errorf("worker %d: %s tree differs from sequential parse", w, j.c.s.name)
				}
				if n := len(decls(queries[j.c.s.name], tr, lang, j.src)); n != j.n {
					t.Errorf("worker %d: %s decls %d, want %d", w, j.c.s.name, n, j.n)
				}
				tr.Release()
			}
		}(w)
	}
	wg.Wait()
}

// TestSharedParserIsNotSafe documents, rather than asserts, what happens when
// two goroutines share one Parser; it only runs with TS_SPIKE_SHARED=1.
func TestSharedParserIsNotSafe(t *testing.T) {
	if os.Getenv("TS_SPIKE_SHARED") == "" {
		t.Skip("set TS_SPIKE_SHARED=1 to run")
	}
	c := load(t)[1] // go
	p := ts.NewParser(c.s.lang())
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, src := range c.srcs {
				tr, _ := p.Parse(src)
				tr.Release()
			}
		}()
	}
	wg.Wait()
}

// BenchmarkParseUnique is BenchmarkParse on a fresh copy of every file with a
// distinct trailing newline count, so no cache keyed on the input can hit.
func BenchmarkParseUnique(b *testing.B) {
	for _, c := range load(b) {
		b.Run(c.s.name, func(b *testing.B) {
			p := ts.NewParser(c.s.lang())
			b.SetBytes(c.bytes)
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				i++
				for _, src := range c.srcs {
					b.StopTimer()
					u := append(append([]byte{}, src...), bytes.Repeat([]byte{'\n'}, i%64+1)...)
					b.StartTimer()
					t, err := p.Parse(u)
					if err != nil {
						b.Fatal(err)
					}
					t.Release()
				}
			}
		})
	}
}
