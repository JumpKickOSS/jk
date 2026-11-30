package main

import (
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/pipeline"
	sqlpack "jumpkick.build/jk/packs/sql"

	nodepack "jumpkick.build/jk/packs/node"
)

// builtinPacks are the packs jkd hosts in its own process: the Go pack, whose helper
// (jk-gocacheprog) ships beside jkd, and the Node pack, which plans npm's install, build and test
// scripts as actions and needs no process of its own to do it. The pipeline knows them only as
// injected packs.
func builtinPacks(version string) []pipeline.InProcessPack {
	dir := ""
	if exe, err := os.Executable(); err == nil {
		dir = filepath.Dir(exe)
	}
	opts := gopack.Options{Version: version, Dir: dir}
	nopts := nodepack.Options{Version: version}
	return []pipeline.InProcessPack{{
		Descriptor: gopack.New(opts).Descriptor(),
		Dir:        dir,
		New:        func() pipeline.InProcessHost { return gopack.New(opts) },
	}, {
		Descriptor: nodepack.New(nopts).Descriptor(),
		Dir:        dir,
		New:        func() pipeline.InProcessHost { return nodepack.New(nopts) },
	}}
}

// graphExtractors registers the graph extractors of the harnesses built into jkd: the SQL
// harness (its parser's compiled code cached under <home>/cache/wasm). They cost nothing
// until a workspace holds a file they read.
func graphExtractors(home string) func(*graph.Registry) error {
	return sqlpack.Registrar(sqlpack.Options{CacheDir: filepath.Join(home, "cache", "wasm")})
}
