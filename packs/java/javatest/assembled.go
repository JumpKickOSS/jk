package javatest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// assembledParts are what packs/java/assemble.sh lays down beside pack.json, each of which a
// launch reads: the host's jars, the plugin workers (jk's Kotlin and Groovy compilers among them),
// the manifest rewriter, and the describe answer.
var assembledParts = []string{"lib/jk-pack-host.jar", "describe.json", "plugins", "bin"}

// Assembled reports whether the Java pack in dir is assembled: ok when every part is there; not
// ok with an empty problem when none is (a test skips: nothing was built here); not ok with a
// problem when only some are, a copy that left parts out, which a test must fail on rather than
// let a Kotlin or plugin test fail for a reason it does not name.
func Assembled(dir string) (ok bool, problem string) {
	var missing []string
	for _, p := range assembledParts {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
			missing = append(missing, p)
		}
	}
	switch {
	case len(missing) == 0:
		return true, ""
	case len(missing) == len(assembledParts):
		return false, ""
	}
	return false, fmt.Sprintf("the Java pack in %s is incomplete (no %s): run packs/java/assemble.sh, or copy lib, plugins, bin and describe.json together",
		dir, strings.Join(missing, ", "))
}

// Source is the pack host source the pack in dir was assembled from (assemble.sh's lib/SOURCE:
// the tree, its commit and whether it had uncommitted changes), or "" when it does not say.
func Source(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "lib", "SOURCE"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
