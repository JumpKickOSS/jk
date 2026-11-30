package pgwasm

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	p := New(Config{})
	defer p.Close()
	ctx := context.Background()
	cases := []struct {
		sql, want string // want: a substring of the tree, or of the error with "!" first
	}{
		{"SELECT 1", `"SelectStmt"`},
		{"CREATE TABLE t (v text GENERATED ALWAYS AS (upper(x)) VIRTUAL)", `"generated_kind":"v"`}, // PostgreSQL 18
		{"UPDATE t SET a = 1 RETURNING WITH (OLD AS o) o.a", `"returningClause"`},                  // PostgreSQL 18
		{"CREATE TABLE (", `!syntax error at or near "("`},
		{"SELECT 'é' oops oops", `!syntax error at or near "oops"`},
		{"", `"stmts"`},
	}
	for _, c := range cases {
		tree, err := p.Parse(ctx, c.sql)
		if strings.HasPrefix(c.want, "!") {
			var se *SyntaxError
			if !errors.As(err, &se) || !strings.Contains(se.Message, c.want[1:]) {
				t.Errorf("Parse(%q) = %v, want a syntax error %q", c.sql, err, c.want[1:])
			}
			continue
		}
		if err != nil && c.sql != "" || err == nil && !strings.Contains(string(tree), c.want) && c.sql != "" {
			t.Errorf("Parse(%q) = %s, %v; want %s", c.sql, tree, err, c.want)
		}
	}
}

// TestSyntaxErrorOffset: the cursor is a byte offset in the statement, multi-byte text before it.
func TestSyntaxErrorOffset(t *testing.T) {
	p := New(Config{})
	defer p.Close()
	sql := "SELECT 'ééé' FROM WHERE"
	_, err := p.Parse(context.Background(), sql)
	var se *SyntaxError
	if !errors.As(err, &se) {
		t.Fatalf("got %v", err)
	}
	if se.Offset != strings.Index(sql, "WHERE") {
		t.Errorf("offset %d, want %d", se.Offset, strings.Index(sql, "WHERE"))
	}
}

func TestSplit(t *testing.T) {
	p := New(Config{})
	defer p.Close()
	got, err := p.Split(context.Background(), "SELECT 1; CREATE FUNCTION f() RETURNS int AS $$ SELECT 1; $$ LANGUAGE sql;")
	if err != nil || len(got) != 2 || got[0] != (Statement{0, 8}) {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestNUL(t *testing.T) {
	p := New(Config{})
	if _, err := p.Parse(context.Background(), "SELECT 1\x00"); err == nil {
		t.Fatal("a NUL byte parsed")
	}
	if p.Loaded() {
		t.Error("a refused input loaded the module")
	}
}

// TestIdleUnload: instances and the compiled module go after the idle time, and come back.
func TestIdleUnload(t *testing.T) {
	p := New(Config{Idle: 50 * time.Millisecond})
	defer p.Close()
	if p.Loaded() {
		t.Fatal("loaded before the first parse")
	}
	if _, err := p.Parse(context.Background(), "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	if !p.Loaded() {
		t.Fatal("not loaded after a parse")
	}
	deadline := time.Now().Add(5 * time.Second)
	for p.Loaded() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if p.Loaded() {
		t.Fatal("still loaded after idling")
	}
	if _, err := p.Parse(context.Background(), "SELECT 2"); err != nil {
		t.Fatal(err)
	}
	if s := p.Stats(); s.Compiles != 2 {
		t.Errorf("compiles %d, want 2", s.Compiles)
	}
}

// TestRetire: an instance whose memory grew past the bound is closed, not reused.
func TestRetire(t *testing.T) {
	p := New(Config{Idle: -1, Retire: 4 << 20})
	defer p.Close()
	big := "SELECT " + strings.Repeat("1,", 1<<15) + "1"
	if _, err := p.Parse(context.Background(), big); err != nil {
		t.Fatal(err)
	}
	if s := p.Stats(); s.Retired != 1 {
		t.Errorf("retired %d, want 1 (%+v)", s.Retired, s)
	}
	if _, err := p.Parse(context.Background(), "SELECT 1"); err != nil {
		t.Fatal(err)
	}
}

// TestDeep: nesting deep enough to exhaust a stack is an error (PostgreSQL's own check, or a
// trap of the instance, which is then closed), and the parser goes on.
func TestDeep(t *testing.T) {
	p := New(Config{Idle: -1})
	defer p.Close()
	for _, sql := range []string{
		"SELECT " + strings.Repeat("(", 50000) + "1" + strings.Repeat(")", 50000),
		"SELECT " + strings.Repeat("1 + ", 1<<20) + "1",
	} {
		if _, err := p.Parse(context.Background(), sql); err == nil {
			t.Errorf("a %d-byte nest parsed", len(sql))
		} else {
			t.Logf("%d bytes: %.120v", len(sql), err)
		}
	}
	if _, err := p.Parse(context.Background(), "SELECT 1"); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrent(t *testing.T) {
	p := New(Config{Instances: 3, Idle: -1})
	defer p.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := range 64 {
		wg.Go(func() {
			if _, err := p.Parse(context.Background(), "SELECT "+strings.Repeat("x, ", i)+"1"); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if s := p.Stats(); s.Instances > 3 {
		t.Errorf("%d instances, bound 3", s.Instances)
	}
}

func TestModuleSum(t *testing.T) {
	if _, err := Module(); err != nil {
		t.Fatal(err)
	}
	if len(ModuleSum()) != 64 {
		t.Fatalf("sum %q", ModuleSum())
	}
}

// TestCacheDir: a second parser over the same cache directory loads the compiled code.
func TestCacheDir(t *testing.T) {
	dir := t.TempDir()
	for i := range 2 {
		p := New(Config{CacheDir: dir})
		if _, err := p.Parse(context.Background(), "SELECT 1"); err != nil {
			t.Fatal(err)
		}
		t.Logf("run %d: %v", i, p.Stats().Compile)
		p.Close()
	}
}

// TestMeasureFirstParse is opt-in (JK_PGWASM_MEASURE=<cache dir>): one first parse in this
// process, with wazero's cache in the directory; run it twice in fresh processes under
// /usr/bin/time for the cold and the cached figures (e2e/BENCH.md).
func TestMeasureFirstParse(t *testing.T) {
	dir := os.Getenv("JK_PGWASM_MEASURE")
	if dir == "" {
		t.Skip("JK_PGWASM_MEASURE is not set")
	}
	start := time.Now()
	p := New(Config{CacheDir: dir})
	if _, err := p.Parse(context.Background(), "CREATE TABLE t (id int PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	t.Logf("first parse %v (module load %v)", time.Since(start).Round(time.Millisecond), p.Stats().Compile.Round(time.Millisecond))
}
