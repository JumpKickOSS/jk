package syntactic

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// benchFile is one corpus file at its workspace path.
type benchFile struct {
	path string
	src  []byte
}

// corpus reads every file with suffix under root, skipping testdata, vendor
// and hidden directories; nil when root does not exist.
func corpus(b *testing.B, root, suffix string) []benchFile {
	b.Helper()
	var out []benchFile
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == "testdata" || n == "vendor" || n == "node_modules" || n == "build" ||
				(strings.HasPrefix(n, ".") && p != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, suffix) {
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			out = append(out, benchFile{filepath.ToSlash(rel), src})
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		b.Fatal(err)
	}
	return out
}

func totalBytes(files []benchFile) int64 {
	var n int64
	for _, f := range files {
		n += int64(len(f.src))
	}
	return n
}

// extractAll extracts every file with workers goroutines and returns the
// fragments (in corpus order) and how many were partial.
func extractAll(b *testing.B, x graph.Extractor, files []benchFile, workers int) ([]*graph.Fragment, int) {
	frags := make([]*graph.Fragment, len(files))
	var next, partial atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(files) {
					return
				}
				f, err := x.Extract(files[i].path, files[i].src)
				if err != nil {
					b.Error(err)
					return
				}
				if f.Files[0].Partial {
					partial.Add(1)
				}
				frags[i] = f
			}
		}()
	}
	wg.Wait()
	return frags, int(partial.Load())
}

func benchExtract(b *testing.B, x graph.Extractor, files []benchFile) {
	if len(files) == 0 {
		b.Skip("corpus not present")
	}
	x.Extract("warm", nil)
	for _, mode := range []struct {
		name    string
		workers int
	}{{"serial", 1}, {"parallel", runtime.GOMAXPROCS(0)}} {
		b.Run(mode.name, func(b *testing.B) {
			b.SetBytes(totalBytes(files))
			partial := 0
			start := time.Now()
			for b.Loop() {
				_, partial = extractAll(b, x, files, mode.workers)
			}
			el := time.Since(start)
			b.ReportMetric(float64(len(files))*float64(b.N)/el.Seconds(), "files/s")
			b.ReportMetric(float64(len(files)), "files")
			b.ReportMetric(float64(partial), "partial")
		})
	}
}

func benchLink(b *testing.B, x graph.Extractor, files []benchFile) {
	if len(files) == 0 {
		b.Skip("corpus not present")
	}
	frags, _ := extractAll(b, x, files, runtime.GOMAXPROCS(0))
	var nodes, edges int
	for b.Loop() {
		l := graph.NewLinker("bench")
		for _, f := range frags {
			if err := l.Put(f); err != nil {
				b.Fatal(err)
			}
		}
		nodes, edges = l.Graph().Size()
	}
	b.ReportMetric(float64(nodes), "nodes")
	b.ReportMetric(float64(edges), "edges")
	b.ReportMetric(float64(len(frags)), "files")
}

// jkdRoot is this repository's root.
const jkdRoot = "../../../.."

// javaCorpus is a read-only Java tree; SYNTACTIC_JAVA_CORPUS overrides it.
func javaCorpus() string {
	if d := os.Getenv("SYNTACTIC_JAVA_CORPUS"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "src", "oss", "jk-java", "shared", "code-graph") // the frozen Java-only jk
}

func BenchmarkExtractGo(b *testing.B) {
	benchExtract(b, NewGo(Options{GoModules: []GoModule{{Path: "jumpkick.build/jk"}}}), corpus(b, jkdRoot, ".go"))
}

func BenchmarkExtractJava(b *testing.B) {
	benchExtract(b, NewJava(Options{}), corpus(b, javaCorpus(), ".java"))
}

// BenchmarkExtractTS reads a TypeScript project's .ts files, SYNTACTIC_TS_CORPUS (opt-in: a clone
// of a real project, as docs/design/typescript.md measured ky and nest; skipped without it).
func BenchmarkExtractTS(b *testing.B) {
	root := os.Getenv("SYNTACTIC_TS_CORPUS")
	if root == "" {
		b.Skip("opt-in: SYNTACTIC_TS_CORPUS=<a TypeScript project>")
	}
	benchExtract(b, NewTypeScript(Options{}), corpus(b, root, ".ts"))
}

func BenchmarkLinkGo(b *testing.B) {
	benchLink(b, NewGo(Options{GoModules: []GoModule{{Path: "jumpkick.build/jk"}}}), corpus(b, jkdRoot, ".go"))
}

func BenchmarkLinkJava(b *testing.B) {
	benchLink(b, NewJava(Options{}), corpus(b, javaCorpus(), ".java"))
}
