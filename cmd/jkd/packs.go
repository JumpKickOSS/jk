package main

import (
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/internal/pipeline"
)

// builtinPacks are the packs jkd hosts in its own process: the Go pack, whose helper
// (jk-gocacheprog) ships beside jkd. The pipeline knows them only as injected packs.
func builtinPacks(version string) []pipeline.InProcessPack {
	dir := ""
	if exe, err := os.Executable(); err == nil {
		dir = filepath.Dir(exe)
	}
	opts := gopack.Options{Version: version, Dir: dir}
	return []pipeline.InProcessPack{{
		Descriptor: gopack.New(opts).Descriptor(),
		Dir:        dir,
		New:        func() pipeline.InProcessHost { return gopack.New(opts) },
	}}
}
