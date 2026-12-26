package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The trees of the install benchmark (installcost_bench_test.go): packages written from a fixed
// seed, so every machine measures the same bytes, laid straight into an npm cache by content
// (npm takes a locked tarball from there by its integrity and asks no registry). Their shapes are
// those of two real Angular front ends' installs, by the sizes of their files; no name, code or
// text of theirs is here.

// installShape is one tree's shape.
type installShape struct {
	name     string
	packages int     // but the icon package
	files    int     // but the icon package's
	big      []int64 // the sizes, in KiB, of its few files over 1 MiB, among files
	icons    int     // files of the one icon package
}

// installShapes: front is an ordinary front end (18,175 files, 235 MiB); icons is one that also
// depends on an icon package of 23,595 tiny files (42,863 files, 262 MiB).
var installShapes = []installShape{
	{name: "front", packages: 281, files: 18175,
		big: []int64{19400, 11200, 5500, 5100, 4000, 3300, 2900, 2500, 2200, 2000, 1800, 1600, 1500, 1400, 1300, 1200, 1100}},
	{name: "icons", packages: 285, files: 19268, icons: 23595,
		big: []int64{19400, 11200, 5500, 5100, 4400, 4000, 3300, 2900, 2500, 2200, 2000, 1800, 1600, 1500, 1400, 1300, 1200, 1100}},
}

// installSizes are the quantiles of the sizes of a front end's files but the icons and the few
// over 1 MiB: half are under 1.3 KB, one in a hundred over 165 KB.
var installSizes = []struct{ at, size float64 }{
	{0, 20}, {.05, 186}, {.1, 272}, {.25, 473}, {.5, 1248}, {.75, 3378}, {.9, 8803}, {.95, 20938}, {.99, 166770}, {1, 1 << 20},
}

// installSize is the size at quantile q, between the table's on a logarithmic scale.
func installSize(q float64) int {
	for i := 1; i < len(installSizes); i++ {
		a, b := installSizes[i-1], installSizes[i]
		if q <= b.at {
			f := (q - a.at) / (b.at - a.at)
			return int(math.Exp(math.Log(a.size) + f*(math.Log(b.size)-math.Log(a.size))))
		}
	}
	return 1 << 20
}

// installText is text that compresses as a package's code does (about 4 to 1).
func installText(r *rand.Rand, n int) []byte {
	words := strings.Fields("const return function export import class if else for while this value index node type string number " +
		"result options context element render update signal effect observer request response schema validate parse token")
	var b bytes.Buffer
	for b.Len() < n {
		fmt.Fprintf(&b, "%s %s%d = %s(%s.%s);\n", words[r.Intn(6)], words[r.Intn(len(words))], r.Intn(5000),
			words[r.Intn(len(words))], words[r.Intn(len(words))], words[r.Intn(len(words))])
	}
	return b.Bytes()[:n]
}

type installFile struct {
	path string
	data []byte
}

// installPackage is one package of a shape: its name and its files' sizes.
type installPackage struct {
	name  string
	sizes []int
	bin   bool
	icons int
	patch int // its version is 1.0.<patch>; above 0 one file in four has another text than at 0
}

func (p installPackage) version() string { return fmt.Sprintf("1.0.%d", p.patch) }

func installPackages(s installShape) []installPackage {
	r := rand.New(rand.NewSource(1))
	pkgs := make([]installPackage, s.packages)
	weights, sum := make([]float64, s.packages), 0.0
	for i := range pkgs {
		pkgs[i].name = fmt.Sprintf("bench-part-%03d", i)
		if i%3 == 0 {
			pkgs[i].name = fmt.Sprintf("@bench/part-%03d", i)
		}
		pkgs[i].bin = i%14 == 5
		weights[i] = math.Exp(r.NormFloat64() * 1.6) // a few packages hold most of the files
		sum += weights[i]
	}
	small := s.files - len(s.big) - s.packages // each package's package.json is one file
	sizes := make([]int, small)
	for i := range sizes {
		sizes[i] = installSize((float64(i) + .5) / float64(small))
	}
	r.Shuffle(small, func(i, j int) { sizes[i], sizes[j] = sizes[j], sizes[i] })
	for i, given := 0, 0; i < s.packages; i++ {
		n := int(weights[i] / sum * float64(small))
		if i == s.packages-1 {
			n = small - given
		}
		n = min(n, small-given)
		pkgs[i].sizes = sizes[given : given+n : given+n]
		given += n
	}
	for i, kib := range s.big {
		p := &pkgs[(i*37+11)%s.packages]
		p.sizes = append(p.sizes, int(kib<<10))
	}
	if s.icons > 0 {
		pkgs = append(pkgs, installPackage{name: "@bench/icons", icons: s.icons - 1})
	}
	return pkgs
}

// installFiles are p's files but its package.json. One file in twenty is one of forty texts many
// packages hold (a licence), and two in five of the icons are another style's, byte for byte.
func installFiles(p installPackage, n int, pool []byte) []installFile {
	r := rand.New(rand.NewSource(int64(1000 + n)))
	if p.icons > 0 {
		out := make([]installFile, 0, p.icons)
		styles := []string{"outlined", "rounded", "sharp"}
		for i := range p.icons {
			icon, style := i/len(styles), i%len(styles)
			seed := int64(icon)*3 + int64(style)
			if icon%100 < 58 {
				seed = int64(icon) * 3
			}
			ir := rand.New(rand.NewSource(seed))
			var b strings.Builder
			b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" height="48" viewBox="0 -960 960 960" width="48"><path d="M`)
			for range 14 + int(ir.ExpFloat64()*32) {
				fmt.Fprintf(&b, "%d-%dq%d ", ir.Intn(900), ir.Intn(900), ir.Intn(90))
			}
			b.WriteString(`"/></svg>`)
			out = append(out, installFile{fmt.Sprintf("%s/icon_%04d.svg", styles[style], icon), []byte(b.String())})
		}
		return out
	}
	dirs := []string{""}
	for i := range len(p.sizes) / 14 {
		dirs = append(dirs, dirs[r.Intn(len(dirs))]+[]string{"lib", "dist", "esm", "types", "src"}[i%5]+fmt.Sprint(i)+"/")
	}
	out := make([]installFile, len(p.sizes))
	for i, size := range p.sizes {
		b := make([]byte, 0, size)
		if i%20 == 7 && size < 20000 {
			b = append(b, fmt.Sprintf("Licence %d\n", r.Intn(40))...)
			b = append(b, pool[:1000]...)
		} else {
			b = append(b, fmt.Sprintf("// %d %d\n", n, i)...)
			for len(b) < size { // big files are part code, part what does not compress
				k := min(size-len(b), 1<<16)
				if size > 4<<20 && r.Intn(3) == 0 {
					noise := make([]byte, k)
					r.Read(noise)
					b = append(b, noise...)
					continue
				}
				from := r.Intn(len(pool) - k)
				b = append(b, pool[from:from+k]...)
			}
			b = b[:size]
		}
		if p.patch > 0 && i%4 == 1 {
			b = append(b, fmt.Sprintf("// %s\n", p.version())...)
		}
		out[i] = installFile{fmt.Sprintf("%sm%04d.js", dirs[r.Intn(len(dirs))], i), b}
	}
	return out
}

// installFixture lays shape s down under dir: the project (web/, a member with a locked install and
// nothing to build) and the npm cache holding every tarball its lock names. A fixture already
// there is used again: the bytes are the same every time.
func installFixture(t *testing.T, s installShape, dir string) (project, npmCache string) {
	t.Helper()
	project, npmCache = filepath.Join(dir, "project"), filepath.Join(dir, "npm")
	whole := filepath.Join(dir, "whole")
	if _, err := os.Stat(whole); err == nil {
		return project, npmCache
	}
	pkgs := installPackages(s)
	pool := installText(rand.New(rand.NewSource(2)), 4<<20)
	integrity := make([]string, len(pkgs))
	var files, bytesIn int64
	var mu sync.Mutex
	var firstErr error
	todo := make(chan int)
	var wg sync.WaitGroup
	for range runtime.NumCPU() {
		wg.Go(func() {
			for i := range todo {
				sum, n, size, err := installTarball(pkgs[i], i, pool, npmCache)
				mu.Lock()
				integrity[i] = sum
				files, bytesIn = files+n, bytesIn+size
				if err != nil && firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		})
	}
	for i := range pkgs {
		todo <- i
	}
	close(todo)
	wg.Wait()
	if firstErr != nil {
		t.Fatal(firstErr)
	}
	deps, locked := map[string]string{}, map[string]any{}
	for i, p := range pkgs {
		deps[p.name] = "1.0.0"
		e := map[string]any{"version": "1.0.0", "integrity": integrity[i],
			"resolved": fmt.Sprintf("https://registry.npmjs.org/%s/-/%s-1.0.0.tgz", p.name, filepath.Base(p.name))}
		if p.bin {
			e["bin"] = map[string]string{filepath.Base(p.name): "cli.js"}
		}
		locked["node_modules/"+p.name] = e
	}
	locked[""] = map[string]any{"name": "web", "version": "1.0.0", "dependencies": deps}
	text := func(v any) string {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	writeFile(t, filepath.Join(project, "jk.toml"), "name = \"bench\"\nversion = \"1.0.0\"\n\n[workspace]\nmembers = [\"web\"]\n")
	writeFile(t, filepath.Join(project, "web/jk.toml"), "name = \"web\"\npack = \"node\"\n")
	writeFile(t, filepath.Join(project, "web/package.json"), text(map[string]any{"name": "web", "version": "1.0.0", "private": true, "dependencies": deps}))
	writeFile(t, filepath.Join(project, "web/package-lock.json"), text(map[string]any{"name": "web", "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": locked}))
	writeFile(t, whole, fmt.Sprintf("%d files, %.1f MiB\n", files, float64(bytesIn)/(1<<20)))
	return project, npmCache
}

// installTarball writes p's tarball into the npm cache under its integrity, which it returns with
// the package's files and bytes.
func installTarball(p installPackage, n int, pool []byte, npmCache string) (integrity string, files, size int64, err error) {
	manifest := map[string]any{"name": p.name, "version": p.version(), "main": "cli.js"}
	all := installFiles(p, n, pool)
	if p.bin && len(all) > 0 {
		manifest["bin"] = map[string]string{filepath.Base(p.name): "cli.js"}
		all[0].path = "cli.js"
	}
	pj, err := json.Marshal(manifest)
	if err != nil {
		return "", 0, 0, err
	}
	all = append(all, installFile{"package.json", pj})
	slices.SortFunc(all, func(a, b installFile) int { return strings.Compare(a.path, b.path) })
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, f := range all {
		if err := tw.WriteHeader(&tar.Header{Name: "package/" + f.path, Mode: 0o644, Size: int64(len(f.data)), Typeflag: tar.TypeReg}); err != nil {
			return "", 0, 0, err
		}
		if _, err := tw.Write(f.data); err != nil {
			return "", 0, 0, err
		}
		files, size = files+1, size+int64(len(f.data))
	}
	if err := tw.Close(); err != nil {
		return "", 0, 0, err
	}
	if err := zw.Close(); err != nil {
		return "", 0, 0, err
	}
	sum := sha512.Sum512(buf.Bytes())
	h := hex.EncodeToString(sum[:])
	at := filepath.Join(npmCache, "_cacache", "content-v2", "sha512", h[:2], h[2:4], h[4:])
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		return "", 0, 0, err
	}
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:]), files, size, os.WriteFile(at, buf.Bytes(), 0o644)
}

// installBumps is how many one-package changes of a lock installBump makes one after another.
const installBumps = 10

// installBump moves the nth of ten packages, spread over the tree, to its next patch version in the
// lock and manifest of web, its tarball laid into the npm cache; it returns the bytes of the
// package's files that changed.
func installBump(t *testing.T, s installShape, npmCache, web string, nth int) (changed int64) {
	t.Helper()
	pkgs := installPackages(s)
	i := (nth*29 + 10) % s.packages
	p := pkgs[i]
	p.patch = 1
	sum, _, _, err := installTarball(p, i, installText(rand.New(rand.NewSource(2)), 4<<20), npmCache)
	if err != nil {
		t.Fatal(err)
	}
	for j, size := range p.sizes {
		if j%4 == 1 {
			changed += int64(size)
		}
	}
	for _, f := range []string{"package.json", "package-lock.json"} {
		at := filepath.Join(web, f)
		text, err := os.ReadFile(at)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(text, &v); err != nil {
			t.Fatal(err)
		}
		deps := v
		if f == "package-lock.json" {
			all := v["packages"].(map[string]any)
			deps = all[""].(map[string]any)
			e := all["node_modules/"+p.name].(map[string]any)
			e["version"], e["integrity"] = p.version(), sum
			e["resolved"] = strings.Replace(e["resolved"].(string), "-1.0.0.tgz", "-"+p.version()+".tgz", 1)
		}
		deps["dependencies"].(map[string]any)[p.name] = p.version()
		out, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, at, string(out)+"\n")
	}
	return changed
}
