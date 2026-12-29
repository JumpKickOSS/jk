package pipeline

import (
	"context"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// A build.gradle beside a package.json is the files of two packs, and a build asks for a jk.toml
// that chooses one; the import is what writes it, whether or not the file is named.
func TestAnImportReadsABuildBesideAnotherPacksFile(t *testing.T) {
	imports := &includingHost{d: protocol.Descriptor{Pack: "demo", Version: "1", Contract: protocol.ContractVersion, Depth: protocol.DepthIntercept, Resolution: "none",
		NativeFiles: []protocol.NativeFile{{Pattern: "other.build", Role: "import"}, {Pattern: "other.build", Role: "marker"}}, Methods: []string{"project/import"}}}
	imports.more = func(mux *rpc.Mux) {
		mux.Register("project/import", rpc.Typed(func(context.Context, protocol.ImportParams) (protocol.ImportResult, error) {
			return protocol.ImportResult{}, nil
		}))
	}
	marked := fakeInProcess("marked")
	marked.Descriptor.NativeFiles = []protocol.NativeFile{{Pattern: "marked.json", Role: "marker"}}
	dir := t.TempDir()
	t.Setenv("JK_CEILING_DIRECTORIES", filepath.Dir(dir))
	writeFiles(t, dir, map[string]string{"other.build": "x\n", "marked.json": "{}\n"})
	p, err := New(Config{Home: t.TempDir(), HelperDir: t.TempDir(), InProcess: []InProcessPack{{Descriptor: imports.d, New: func() InProcessHost { return imports }}, marked}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	for _, source := range []string{"other.build", ""} {
		r, err := p.ProjectImport(context.Background(), protocol.ImportParams{Dir: dir, Source: source})
		if err != nil {
			t.Errorf("source %q: %v", source, err)
		} else if r.Pack != "demo" || filepath.Base(r.Source) != "other.build" {
			t.Errorf("source %q: %+v", source, r)
		}
	}
}
