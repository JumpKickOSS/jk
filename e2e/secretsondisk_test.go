package e2e

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/action/httpcache/cachetest"
)

// Each secret has a word no format escapes, which nothing but the secret holds: wherever a file has the
// word, it has a part of the secret, whatever the file's format made of the rest.
const (
	dotenvWord, dotenvSecret = "zqdotenv81", `zqdotenv81&"<x>'` // a .env file's own
	envWord, envSecret       = "zqshell82", "zqshell82-of&two"  // the shell's, a name [env] requires
	proxyWord                = "zqproxy83"
)

const goSecretsTest = `package calc

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestSays(t *testing.T) {
	b, _ := os.ReadFile("../.env")
	dotenv := strings.TrimSpace(strings.TrimPrefix(string(b), "DB_PASSWORD="))
	shell := os.Getenv("E2E_AUTH_HEADER")
	fmt.Println("dotenv", dotenv, "shell", shell, "proxy", os.Getenv("HTTPS_PROXY"))
	fmt.Fprintln(os.Stderr, "stderr", dotenv, shell)
	t.Logf("logged %s %s", dotenv, shell)
	fmt.Print("halves ", shell[:5])
	fmt.Print(shell[5:], "\n")
	fmt.Println(strings.Repeat("x", 4090)+" long", shell) // go test -json gives it in two events
	t.Run("named "+shell, func(t *testing.T) {})
	if _, err := os.Stat("../red"); err == nil {
		t.Fatalf("login with %s and %s refused", dotenv, shell)
	}
}
`

const nodeSecretsTest = `const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const dotenv = fs.readFileSync(".env", "utf8").trim().slice("DB_PASSWORD=".length);
const shell = process.env.E2E_AUTH_HEADER;
test("says " + shell, () => {
  console.log("dotenv", dotenv, "shell", shell, "proxy", process.env.HTTPS_PROXY);
  console.error("stderr", dotenv, shell);
  process.stdout.write("halves " + shell.slice(0, 5));
  process.stdout.write(shell.slice(5) + "\n");
  assert.ok(!fs.existsSync("red"), "login with " + dotenv + " and " + shell + " refused");
});
`

const javaSecretsTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertFalse;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class SaysTest {
    @Test
    void says() throws Exception {
        String dotenv = Files.readString(Path.of(".env")).strip().substring("DB_PASSWORD=".length());
        String shell = System.getenv("E2E_AUTH_HEADER");
        System.out.println("dotenv " + dotenv + " shell " + shell + " proxy " + System.getenv("HTTPS_PROXY"));
        System.err.println("stderr " + dotenv + " " + shell);
        System.out.print("halves " + shell.substring(0, 5));
        System.out.println(shell.substring(5));
        assertFalse(Files.exists(Path.of("red")), "login with " + dotenv + " and " + shell + " refused");
    }
}
`

// TestSecretsReachNoDisk: tests that print and fail with what a .env file, the shell and a proxy's
// URL hold secret leave none of it in jk's home, the project or a remote cache, whichever runner reported
// them, after a pass, its replay and a failure; and what a run printed is its owner's alone to read. Not
// searched: go's own build cache, where go test keeps what a passing test printed (docs/user/workbench.md).
func TestSecretsReachNoDisk(t *testing.T) {
	parallel(t, jvmSlots)
	const declares = "\n[env]\nrequire = [\"E2E_AUTH_HEADER\"]\n"
	for _, tc := range []struct {
		name string
		make func(t *testing.T) (*env, string)
	}{
		{"go", func(t *testing.T) (*env, string) {
			e, dir := newEnv(t), fixture(t, "tiny")
			e.coldGoCache()
			write(t, filepath.Join(dir, "jk.toml"), "name = \"tiny\"\n"+declares)
			write(t, filepath.Join(dir, "calc", "says_test.go"), goSecretsTest)
			return e, dir
		}},
		{"node", func(t *testing.T) (*env, string) {
			needNode(t)
			e, dir := newEnv(t), t.TempDir()
			write(t, filepath.Join(dir, "package.json"), `{"name":"says","version":"1.0.0","private":true,"scripts":{"test":"node --test"}}`)
			write(t, filepath.Join(dir, "says.test.js"), nodeSecretsTest)
			write(t, filepath.Join(dir, "jk.toml"), "name = \"says\"\n"+declares)
			lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
			return e, dir
		}},
		{"java", func(t *testing.T) (*env, string) {
			e, dir := javaEnv(t), fixture(t, "javaapp")
			write(t, filepath.Join(dir, "jk.toml"), read(t, filepath.Join(dir, "jk.toml"))+declares)
			writeAll(t, filepath.Join(dir, "src/test/java/com/example/SaysTest.java"), javaSecretsTest)
			return e, dir
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := cachetest.New()
			defer srv.Close()
			srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
			e, dir := tc.make(t)
			e.vars = append(e.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_WRITE=1")
			write(t, filepath.Join(dir, ".env"), "DB_PASSWORD="+dotenvSecret+"\n")
			caller := []string{"E2E_AUTH_HEADER=" + envSecret, "HTTPS_PROXY=http://worker:" + proxyWord + "@127.0.0.1:9"}
			run := func(want int, args ...string) result {
				t.Helper()
				r := firstJavaBuildEnv(t, e, dir, caller, args...)
				if r.code != want {
					t.Fatalf("%v: want exit %d: %s", args, want, r)
				}
				clean(t, "what the run said", r.stdout+r.stderr)
				return r
			}
			search := func(when string) {
				t.Helper()
				kept := 0
				for _, root := range []string{e.home, e.user, dir} {
					if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
						if err != nil || !d.Type().IsRegular() || p == filepath.Join(dir, ".env") {
							return err
						}
						b, err := os.ReadFile(p)
						if err != nil {
							return err
						}
						clean(t, when+": "+p, string(b))
						if !strings.Contains(string(b), "halves ***") {
							return nil
						}
						kept++
						fi, err := d.Info()
						if err == nil && runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
							t.Errorf("%s: others may read %s, which holds what a test printed (%v)", when, p, fi.Mode())
						}
						return err
					}); err != nil {
						t.Fatal(err)
					}
				}
				if kept == 0 {
					t.Errorf("%s: no file holds what the test printed, masked", when)
				}
			}
			run(0, "-O", "jsonl", "test")
			search("after a pass")
			if r := run(0, "-O", "jsonl", "test"); !strings.Contains(r.stdout, `"cached"`) && !strings.Contains(r.stdout, "cache-hit") {
				t.Errorf("a result with its secrets masked is not replayed: %s", tail(r.stdout, 5))
			}
			write(t, filepath.Join(dir, "red"), "")
			run(4, "-O", "jsonl", "test", "--rerun")
			run(0, "details")
			e.stopDaemon() // flushes the uploads
			search("after a failure")
			for _, k := range srv.RecordKeys() {
				clean(t, "a record on the remote cache", srv.Record(k))
			}
			for _, h := range srv.BlobHashes() {
				clean(t, "a blob on the remote cache", string(srv.Blob(h)))
			}
		})
	}
}

func clean(t *testing.T, what, text string) {
	t.Helper()
	for _, w := range []string{dotenvWord, envWord, proxyWord} {
		if i := strings.Index(text, w); i >= 0 {
			t.Errorf("%s holds %s: …%q", what, w, text[max(0, i-80):min(len(text), i+40)])
		}
	}
}
