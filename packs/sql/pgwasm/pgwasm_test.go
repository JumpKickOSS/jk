package pgwasm

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// cacheDir is wazero's compiled code, shared by every test's parser: the module compiles once per
// test process (about 2.5 s under the race detector), not once per parser.
var cacheDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "pgwasm-cache-")
	if err != nil {
		panic(err)
	}
	cacheDir = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// TestParse: trees, syntax errors with their byte offset, the statement split, and a NUL byte
// refused before the module is loaded.
func TestParse(t *testing.T) {
	p := New(Config{CacheDir: cacheDir})
	defer p.Close()
	ctx := context.Background()
	if _, err := p.Parse(ctx, "SELECT 1\x00"); err == nil {
		t.Fatal("a NUL byte parsed")
	}
	if p.Loaded() {
		t.Error("a refused input loaded the module")
	}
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

	// The cursor is a byte offset in the statement, multi-byte text before it.
	sql := "SELECT 'ééé' FROM WHERE"
	_, err := p.Parse(ctx, sql)
	var se *SyntaxError
	if !errors.As(err, &se) {
		t.Fatalf("got %v", err)
	}
	if se.Offset != strings.Index(sql, "WHERE") {
		t.Errorf("offset %d, want %d", se.Offset, strings.Index(sql, "WHERE"))
	}

	got, err := p.Split(ctx, "SELECT 1; CREATE FUNCTION f() RETURNS int AS $$ SELECT 1; $$ LANGUAGE sql;")
	if err != nil || len(got) != 2 || got[0] != (Statement{0, 8}) {
		t.Fatalf("split: got %v %v", got, err)
	}
}

// TestIdleUnload: instances and the compiled module go after the idle time, and come back.
func TestIdleUnload(t *testing.T) {
	p := New(Config{CacheDir: cacheDir, Idle: 50 * time.Millisecond})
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
	if s := p.Stats(); s.Compiles != 2 { // loads: the second from the compiled code in cacheDir
		t.Errorf("compiles %d, want 2", s.Compiles)
	}
}

// TestRetire: an instance whose memory grew past the bound is closed, not reused.
func TestRetire(t *testing.T) {
	p := New(Config{CacheDir: cacheDir, Idle: -1, Retire: 4 << 20})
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
// trap of the instance, which is then closed), and the parser goes on. The second is a trap from
// 1<<14 terms on.
func TestDeep(t *testing.T) {
	p := New(Config{CacheDir: cacheDir, Idle: -1})
	defer p.Close()
	for _, sql := range []string{
		"SELECT " + strings.Repeat("(", 50000) + "1" + strings.Repeat(")", 50000),
		"SELECT " + strings.Repeat("1 + ", 1<<16) + "1",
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
	p := New(Config{CacheDir: cacheDir, Instances: 3, Idle: -1})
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

// TestCacheDir: a parser over a cache directory leaves the compiled code there (it compiled it,
// or an earlier test's parser did); a second parser over it loads that code and writes nothing.
func TestCacheDir(t *testing.T) {
	dir := cacheDir
	var written map[string]time.Time
	for i := range 2 {
		p := New(Config{CacheDir: dir})
		if _, err := p.Parse(context.Background(), "SELECT 1"); err != nil {
			t.Fatal(err)
		}
		t.Logf("run %d: %v", i, p.Stats().Compile)
		p.Close()
		files := map[string]time.Time{}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err == nil {
				files[path] = info.ModTime()
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if len(files) == 0 {
				t.Fatal("no compiled code in the cache directory")
			}
			written = files
		} else if !maps.EqualFunc(files, written, time.Time.Equal) {
			t.Fatalf("the second parser wrote to the cache: %v, then %v", written, files)
		}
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
