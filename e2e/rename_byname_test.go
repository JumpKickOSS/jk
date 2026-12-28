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
// template's action reading the renamed method may read any type's, so the rename lists it, runs the
// package's test, which fails without it, and edits it when asked (also); the declaration's doc
// comment opening with the old name follows it; another type's method of the same name stays. The
// task's hidden tests then pass.
func TestGoRenameListsTheTemplateItsTestNeeds(t *testing.T) {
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
		"Matched by name only, not edited (1):", "  c1 ambiguous template report/templates/statement.tmpl:3",
		"Checked by JumpKick:", "The tests ran, as uses matched by name only remain", "failed (the rename is kept", "Not done: ") {
		t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
	}
	r = e.jk(dir, "code", "rename", "Statement.Total", "Balance", "--also", "c1")
	if r.code != 0 || !containsInOrder(r.stdout, "Applied c1 of the rename of Statement.Total to Balance", " passed") {
		t.Fatalf("also=c1: %s\n%s", r, e.jkdLogTail())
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
// a value named for its type (${account.owner}), which no compiler reads, is listed and edited when
// asked; its message key (#{owner.label}) and the SQL column stay. A method's rename lists the comments naming it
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
		"Left as they are: owner in Statement.line(Account,Ledger) (named like it, outside Account).",
		"Matched by name only, not edited (1):", `  c1 inferred template src/main/resources/templates/statement.html:1  <p th:text="${account.owner}">owner</p>`,
		"Checked by JumpKick:", "Not done: ") || strings.Contains(r.stdout, "Nothing is left") {
		t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
	}
	r2 := e.jk(dir, "code", "rename", "Account.owner", "holder", "--also", "c1")
	if r2.code != 0 || !strings.Contains(r2.stdout, "Applied c1 of the rename of Account.owner to holder") {
		t.Fatalf("also=c1: %s\n%s", r2, e.jkdLogTail())
	}
	if !containsInOrder(r.stdout,
		// What a grep for owner, either case, finds after it is in the answer, each with why it
		// stayed (the task keeps the column; agents grepped for it, r82).
		"Still spelled owner (6 places, first letter in either case), none a use of Account.owner: "+
			"src/main/java/com/acme/ledger/Statement.java:7,8 (another declaration, a local of Statement.line(Account,Ledger)); "+
			"src/main/resources/db/schema.sql:2 (anchor column:accounts.owner); "+
			"src/main/resources/templates/statement.html:2 (text, not proven a use of it).") {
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

	// The mentions in prose are one line of information, not work left; the record (-O jsonl)
	// carries each of them whole, with the line it read.
	_, recs := jsonlRecords(t, e, dir, 0, "code", "rename", "Ledger.post", "record")
	rec := oneRecord(t, recs, "code-rename")
	text, _ := rec["text"].(string)
	t.Logf("rename Ledger.post (%d bytes):\n%s", len(text), text)
	if !containsInOrder(text, "Renamed Ledger.post to record:",
		"Left as written: 2 mentions in comments or docs (c1-c2: src/main/java/com/acme/ledger/Journal.java:11, src/main/java/com/acme/ledger/Payroll.java:15); --also comments renames them.",
		"Checked by JumpKick:", "Nothing is left in code: the compiler finds no use of the old name") || strings.Contains(text, "Not done") {
		t.Fatalf("rename: %s\n%s", text, e.jkdLogTail())
	}
	cands, _ := rec["candidates"].([]any)
	var got []string
	for _, c := range cands {
		m, _ := c.(map[string]any)
		got = append(got, fmt.Sprintf("%v %v %v:%v %v", m["id"], m["where"], m["path"], m["line"], strings.TrimSpace(fmt.Sprint(m["text"])) != ""))
	}
	if want := []string{"c1 comment src/main/java/com/acme/ledger/Journal.java:11 true", "c2 comment src/main/java/com/acme/ledger/Payroll.java:15 true"}; !slices.Equal(got, want) {
		t.Errorf("the record's candidates %v, want %v", got, want)
	}
	// Asked again, the person reads the same line.
	if r = e.jk(dir, "code", "rename", "Ledger.post", "record"); r.code != 0 || !containsInOrder(r.stdout, "Already renamed Ledger.post to record",
		"It left nothing to apply.", "Left as written: 2 mentions in comments or docs (c1-c2:") {
		t.Errorf("asked again: %s", r)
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

// shopGo is the agent bench's rename shape at one file, in small: Inventory.Reserve, whose test's
// failure message spells it, beside another type's Reserve in the same file.
var shopGo = map[string]string{
	"go.mod": "module example.com/shop\n\ngo 1.22\n",
	"shop.go": `package shop

import "fmt"

// Inventory holds stock.
type Inventory struct{ n int }

// Reserve takes n from stock.
func (i *Inventory) Reserve(n int) error {
	if n > i.n {
		return fmt.Errorf("only %d left", i.n)
	}
	i.n -= n
	return nil
}

// Warehouse holds an inventory.
type Warehouse struct{ inv Inventory }

// Reserve reserves in the warehouse's inventory.
func (w *Warehouse) Reserve(n int) error { return w.inv.Reserve(n) }
`,
	"shop_test.go": `package shop

import (
	"strings"
	"testing"
)

func TestReserve(t *testing.T) {
	inv := &Inventory{n: 1}
	if err := inv.Reserve(2); err == nil || !strings.Contains(err.Error(), "only 1 left") {
		t.Fatalf("Reserve(%d) = %v, want an error saying %q", 2, err, "only 1 left")
	}
}
`,
}

// A Go rename lists the old name written in a test's failure message as a string candidate, edits
// neither it nor the other type's Reserve, and says what is left; also applies it, proven by the
// build and the tests. A rename with no candidate of any kind says so in words that close the
// question.
func TestGoRenameListsAString(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "shop")
	for p, body := range shopGo {
		writeFile(t, filepath.Join(dir, p), body)
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r := e.jk(dir, "code", "rename", "Inventory.Reserve", "Hold")
	t.Logf("rename (%d bytes):\n%s", len(r.stdout), r.stdout)
	if r.code != 0 || !containsInOrder(r.stdout, "Renamed Inventory.Reserve to Hold: 4 edits in 2 files",
		"In strings, not edited (1):", `  c1 string shop_test.go:11  t.Fatalf("Reserve(%d) = %v`,
		// The build verb compiles without go vet, which the Go pack's check runs: the proof says so.
		"Checked by JumpKick: build #", " passed; check steps not run: vet; the compiler finds", "Tests not run: a rename needs only the proof above",
		"Not done: the strings listed above still spell the old name; apply them with --also strings (or ids). Not searched: names built at run time, files jk does not read.") {
		t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
	}
	if b := read(t, filepath.Join(dir, "shop.go")); !strings.Contains(b, "func (w *Warehouse) Reserve(n int) error { return w.inv.Hold(n) }") {
		t.Errorf("shop.go:\n%s", b)
	}
	if b := read(t, filepath.Join(dir, "shop_test.go")); !strings.Contains(b, `t.Fatalf("Reserve(%d)`) {
		t.Errorf("the string was edited unasked:\n%s", b)
	}
	r = e.jk(dir, "code", "rename", "Inventory.Reserve", "Hold", "--also", "c1")
	if r.code != 0 || !containsInOrder(r.stdout, "Applied c1 of the rename of Inventory.Reserve to Hold; build #", " passed; check steps not run: vet.",
		"The tests ran, as strings were edited, which the compile does not prove. Tests of ", ": 1 passed in ", " s (build #") {
		t.Fatalf("also=c1: %s\n%s", r, e.jkdLogTail())
	}
	if b := read(t, filepath.Join(dir, "shop_test.go")); !strings.Contains(b, `t.Fatalf("Hold(%d) = %v`) {
		t.Errorf("shop_test.go after also=c1:\n%s", b)
	}

	r = e.jk(dir, "code", "rename", "Warehouse", "Depot")
	t.Logf("rename with nothing left (%d bytes):\n%s", len(r.stdout), r.stdout)
	// What still spells the old name, either case, is said with why: the comment's word for the
	// type ("the warehouse's inventory") is text, not a use of it.
	if r.code != 0 || !containsInOrder(r.stdout, "\nNothing is left: the compiler finds no use of the old name, and no string or comment writes it as one. ",
		"Still spelled Warehouse (1 place, first letter in either case), none a use of Warehouse: shop.go:", " (text, not proven a use of it).",
		" Not searched: names built at run time, files jk does not read.") {
		t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
	}
}

// A Java rename lists the old name written qualified in a test's assertion message as a string
// candidate; also=strings applies it, proven by the build and the tests, which pass.
func TestJavaRenameListsAString(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	test := filepath.Join(dir, "src", "test", "java", "com", "example", "GreeterTest.java")
	write(t, test, strings.Replace(read(t, test), `assertEquals("Hello, World!", new Greeter().greet("world"));`,
		`assertEquals("Hello, World!", new Greeter().greet("world"), "Greeter.greet(\"world\")");`, 1))
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r := e.jk(dir, "code", "rename", "Greeter.greet", "welcome")
	t.Logf("rename (%d bytes):\n%s", len(r.stdout), r.stdout)
	if r.code != 0 || !containsInOrder(r.stdout, "Renamed Greeter.greet to welcome:",
		"In strings, not edited (1):", "  c1 string src/test/java/com/example/GreeterTest.java:11",
		"Checked by JumpKick:", "Not done: the strings listed above still spell the old name; apply them with --also strings (or ids).") ||
		strings.Contains(r.stdout, "check steps not run") { // the Java pack declares no check its check verb always plans
		t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
	}
	r = e.jk(dir, "code", "rename", "Greeter.greet", "welcome", "--also", "strings")
	if r.code != 0 || !containsInOrder(r.stdout, "Applied c1 of the rename of Greeter.greet to welcome; build #", " passed.",
		"The tests ran, as strings were edited, which the compile does not prove. Tests of ", " passed in ", " s (build #") {
		t.Fatalf("also=strings: %s\n%s", r, e.jkdLogTail())
	}
	if b := read(t, test); !strings.Contains(b, `"Greeter.welcome(\"world\")"`) || strings.Contains(b, "greet(") {
		t.Errorf("GreeterTest.java after also=strings:\n%s", b)
	}
}

// proseKeyReadme is a README naming owner.member at line 6 and holding a configuration key with
// member as one dotted segment at line 10: the shape of the agent bench's ladder renames
// (Inventory.reserve beside inventory.reserve.max).
func proseKeyReadme(owner, member string) string {
	return "# shop\n\nA small fixture.\n\nEvery flow calls it first:\n`" + owner + "." + member + "` records it.\n\nSettings:\n\n`" +
		strings.ToLower(owner[:1]) + owner[1:] + "." + member + ".max` caps one line.\n"
}

// checkProseKey holds the README after a rename with also=comments: line 6 renamed, line 10 (the
// key) as written.
func checkProseKey(t *testing.T, readme, owner, member, to string) {
	t.Helper()
	lines := strings.Split(readme, "\n")
	key := strings.ToLower(owner[:1]) + owner[1:] + "." + member + ".max"
	if len(lines) < 10 || !strings.Contains(lines[5], owner+"."+to) || !strings.Contains(lines[9], key) {
		t.Errorf("README.md after also=comments (line 6 renamed, line 10's key %s as written):\n%s", key, readme)
	}
}

// A mention in prose names the member: README.md's Ledger.post is one, the configuration key
// ledger.post.max beside it is not, so it is neither counted as left as written, nor a candidate in
// the -O jsonl record, nor edited by also=comments.
func TestJavaRenameLeavesAConfigurationKey(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javatemplate")
	write(t, filepath.Join(dir, "README.md"), proseKeyReadme("Ledger", "post")+
		"\nThe ledger is src/main/java/com/acme/ledger/Ledger.java.\nAn old copy was src/main/java/com/acme/old/Ledger.java.\n")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	_, recs := jsonlRecords(t, e, dir, 0, "code", "rename", "Ledger.post", "record")
	rec := oneRecord(t, recs, "code-rename")
	text, _ := rec["text"].(string)
	t.Logf("rename Ledger.post (%d bytes):\n%s", len(text), text)
	if !strings.Contains(text, "Left as written: 3 mentions in comments or docs (c1-c3: README.md:6, src/main/java/com/acme/ledger/Journal.java:11, src/main/java/com/acme/ledger/Payroll.java:15); --also comments renames them.") {
		t.Fatalf("rename: %s\n%s", text, e.jkdLogTail())
	}
	var got []string
	for _, c := range rec["candidates"].([]any) {
		m, _ := c.(map[string]any)
		got = append(got, fmt.Sprintf("%v %v %v:%v", m["id"], m["where"], m["path"], m["line"]))
	}
	if want := []string{"c1 comment README.md:6", "c2 comment src/main/java/com/acme/ledger/Journal.java:11", "c3 comment src/main/java/com/acme/ledger/Payroll.java:15"}; !slices.Equal(got, want) {
		t.Errorf("the record's candidates %v, want %v", got, want)
	}
	if r := e.jk(dir, "code", "rename", "Ledger.post", "record", "--also", "comments"); r.code != 0 || !strings.Contains(r.stdout, "Applied c1,c2,c3") {
		t.Fatalf("also=comments: %s", r)
	}
	checkProseKey(t, read(t, filepath.Join(dir, "README.md")), "Ledger", "post", "record")

	// The type's rename moves its file: the README's path to that file is a mention, rewritten to
	// the new path; the path to another file named Ledger.java is none.
	_, recs = jsonlRecords(t, e, dir, 0, "code", "rename", "Ledger", "Book")
	rec = oneRecord(t, recs, "code-rename")
	text, _ = rec["text"].(string)
	t.Logf("rename Ledger (%d bytes):\n%s", len(text), text)
	if !strings.Contains(text, "Moved src/main/java/com/acme/ledger/Ledger.java to src/main/java/com/acme/ledger/Book.java.") {
		t.Fatalf("rename Ledger: %s\n%s", text, e.jkdLogTail())
	}
	got = nil
	for _, c := range rec["candidates"].([]any) {
		m, _ := c.(map[string]any)
		if m["path"] == "README.md" {
			got = append(got, fmt.Sprintf("%v:%v:%v", m["where"], m["line"], m["col"]))
		}
	}
	if want := []string{"comment:6:2", "comment:12:45"}; !slices.Equal(got, want) {
		t.Errorf("README.md's candidates %v, want %v", got, want)
	}
	if r := e.jk(dir, "code", "rename", "Ledger", "Book", "--also", "comments"); r.code != 0 || !strings.Contains(r.stdout, "Applied c") {
		t.Fatalf("also=comments: %s\n%s", r, e.jkdLogTail())
	}
	b := read(t, filepath.Join(dir, "README.md"))
	if !strings.Contains(b, "The ledger is src/main/java/com/acme/ledger/Book.java.") || !strings.Contains(b, "src/main/java/com/acme/old/Ledger.java") ||
		!strings.Contains(b, "`Book.record`") || !strings.Contains(b, "`ledger.post.max`") {
		t.Errorf("README.md after the type's rename with also=comments:\n%s", b)
	}
}
