package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testClaims mimics four packs: a JVM pack (java, which suggests its own keys), a Go pack, a Node
// pack and a .NET pack.
func testClaims(t testing.TB) *Claims {
	t.Helper()
	c, err := NewClaims([]string{"lint"},
		PackClaim{
			Pack:        "java",
			Toolchain:   "jdk",
			Keys:        []string{"version", "group", "kotlin", "dependencies", "test-dependencies", "application", "javac", "test"},
			NativeFiles: []NativeFile{{Pattern: "pom.xml", Role: RoleImport}},
		},
		PackClaim{
			Pack:        "go",
			Toolchain:   "go",
			NativeFiles: []NativeFile{{Pattern: "go.mod", Role: RoleTruth}, {Pattern: "go.sum", Role: RoleLock}},
		},
		PackClaim{
			Pack:        "node",
			Toolchain:   "node",
			NativeFiles: []NativeFile{{Pattern: "package.json", Role: RoleMarker}, {Pattern: "package-lock.json", Role: RoleLock}},
		},
		PackClaim{
			Pack:        "dotnet",
			Toolchain:   "dotnet",
			NativeFiles: []NativeFile{{Pattern: "*.csproj", Role: RoleTruth}},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// writeTree writes files (relative path → content) under root. A path ending in "/" is a
// directory.
func writeTree(t testing.TB, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if strings.HasSuffix(rel, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// errText is err's message with dir replaced by "<dir>" and "\" by "/".
func errText(err error, dir string) string {
	if err == nil {
		return ""
	}
	s := strings.ReplaceAll(err.Error(), dir, "<dir>")
	return strings.ReplaceAll(s, `\`, "/")
}

func load(t testing.TB, root string) *Workspace {
	t.Helper()
	w, err := Load(root, LoadOptions{Claims: testClaims(t)})
	if err != nil {
		t.Fatal(err)
	}
	return w
}
