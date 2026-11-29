package main

import (
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// Entering a project sets its variables and puts its directories on PATH, remembering what was
// there; leaving puts every variable back and takes the directories off.
func TestHookLinesRoundTrip(t *testing.T) {
	syn, _ := syntaxFor("bash")
	env := map[string]string{"PATH": "/usr/bin:/bin", "JAVA_HOME": "/old/jdk"}
	get := func(k string) string { return env[k] }
	apply := func(lines []string) {
		for _, l := range lines {
			switch {
			case strings.HasPrefix(l, "export "):
				k, v, _ := strings.Cut(strings.TrimPrefix(l, "export "), "=")
				env[k] = strings.Trim(v, "'")
			case strings.HasPrefix(l, "unset "):
				delete(env, strings.TrimPrefix(l, "unset "))
			}
		}
	}
	want := &protocol.ToolchainEnv{Path: []string{"/jdk25/bin"}, Set: map[string]string{"JAVA_HOME": "/jdk25"}, Unset: []string{"JDK_JAVA_OPTIONS"}}
	env["JDK_JAVA_OPTIONS"] = "-Xmx1g"
	apply(hookLines(syn, decodeDiff(get(diffVar)), want, "k1", get))
	if env["JAVA_HOME"] != "/jdk25" || env["PATH"] != "/jdk25/bin:/usr/bin:/bin" || env["JDK_JAVA_OPTIONS"] != "" || env[diffVar] == "" {
		t.Fatalf("entered: %v", env)
	}
	// Another project with a different JDK, then out of every project.
	other := &protocol.ToolchainEnv{Path: []string{"/jdk21/bin"}, Set: map[string]string{"JAVA_HOME": "/jdk21"}}
	apply(hookLines(syn, decodeDiff(get(diffVar)), other, "k2", get))
	if env["JAVA_HOME"] != "/jdk21" || env["PATH"] != "/jdk21/bin:/usr/bin:/bin" || env["JDK_JAVA_OPTIONS"] != "-Xmx1g" {
		t.Fatalf("moved: %v", env)
	}
	apply(hookLines(syn, decodeDiff(get(diffVar)), nil, "", get))
	if env["JAVA_HOME"] != "/old/jdk" || env["PATH"] != "/usr/bin:/bin" || env[diffVar] != "" || env["JDK_JAVA_OPTIONS"] != "-Xmx1g" {
		t.Fatalf("left: %v", env)
	}
}
