package e2e

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The uses no compiler checks, on the agent bench's trap renames (e2e/agentbench/tasks.toml): a Go
// template's action reading the renamed method is a candidate the edited package's test needs, so
// the rename takes it in one call; the declaration's doc comment opening with the old name follows
// it; another type's method of the same name stays. The task's hidden tests then pass.
func TestGoRenameTakesTheTemplateItsTestNeeds(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "goledger")
	copyTree(t, filepath.Join("agentbench", "fixtures", "goledger"), dir)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r := e.jk(dir, "code", "rename", "Statement.Total", "Balance")
	t.Logf("rename (%d bytes):\n%s", len(r.stdout), r.stdout)
	if r.code != 0 || !containsInOrder(r.stdout,
		"Renamed Statement.Total to Balance:", "1 doc comment opening with the name",
		"Edited by name only (1), as without them the tests of", "report/templates/statement.tmpl:3",
		"Checked by JumpKick:", "passed") || strings.Contains(r.stdout, "Not done") {
		t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
	}
	for p, want := range map[string][]string{
		"report/templates/statement.tmpl": {"Closing balance: {{.Balance}}"},
		"report/statement.go":             {"// Balance is the statement's closing balance.", "func (s Statement) Balance() int64"},
		"billing/billing.go":              {"// Total sums the invoice lines.", "func (i Invoice) Total() int64", "inv.Total()"},
	} {
		b := read(t, filepath.Join(dir, filepath.FromSlash(p)))
		for _, w := range want {
			if !strings.Contains(b, w) {
				t.Errorf("%s does not hold %q:\n%s", p, w, b)
			}
		}
	}
	copyTree(t, filepath.Join("agentbench", "tasks", "go1-rename-total", "all"), dir)
	if r := e.jk(dir, "test"); r.code != 0 {
		t.Fatalf("the task's hidden tests: %s", r)
	}
}

// A field renamed with its accessors on the smoke fixture: the Thymeleaf template reading it off
// a value named for its type (${account.owner}) is edited in the same call, by name; its message
// key (#{owner.label}) and the SQL column stay. A method's rename lists the comments naming it
// (Ledger.post, ledger.post) apart, edits none of them, and leaves the same-named Journal.post; a
// second call with also=comments applies them.
func TestJavaRenameFollowsItsTemplateAndListsComments(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javatemplate")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	src := func(p string) string { return filepath.Join(dir, "src", "main", filepath.FromSlash(p)) }

	r := e.jk(dir, "code", "rename", "Account.owner", "holder")
	t.Logf("rename Account.owner (%d bytes):\n%s", len(r.stdout), r.stdout)
	if r.code != 0 || !containsInOrder(r.stdout, "Renamed Account.owner to holder:", "getHolder (accessor)",
		"Edited by name only (1), each in a template read off a value named for its type:", "templates/statement.html:1",
		"Checked by JumpKick:") || strings.Contains(r.stdout, "Not done") {
		t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
	}
	if b := read(t, src("resources/templates/statement.html")); !strings.Contains(b, "${account.holder}") || !strings.Contains(b, "#{owner.label}") {
		t.Errorf("statement.html:\n%s", b)
	}
	if b := read(t, src("resources/db/schema.sql")); !strings.Contains(b, "owner VARCHAR") {
		t.Errorf("schema.sql:\n%s", b)
	}
	// The constructor's and the setter's parameters assigned to the field went with it, said in
	// the answer: a grep for owner finds nothing left in Account (bench series t6: every agent
	// renamed them by hand).
	if !strings.Contains(r.stdout, "holder (parameters of Account(String,long) and Account.setOwner(String), assigned to it)") {
		t.Errorf("the answer does not name the parameters taken:\n%s", r.stdout)
	}
	if b := read(t, src("java/com/acme/ledger/Account.java")); strings.Contains(strings.ToLower(b), "owner") || !strings.Contains(b, "this.holder = holder;") {
		t.Errorf("Account.java after the rename:\n%s", b)
	}
	// What a grep for owner still finds is what the task keeps: the column, the message key, the
	// template's placeholder text, and Statement's own local read from the getter.
	var left []string
	if err := filepath.WalkDir(filepath.Join(dir, "src"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		for i, l := range strings.Split(read(t, p), "\n") {
			if strings.Contains(strings.ToLower(l), "owner") {
				rel, _ := filepath.Rel(dir, p)
				left = append(left, fmt.Sprintf("%s:%d", filepath.ToSlash(rel), i+1))
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"src/main/java/com/acme/ledger/Statement.java:7", "src/main/java/com/acme/ledger/Statement.java:8",
		"src/main/resources/db/schema.sql:2", "src/main/resources/templates/statement.html:1", "src/main/resources/templates/statement.html:2"}; !slices.Equal(left, want) {
		t.Errorf("a grep for owner after the rename finds %v, want %v", left, want)
	}
	write(t, src("java/com/acme/ledger/SmokeFieldCheck.java"),
		"package com.acme.ledger;\n\nfinal class SmokeFieldCheck {\n    static String check(Account a) {\n        a.setHolder(\"x\");\n        return a.getHolder();\n    }\n}\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build after the field rename: %s", r)
	}

	r = e.jk(dir, "code", "rename", "Ledger.post", "record")
	t.Logf("rename Ledger.post (%d bytes):\n%s", len(r.stdout), r.stdout)
	if r.code != 0 || !containsInOrder(r.stdout, "Renamed Ledger.post to record:", "In comments, not edited (2):",
		"comment src/main/java/com/acme/ledger/Journal.java:11", "comment src/main/java/com/acme/ledger/Payroll.java:15",
		"Checked by JumpKick:", "Not done: the comments listed above") {
		t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
	}
	if b := read(t, src("java/com/acme/ledger/Journal.java")); !strings.Contains(b, "public void post(String line)") || !strings.Contains(b, "{@code Ledger.post}") {
		t.Errorf("Journal.java:\n%s", b)
	}
	r = e.jk(dir, "code", "rename", "Ledger.post", "record", "--also", "comments")
	if r.code != 0 || !strings.Contains(r.stdout, "Applied c1,c2") {
		t.Fatalf("also=comments: %s", r)
	}
	for p, want := range map[string]string{"Journal.java": "{@code Ledger.record}", "Payroll.java": "does not call ledger.record"} {
		if b := read(t, src("java/com/acme/ledger/"+p)); !strings.Contains(b, want) {
			t.Errorf("%s does not hold %q:\n%s", p, want, b)
		}
	}
	// The smoke-rename task's hidden check: record exists, Journal.post stays.
	write(t, src("java/com/acme/ledger/SmokeCheck.java"),
		"package com.acme.ledger;\n\nfinal class SmokeCheck {\n    static void check() {\n        new Ledger().record(new Entry(\"x\", 1));\n        new Journal().post(\"x\");\n    }\n}\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build with the hidden checks: %s", r)
	}
}
