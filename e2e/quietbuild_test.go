package e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// TestJavaQuietPassingBuild is the three audiences' contract on a passing Java build that has
// plenty to say (AGENTS.md, "Output: three audiences"; epic JK-31JT1): an [java.image] table
// (jk image's artifact, nothing a build lacks), the tests' JDK chosen (an info diagnostic), the
// lock written on the way (an operational note) and a registry that answers HTTP 429 before it
// serves (a network note). A person sees the settled Build line and nothing else, on a terminal
// (ANSI) and in a log (plain); jk-results.md and -O jsonl carry each of the facts, named.
//
// Hermetic: the registry is a loopback server standing in for Central, Google's Maven and jk's
// shelf, serving one made-up artifact per run and, for everything else, the seeded Maven
// repository. The first request for each run's artifact is answered 429 with a Retry-After of a
// second, which jkd waits out (a longer pause would cool the host down, and with no other
// repository to ask the resolve would fail: failover_test.go). Each mode's
// build adds that dependency without a lock, so each run resolves through the refusal.
func TestJavaQuietPassingBuild(t *testing.T) {
	e := javaEnv(t)
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
	m2 := ""
	for _, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "JK_M2_LOCAL="); ok {
			m2 = v
		}
	}
	if m2 == "" {
		t.Skip("no seeded Maven repository (packs/java/test-seed.sh)")
	}
	central := newEarlyMirror(t)
	inner := central.srv.Config.Handler
	central.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		central.mu.Lock()
		_, own := central.files[q.URL.Path]
		central.mu.Unlock()
		if rel, ok := strings.CutPrefix(q.URL.Path, "/maven2/"); ok && !own {
			if p := filepath.Join(m2, filepath.FromSlash(rel)); !strings.Contains(rel, "..") && fileExists(p) {
				http.ServeFile(w, q, p)
				return
			}
		}
		inner.ServeHTTP(w, q)
	})
	var refused atomic.Int64
	limited := map[string]bool{}
	served := central.srv.Config.Handler
	central.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if strings.Contains(q.URL.Path, "/com/fake/extra") && strings.HasSuffix(q.URL.Path, ".pom") {
			central.mu.Lock()
			first := !limited[q.URL.Path]
			limited[q.URL.Path] = true
			central.mu.Unlock()
			if first {
				refused.Add(1)
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
		}
		served.ServeHTTP(w, q)
	})
	registryHost := strings.TrimPrefix(central.srv.URL, "http://")
	e.vars = append(e.vars, "JK_PACK_JDK_FEED="+central.srv.URL+"/jdks.json")
	writeAll(t, filepath.Join(e.home, "config.toml"),
		"[repositories.fake-central]\nurl = \""+central.srv.URL+"/maven2/\"\nmirror-of = [\"central\", \"google\", \"jumpkick\"]\nallow-insecure = true\n")

	dir := fixture(t, "javaapp")
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	if !strings.Contains(manifest, "[java.dependencies]\n") {
		t.Fatalf("the fixture's manifest changed:\n%s", manifest)
	}
	results := e.out(dir, "jk-results.md")

	for _, mode := range []outMode{modeANSI, modePlain, modeJSONL} {
		t.Run(mode.name, func(t *testing.T) {
			artifact := "extra" + strings.ReplaceAll(mode.name, " ", "")
			central.publish(t, "com.fake", artifact, "com/fake/"+strings.ToUpper(artifact[:1])+artifact[1:])
			write(t, filepath.Join(dir, "jk.toml"), strings.Replace(manifest, "[java.dependencies]\n",
				"[java.dependencies]\n"+artifact+" = \"com.fake:"+artifact+":1.0\"\n", 1)+
				"\n[java.image]\nbase = \"eclipse-temurin:25-jre\"\n")
			_ = os.Remove(filepath.Join(dir, "jk-lock.toml"))
			_ = os.Remove(results)
			before := refused.Load()
			r := e.run(dir, mode.extra, filepath.Join(bin, exe("jk")), append([]string{"build"}, mode.args...)...)
			if r.code != 0 {
				t.Fatalf("jk build: %s", r)
			}
			if refused.Load() == before {
				t.Fatalf("no request was refused: the run proves nothing about a 429\n%s", r)
			}
			if !fileExists(filepath.Join(dir, "jk-lock.toml")) {
				t.Fatalf("the build wrote no jk-lock.toml\n%s", r)
			}

			// The agent channels: each fact by name.
			md := read(t, results)
			facts := []struct{ name, results string }{
				{"the tests' JDK (java:test-jdk)", "tests run on "},
				{"the lock written", "wrote jk-lock.toml"},
				{"the registry's 429", registryHost + " is rate-limiting this network (HTTP 429"},
			}
			for _, f := range facts {
				if !strings.Contains(md, f.results) {
					t.Errorf("jk-results.md lacks %s (%q):\n%s", f.name, f.results, md)
				}
			}
			if mode.name == modeJSONL.name {
				var testJDK, lock, network bool
				for _, ev := range events(t, r.stdout) {
					switch ev["type"] {
					case "diagnostic":
						d, _ := ev["diagnostic"].(map[string]any)
						testJDK = testJDK || (d["code"] == "java:test-jdk" && d["severity"] == "info" && strings.HasPrefix(fmt.Sprint(d["message"]), "tests run on "))
					case "note":
						text := fmt.Sprint(ev["text"])
						lock = lock || (text == "wrote jk-lock.toml" && ev["kind"] == nil)
						network = network || (ev["kind"] == "network" && strings.Contains(text, registryHost+" is rate-limiting this network (HTTP 429"))
					}
				}
				for name, ok := range map[string]bool{"the tests' JDK (a java:test-jdk info diagnostic)": testJDK,
					"the lock written (an operational note)": lock, "the registry's 429 (a network note)": network} {
					if !ok {
						t.Errorf("-O jsonl lacks %s:\n%s", name, r.stdout)
					}
				}
				if strings.TrimSpace(r.stderr) != "" {
					t.Errorf("-O jsonl wrote to stderr: %q", r.stderr)
				}
			} else {
				// A person: the settled Build line, inside the blank-line envelope, and nothing
				// else on either stream.
				var lines []string
				for _, l := range strings.Split(r.stdout+r.stderr, "\n") {
					if strings.TrimSpace(l) != "" {
						lines = append(lines, l)
					}
				}
				if len(lines) != 1 || !strings.Contains(lines[0], "Build successful") {
					t.Errorf("a person sees %d lines, want the settled Build line alone:\n%s", len(lines), strings.Join(lines, "\n"))
				}
				if (mode.name == modeANSI.name) != strings.Contains(r.stdout, "\x1b[") {
					t.Errorf("%s mode with escapes %v:\n%q", mode.name, strings.Contains(r.stdout, "\x1b["), r.stdout)
				}
			}
			// [java.image] is jk image's: no channel says the build lacks it.
			for _, s := range []string{md, r.stdout, r.stderr} {
				if strings.Contains(s, "without image") || strings.Contains(s, "[java.image]") {
					t.Errorf("a channel speaks of the image the build was not asked for:\n%s", s)
				}
			}
		})
	}
}

// TestJavaPickedUpOptionsAreOperational: the line a JVM prints for the options variable it finds
// ("Picked up JAVA_TOOL_OPTIONS: …") is a step's own output. A person running a passing test does
// not see it, on a terminal or in a log; -O jsonl and the details transcript have it.
func TestJavaPickedUpOptionsAreOperational(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	const line = "Picked up JAVA_TOOL_OPTIONS: "
	if r := firstJavaBuild(t, e, dir, "test"); r.code != 0 || strings.Contains(r.stdout+r.stderr, line) {
		t.Fatalf("jk test: a person sees the line, or it failed: %s", r)
	}
	for _, mode := range []outMode{modeANSI, modePlain, modeJSONL} {
		r := e.run(dir, mode.extra, filepath.Join(bin, exe("jk")), append([]string{"test", "--rerun"}, mode.args...)...)
		if r.code != 0 {
			t.Fatalf("%s: jk test: %s", mode.name, r)
		}
		if got := strings.Contains(r.stdout+r.stderr, line); got != (mode.name == modeJSONL.name) {
			t.Errorf("%s: the line shown is %v:\n%s", mode.name, got, r)
		}
		d := e.jk(dir, "-O", "jsonl", "details", "-t", "output", "-n", "1000")
		if !strings.Contains(d.stdout, line) {
			t.Errorf("%s: the details transcript lacks the line:\n%s", mode.name, d)
		}
	}
}
