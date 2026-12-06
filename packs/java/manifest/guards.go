package manifest

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

// PackVersion is the Java pack's version, the jk release it ships in (PackHostMain.VERSION): the
// version its starter guard packs are pinned at.
const PackVersion = "0.71.0"

// StarterPacks are the rule packs the Java pack ships (packs/java/guards/<name>), which the
// templates extend as cc.jumpkick.guards:<name>:<PackVersion>.
var StarterPacks = []string{"android", "helidon", "library", "monorepo", "quarkus", "spring"}

// GuardsFile is the rules file whose [guards] extends names the rule packs.
const GuardsFile = "jk-guards.toml"

var starterPin = regexp.MustCompile(`(["'])cc\.jumpkick\.guards:([a-z0-9-]+):([^"'\s]+)(["'])`)

// RewriteGuards moves every starter pack a rules file pins (a quoted
// cc.jumpkick.guards:<name>:<version>) to PackVersion. The Java jk published its starter packs
// with each of its releases and removed the old ones; the Java pack ships its own, at its version,
// so a project migrated from the Java jk pins those. Any other pack, and everything else in the
// file, is left as written.
func RewriteGuards(src []byte) []byte {
	return starterPin.ReplaceAllFunc(src, func(m []byte) []byte {
		g := starterPin.FindSubmatch(m)
		if !bytes.Equal(g[1], g[4]) || !slices.Contains(StarterPacks, string(g[2])) {
			return m
		}
		return []byte(string(g[1]) + "cc.jumpkick.guards:" + string(g[2]) + ":" + PackVersion + string(g[4]))
	})
}

// RewriteGuardsFile applies RewriteGuards to dir's rules file, writing it when write is set and
// it changed; it reports whether it changed (false when there is no rules file).
func RewriteGuardsFile(dir string, write bool) (string, bool, error) {
	file := filepath.Join(dir, GuardsFile)
	src, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return file, false, nil
	}
	if err != nil {
		return file, false, err
	}
	out := RewriteGuards(src)
	if bytes.Equal(src, out) || !write {
		return file, !bytes.Equal(src, out), nil
	}
	return file, true, writeFile(file, out)
}
