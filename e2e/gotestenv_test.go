package e2e

import (
	"path/filepath"
	"testing"
)

// go test runs on the toolchain jk chose with jk's own settings, whatever the caller's environment
// names: a GOROOT of another or a removed install (its compiler and the bound go refuse each other), a
// GOTOOLCHAIN, and under --offline a GOPROXY.
func TestGoTestRunsOnTheBoundToolchain(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	gone := filepath.Join(t.TempDir(), "gone")
	write(t, filepath.Join(dir, "calc", "bound_test.go"), "package calc\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n"+
		"func TestBound(t *testing.T) {\n\tif v := os.Getenv(\"GOROOT\"); v == \"\" || v == os.Getenv(\"E2E_GONE\") {\n\t\tt.Errorf(\"GOROOT=%q\", v)\n\t}\n"+
		"\tif v := os.Getenv(\"GOPROXY\"); v != \"off\" {\n\t\tt.Errorf(\"GOPROXY=%q\", v)\n\t}\n}\n")
	r := e.run(dir, []string{"GOROOT=" + gone, "E2E_GONE=" + gone, "GOPROXY=https://proxy.invalid", "GOTOOLCHAIN=go1.22.1"}, filepath.Join(bin, exe("jk")), "test", "--offline")
	if r.code != 0 {
		t.Fatalf("jk test --offline: %s", r)
	}
}
