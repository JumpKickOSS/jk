package gradlepack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnreportedNamesTheClassesGradleLeftOut(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"src/test/java/a/ATest.java":                       "package a;\nclass ATest {\n    @Test\n    void a() { System.exit(0); }\n}\n",
		"src/test/java/a/BTest.java":                       "package a;\nclass BTest {\n    @Test void b() {}\n}\n",
		"src/test/java/a/NestedTest.java":                  "package a;\nclass NestedTest {\n    @Nested class In { \n    @Test void b() {} }\n}\n",
		"src/test/java/a/BaseTest.java":                    "package a;\nabstract class BaseTest {\n    @Test void b() {}\n}\n",
		"src/test/java/a/OffTest.java":                     "package a;\n@Disabled(\"later\")\nclass OffTest {\n    @Test void b() {}\n}\n",
		"src/test/java/a/Helper.java":                      "package a;\nclass Helper {}\n",
		"build/test-results/test/binary/results.bin":       "",
		"build/test-results/test/TEST-a.BTest.xml":         "<testsuite/>",
		"build/test-results/test/TEST-a.NestedTest$In.xml": "<testsuite/>",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := &member{id: ".", dir: root, label: "app", build: &Build{Dir: root, Projects: []Project{{Dir: "."}}}}
	reports := []string{filepath.Join(root, "build", "test-results", "test")}
	got, err := unreported(m, reports)
	if err != nil || len(got) != 1 || !strings.Contains(got[0].Message, "no result of a.ATest: ") {
		t.Errorf("%+v, %v", got, err)
	}
	// A test task that never ran leaves no record of its own.
	if err := os.RemoveAll(filepath.Join(reports[0], "binary")); err != nil {
		t.Fatal(err)
	}
	if got, err := unreported(m, reports); err != nil || len(got) != 0 {
		t.Errorf("without a run: %+v, %v", got, err)
	}
}
