package sqlpack

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/packs/sql/pgwasm"
)

var testParser = pgwasm.New(pgwasm.Config{Idle: -1})

// TestStaticFixtures builds each fixture's first layout and compares the catalog with its golden.
func TestStaticFixtures(t *testing.T) {
	for _, name := range []string{"flyway", "migrate", "plain", "kitchen"} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join("testdata", name)
			ls := Layouts(tree(t, root))
			if len(ls) == 0 {
				t.Fatal("no layout")
			}
			cat := Build(context.Background(), testParser, readFiles(t, root, ls[0].Files))
			var b strings.Builder
			b.WriteString("layout " + ls[0].Tool + " " + ls[0].Dir + "\n")
			b.WriteString("undo " + strings.Join(ls[0].Undo, ", ") + "\n")
			b.WriteString(cat.Text())
			golden(t, name+".catalog", b.String())
		})
	}
}
