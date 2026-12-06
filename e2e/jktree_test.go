package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/e2e/jktree"
)

// A copy of a tree the Java-only jk builds (packs/java/jvm, jk-java) is built here the way a Maven
// or Gradle project is: in its own form by its own tool (the installed Java-only jk, an old-jk arm),
// and in this jk's form by this jk. The two forms share no file: the copy this jk builds has its
// manifests in this jk's format and a lock this jk wrote, never the Java-only jk's jk-lock.toml.

// jkdForm turns the copy of a Java-only jk tree at tree into this jk's form: every manifest the
// workspace lists rewritten by the test-only translator (package jktree, never shipped), and the
// Java-only jk's jk-lock.toml removed (lockTree writes this jk's). It returns the manifests the
// rewrite changed.
func jkdForm(t testing.TB, tree string) []string {
	t.Helper()
	changed, err := jktree.RewriteWorkspace(tree, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(tree, "jk-lock.toml")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return changed
}

// lockTree runs this jk's `jk lock` over tree (in jkdForm) in e's private home and stores, or
// fails the test saying why.
func lockTree(t testing.TB, e *env, tree string) {
	t.Helper()
	r := e.jk(tree, "lock")
	if r.code != 0 {
		t.Fatalf("jk lock of %s: %s", tree, r)
	}
	t.Logf("jk lock of the copy: %v", r.wall)
}
