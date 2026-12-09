package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// declaredSecretIsMasked: a value the workspace declares secret (a .env name, here shadowed by the shell, as in CI) is
// masked in everything a run leaves: the client's stream, the details transcript, the record and
// the results file.
func declaredSecretIsMasked(t *testing.T, e *env) {
	const secret = "s3cr3tvalue123"
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, ".env"), "FOO_TOKEN=placeholder-value\n")
	write(t, filepath.Join(dir, "calc", "token_test.go"), `package calc

import (
	"fmt"
	"os"
	"testing"
)

func TestToken(t *testing.T) {
	fmt.Println("FOO_TOKEN=" + os.Getenv("FOO_TOKEN"))
	t.Fatalf("login with %s refused", os.Getenv("FOO_TOKEN"))
}
`)
	r := e.run(dir, []string{"FOO_TOKEN=" + secret}, filepath.Join(bin, exe("jk")), "-O", "jsonl", "test")
	if r.code != 4 {
		t.Fatalf("jk test: want exit 4: %s", r)
	}
	if strings.Contains(r.stdout, secret) || strings.Contains(r.stderr, secret) {
		t.Errorf("the client's stream holds the secret: %s", r)
	}
	if !strings.Contains(r.stdout, "login with *** refused") {
		t.Errorf("the failure did not reach the client masked: %s", r)
	}
	var details string
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "job-started" {
			details, _ = ev["detailsPath"].(string)
		}
	}
	if details == "" {
		t.Fatalf("no details path: %s", r)
	}
	files := []string{details, filepath.Join(filepath.Dir(details), "record.json"), e.out(dir, "jk-results.md")}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), secret) {
			t.Errorf("%s holds the secret:\n%s", f, b)
		}
		if f != files[1] && !strings.Contains(string(b), "***") {
			t.Errorf("%s shows no mask:\n%s", f, b)
		}
	}
}
