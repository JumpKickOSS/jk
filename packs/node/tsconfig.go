package nodepack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/osfile"
)

// tsReach is what a package's tsconfig and jsconfig files lead to, at any depth.
type tsReach struct {
	files    []string // the files read, absolute
	projects []string // the directories of the projects referenced (tsc -b reads their sources)
	packages []string // the packages extended by name
	sources  []string // the directories include, files and compilerOptions.paths lead to
}

// tsSettings are the parts of a tsconfig that name sources, its own over those of the files it
// extends: each is taken whole from the last file that has it, and its relative paths are the paths
// of that file's directory.
type tsSettings struct {
	include, files []string // absolute
	paths          []string // the targets of compilerOptions.paths, as written
	pathsDir       string   // the directory of the file that has them
	baseURL        string   // absolute, "" for none: what paths are relative to when it is set

	outDir, rootDir, buildInfo string // absolute, "" for none
	noEmit, incremental        bool
}

// tsconfig is one file as written.
type tsconfig struct {
	Extends    json.RawMessage `json:"extends"`
	Include    json.RawMessage `json:"include"`
	Files      json.RawMessage `json:"files"`
	References []struct {
		Path string `json:"path"`
	} `json:"references"`
	CompilerOptions struct {
		BaseURL         *string         `json:"baseUrl"`
		Paths           json.RawMessage `json:"paths"`
		OutDir          *string         `json:"outDir"`
		RootDir         *string         `json:"rootDir"`
		TSBuildInfoFile *string         `json:"tsBuildInfoFile"`
		NoEmit          *bool           `json:"noEmit"`
		Composite       *bool           `json:"composite"`
		Incremental     *bool           `json:"incremental"`
	} `json:"compilerOptions"`
}

// readTSConfig is the file at f; ok is false when it is none TypeScript reads.
func readTSConfig(f string) (tc tsconfig, ok bool) {
	b, err := os.ReadFile(f)
	return tc, err == nil && json.Unmarshal(stripJSONC(b), &tc) == nil
}

// extended are the files tc, at f, extends, and the packages it extends by name.
func (tc *tsconfig) extended(f string) (files, packages []string) {
	for _, e := range jsonStrings(tc.Extends) {
		if !strings.HasPrefix(e, "./") && !strings.HasPrefix(e, "../") && e != ".." && e != "." && !filepath.IsAbs(e) {
			packages = append(packages, e)
			continue
		}
		at := fromDir(filepath.Dir(f), e)
		if !osfile.IsFile(at) {
			at += ".json"
		}
		files = append(files, at)
	}
	return files, packages
}

// followTSConfigs reads the tsconfig and jsconfig files in dir and what they extend and reference.
func followTSConfigs(dir string) tsReach {
	var out tsReach
	queue := filesMatching(dir, []string{"tsconfig*.json", "jsconfig*.json"})
	seen := map[string]bool{}
	projects := map[string]bool{} // read as projects of their own, not only as what one extends
	for _, f := range queue {
		projects[f] = true
	}
	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		if projects[f] {
			projects[f] = false // its sources once, however often it is met
			for _, d := range settingsOf(f, nil).sources() {
				if !slices.Contains(out.sources, d) {
					out.sources = append(out.sources, d)
				}
			}
		}
		if seen[f] {
			continue
		}
		seen[f] = true
		if !osfile.IsFile(f) {
			continue
		}
		out.files = append(out.files, f)
		tc, ok := readTSConfig(f)
		if !ok {
			continue
		}
		files, packages := tc.extended(f)
		queue = append(queue, files...)
		out.packages = append(out.packages, packages...)
		for _, r := range tc.References {
			if r.Path == "" {
				continue
			}
			at := fromDir(filepath.Dir(f), r.Path)
			if !osfile.IsFile(at) {
				at = filepath.Join(at, "tsconfig.json")
			}
			queue = append(queue, at)
			if _, met := projects[at]; !met {
				projects[at] = true
			}
			out.projects = append(out.projects, filepath.Dir(at))
		}
	}
	return out
}

// settingsOf are f's settings; within are the files that extend it, which it may not extend again.
func settingsOf(f string, within []string) tsSettings {
	var s tsSettings
	tc, ok := readTSConfig(f)
	if !ok || slices.Contains(within, f) {
		return s
	}
	dir := filepath.Dir(f)
	files, _ := tc.extended(f)
	for _, e := range files {
		base := settingsOf(e, append(slices.Clone(within), f))
		if base.include != nil {
			s.include = base.include
		}
		if base.files != nil {
			s.files = base.files
		}
		if base.paths != nil {
			s.paths, s.pathsDir = base.paths, base.pathsDir
		}
		for _, v := range []struct{ to, from *string }{{&s.baseURL, &base.baseURL}, {&s.outDir, &base.outDir}, {&s.rootDir, &base.rootDir}, {&s.buildInfo, &base.buildInfo}} {
			if *v.from != "" {
				*v.to = *v.from
			}
		}
		s.noEmit, s.incremental = base.noEmit, base.incremental
	}
	if tc.Include != nil {
		s.include = fromDirAll(dir, jsonStrings(tc.Include))
	}
	if tc.Files != nil {
		s.files = fromDirAll(dir, jsonStrings(tc.Files))
	}
	if tc.CompilerOptions.Paths != nil {
		s.paths, s.pathsDir = nonNil(jsonStrings(tc.CompilerOptions.Paths)), dir
	}
	o := tc.CompilerOptions
	for _, v := range []struct{ to, from *string }{{&s.baseURL, o.BaseURL}, {&s.outDir, o.OutDir}, {&s.rootDir, o.RootDir}, {&s.buildInfo, o.TSBuildInfoFile}} {
		if v.from != nil {
			at := dir
			own, ok := strings.CutPrefix(*v.from, "${configDir}")
			if ok {
				own = "." + own // the directory of the file that was asked about, whatever it extends
				if len(within) > 0 {
					at = filepath.Dir(within[0])
				}
			}
			*v.to = fromDir(at, own)
		}
	}
	for _, v := range []struct{ to, from *bool }{{&s.noEmit, o.NoEmit}, {&s.incremental, o.Incremental}, {&s.incremental, o.Composite}} {
		if v.from != nil && (v.from != o.Composite || *v.from) { // composite is incremental, whatever that says
			*v.to = *v.from
		}
	}
	return s
}

// buildInfos are the files, relative to the member and outside its output directory, in which
// TypeScript notes what it has written there (tsc -b, composite, incremental). They belong to that
// output: jk empties the directory before a build, and a compiler that still found its notes would
// write only what changed since, and leave the rest missing.
func buildInfos(m *member) []string {
	builds := false // a script says tsc -b, which notes what it wrote whatever the configuration says
	for _, s := range m.pj.Scripts {
		builds = builds || strings.Contains(s, "tsc -b") || strings.Contains(s, "tsc --build")
	}
	var out []string
	for _, f := range followTSConfigs(m.dir).files {
		if in, ok := relIn(m.dir, f); !ok || !strings.HasSuffix(in, ".json") {
			continue
		}
		s := settingsOf(f, nil)
		if s.noEmit || !s.incremental && !builds {
			continue
		}
		at := s.buildInfo
		if at == "" {
			name := strings.TrimSuffix(f, ".json") + ".tsbuildinfo"
			switch rel, err := filepath.Rel(s.rootDir, name); {
			case s.outDir == "":
				at = name
			case s.rootDir != "" && err == nil:
				at = filepath.Join(s.outDir, rel)
			default:
				at = filepath.Join(s.outDir, filepath.Base(name))
			}
		}
		rel, ok := relIn(m.dir, at)
		elsewhere := func(d string) bool { return rel == d || strings.HasPrefix(rel, d+"/") }
		if !ok || slices.Contains(out, rel) || elsewhere(m.out.Dir) || slices.ContainsFunc(m.nested, elsewhere) || slices.Contains(strings.Split(rel, "/"), "node_modules") {
			continue
		}
		out = append(out, rel)
	}
	return out
}

// sources are the directories the settings lead to: the part of a pattern before its first
// wildcard, the directory of a file, for what the file imports lies beside it. Installed packages are
// the lock file's.
func (s tsSettings) sources() []string {
	base := s.baseURL
	if base == "" {
		base = s.pathsDir
	}
	var out []string
	for _, p := range slices.Concat(s.include, s.files, fromDirAll(base, s.paths)) {
		slashed := filepath.ToSlash(p)
		at, _, glob := strings.Cut(slashed, "*")
		if q := strings.IndexByte(at, '?'); q >= 0 {
			at, glob = at[:q], true
		}
		if glob {
			at = at[:strings.LastIndexByte(at, '/')+1]
		}
		d := filepath.Clean(filepath.FromSlash(at))
		if fi, err := os.Stat(d); !glob && (err != nil || !fi.IsDir()) {
			d = filepath.Dir(d)
		}
		if !slices.Contains(strings.Split(filepath.ToSlash(d), "/"), "node_modules") {
			out = append(out, d)
		}
	}
	return out
}

func fromDirAll(dir string, ps []string) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, fromDir(dir, p))
	}
	return out
}

func nonNil(ps []string) []string {
	if ps == nil {
		return []string{}
	}
	return ps
}
