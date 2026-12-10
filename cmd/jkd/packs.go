package main

import (
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/pipeline"
	gradlepack "jumpkick.build/jk/packs/gradle"
	mavenpack "jumpkick.build/jk/packs/maven"
	nodepack "jumpkick.build/jk/packs/node"
	sqlpack "jumpkick.build/jk/packs/sql"
)

// builtinPacks are the packs jkd hosts in its own process: the Go pack, whose helper
// (jk-gocacheprog) ships beside jkd, the Node pack, which plans npm's install, build and test
// scripts as actions and needs no process of its own to do it, and the delegate packs that run an
// unmodified project's own build tool the same way, one per tool. The pipeline knows them only as injected packs.
func builtinPacks(version string) []pipeline.InProcessPack {
	dir := ""
	if exe, err := os.Executable(); err == nil {
		dir = filepath.Dir(exe)
	}
	// The go command keeps its own cache unless JK_GO_CACHEPROG=1 routes it through jk's CAS
	// (gopack.Options.CacheThroughCAS says why that is not the default).
	opts := gopack.Options{Version: version, Dir: dir, CacheThroughCAS: os.Getenv("JK_GO_CACHEPROG") == "1"}
	nopts := nodepack.Options{Version: version}
	mopts := mavenpack.Options{Version: version}
	gopts := gradlepack.Options{Version: version}
	return []pipeline.InProcessPack{{
		Descriptor: gopack.New(opts).Descriptor(),
		Dir:        dir,
		New:        func() pipeline.InProcessHost { return gopack.New(opts) },
	}, {
		Descriptor: nodepack.New(nopts).Descriptor(),
		Dir:        dir,
		New:        func() pipeline.InProcessHost { return nodepack.New(nopts) },
	}, {
		Descriptor: mavenpack.New(mopts).Descriptor(),
		Dir:        dir,
		New:        func() pipeline.InProcessHost { return mavenpack.New(mopts) },
	}, {
		Descriptor: gradlepack.New(gopts).Descriptor(),
		Dir:        dir,
		New:        func() pipeline.InProcessHost { return gradlepack.New(gopts) },
	}}
}

// graphExtractors registers the graph extractors of the harnesses built into jkd: the SQL
// harness (its parser's compiled code cached under <home>/cache/wasm). They cost nothing
// until a workspace holds a file they read.
func graphExtractors(home string) func(*graph.Registry) error {
	return sqlpack.Registrar(sqlpack.Options{CacheDir: filepath.Join(home, "cache", "wasm")})
}
