package e2e

import (
	"slices"
	"testing"
)

// kind = "tests" in a workspace jkd reads member by member: a member's tests read a sibling's test
// classes (lib's LibFixtures), an edge to a sibling without tests (api) holds nothing and plans
// nothing, and the member's own test classes load from a target/test-classes path, as ArchUnit's
// DoNotIncludeTests expects (the alias CaseRun gives the test JVM).
func TestJavaTestsKindSibling(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javatestsdep")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	var passed []string
	for _, ev := range looseEvents(r.stdout) {
		res, ok := ev["result"].(map[string]any)
		if ok && ev["type"] == "test-case" && res["outcome"] == "passed" {
			if test, ok := res["test"].(map[string]any); ok {
				passed = append(passed, test["case"].(string))
			}
		}
	}
	slices.Sort(passed)
	if want := []string{"loadsFromTestClasses()", "readsLibsTestClasses()"}; !slices.Equal(passed, want) {
		t.Errorf("passed %v, want %v\n%s", passed, want, tail(r.stdout, 30))
	}
}
