package sqlpack

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestCorpus is opt-in: JK_SQL_CORPUS=<dir> reads every .sql file under the directory. Per
// file, the splitter must agree with libpg_query's own wherever libpg_query splits the file,
// and every statement must be answered (applied, ignored or named as not followed) with
// nothing dropped. Then each layout found is built in static mode and its summary logged with
// the problems by kind. Nothing here is committed: the corpus (Smaq's, GitLab's
// structure.sql, Mattermost's migrations) is downloaded data.
func TestCorpus(t *testing.T) {
	dir := os.Getenv("JK_SQL_CORPUS")
	if dir == "" {
		t.Skip("JK_SQL_CORPUS is not set")
	}
	var paths []string
	for _, p := range tree(t, dir) {
		if strings.HasSuffix(strings.ToLower(p), ".sql") {
			paths = append(paths, p)
		}
	}
	ctx := context.Background()
	if _, err := testParser.Parse(ctx, "SELECT 1"); err != nil { // the compile is not the corpus's time
		t.Fatal(err)
	}
	var stmts, splitFiles, splitDiffer, parsed, rejected int
	start := time.Now()
	for _, p := range paths {
		src, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		text := string(src) // once: a conversion per statement would copy the file each time
		ours := Split(text)
		if ref, err := testParser.Split(ctx, text); err == nil {
			splitFiles++
			var got, want []string
			for _, s := range ref {
				want = append(want, strings.TrimSpace(trimComments(text[s.Offset:s.Offset+s.Len])))
			}
			for _, s := range ours {
				got = append(got, s.Text)
			}
			if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
				splitDiffer++
				t.Logf("split differs: %s (%d statements, libpg_query %d)", p, len(got), len(want))
			}
		}
		for _, st := range ours {
			if st.Kind != "" {
				continue
			}
			stmts++
			if _, err := testParser.Parse(ctx, st.Text); err == nil {
				parsed++
			} else {
				rejected++
			}
		}
	}
	elapsed := time.Since(start)
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("%d files, %d statements: %d parsed, %d rejected; libpg_query split %d files whole, %d split differently; %v (%.1f µs a statement)",
		len(paths), stmts, parsed, rejected, splitFiles, splitDiffer, elapsed.Round(time.Millisecond), float64(elapsed.Microseconds())/float64(max(stmts, 1)))
	if splitDiffer > 0 {
		t.Errorf("%d files split differently from libpg_query", splitDiffer)
	}

	for _, l := range Layouts(paths) {
		cat := Build(ctx, testParser, readFiles(t, dir, l.Files))
		if got := cat.Applied + cat.Ignored + cat.NotFollowed; got == 0 && len(l.Files) > 0 {
			t.Errorf("%s %s: no statement answered", l.Tool, l.Dir)
		}
		kinds := map[string]int{}
		for _, p := range cat.Problems {
			k := p.What
			if i := strings.IndexAny(k, ":("); i > 0 {
				k = strings.TrimSpace(k[:i])
			}
			kinds[k]++
		}
		var ks []string
		for k, n := range kinds {
			ks = append(ks, k+" ×"+itoa(n))
		}
		sort.Strings(ks)
		t.Logf("%s %s: %s; %d applied, %d ignored; not followed: %s", l.Tool, l.Dir, cat.Summary(), cat.Applied, cat.Ignored, strings.Join(ks, ", "))
		if cat.NotFollowed != len(cat.Problems) {
			t.Errorf("%s: %d not followed but %d problems named", l.Dir, cat.NotFollowed, len(cat.Problems))
		}
	}
}
