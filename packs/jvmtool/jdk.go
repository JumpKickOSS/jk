package jvmtool

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// PinnedJDK is the JDK major version a version manager's file in dir pins (.java-version,
// .sdkmanrc, .tool-versions), as a request; "" when none does.
func PinnedJDK(dir string) string {
	if b, err := os.ReadFile(filepath.Join(dir, ".java-version")); err == nil {
		if n := Major(lastField(strings.TrimSpace(string(b)))); n > 0 {
			return fmt.Sprint(n)
		}
	}
	for _, f := range []struct{ file, prefix string }{{".sdkmanrc", "java="}, {".tool-versions", "java "}} {
		b, err := os.ReadFile(filepath.Join(dir, f.file))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if v, ok := strings.CutPrefix(line, f.prefix); ok {
				if n := Major(lastField(strings.TrimSpace(v))); n > 0 {
					return fmt.Sprint(n)
				}
			}
		}
	}
	return ""
}

// lastField is a version manager's version without its vendor: "temurin-21.0.2" → "21.0.2",
// "21.0.2-tem" → "21.0.2".
func lastField(v string) string {
	v = strings.TrimSpace(v)
	for _, part := range strings.Split(v, "-") {
		if Major(part) > 0 {
			return part
		}
	}
	return v
}

var majorRe = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(?:1\.)?(\d+)`) })

// Major is the Java major version of a level ("1.8" → 8, "17" → 17, "21.0.2" → 21); 0 when it is
// not one.
func Major(v string) int {
	m := majorRe().FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// frame is a stack frame, with the class loader and module a JVM may put before the class
// ("app//com.acme.T.m(T.java:3)", "java.base/java.lang.Thread.run(Thread.java:1583)").
var frame = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`at (?:[\w.$@\-]*/)*([\w.$]+)\.[\w$<>]+\(([\w$]+\.\w+):(\d+)\)`)
})

// FrameLocation is where a failure happened in the test class: the first frame of the stack in
// that class (or a class nested in it), as a file under one of the module's test source roots
// (each relative to root) when one is there; nil when the stack names no such frame().
func FrameLocation(root string, testRoots []string, class, stack string) *protocol.Location {
	for _, f := range frame().FindAllStringSubmatch(stack, -1) {
		owner, file, line := f[1], f[2], f[3]
		outer, _, _ := strings.Cut(owner, "$")
		if outer != class {
			continue
		}
		n, _ := strconv.Atoi(line)
		pkg := ""
		if i := strings.LastIndex(outer, "."); i >= 0 {
			pkg = outer[:i]
		}
		for _, tr := range testRoots {
			p := filepath.Join(root, filepath.FromSlash(tr), filepath.FromSlash(strings.ReplaceAll(pkg, ".", "/")), file)
			if osfile.IsFile(p) {
				return &protocol.Location{File: p, Line: n}
			}
		}
		return nil
	}
	return nil
}
