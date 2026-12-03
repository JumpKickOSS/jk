package pipeline

import (
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/oldhome"
)

// A jk home the jk releases up to 0.60 used (the installers of this jk replace that binary in
// place) holds that jk's state beside this one's. Most of it lies apart (lib/jk-engine, state/,
// cache/sha256, ...) and is left as it is; its store is read by the pack that reads that layout,
// its config.toml and trust lists are read in place. One directory collides: cache/actions, where
// that jk kept its action records in a layout of its own (keys/, synced/, ...), which this jk's
// prune would take for junk records and remove. It is renamed out of the way once, before the
// action cache opens: nothing is deleted here; `jk storage` reports it with the old jk's other
// leftovers and `jk storage --remove-old` removes them (internal/oldhome).

// OldActionsDir is where the old jk's action records go.
const OldActionsDir = oldhome.ActionsDir

// setAsideOldActions renames <home>/cache/actions to cache/actions.jk-0.60 when the home is the
// old jk's (it holds lib/jk-engine) and the directory is that jk's (it holds synced/, which this
// jk never writes); the new path, or "" when nothing moved. Two stats on every other start.
func setAsideOldActions(home string) string {
	actions := filepath.Join(home, "cache", "actions")
	if fi, err := os.Stat(filepath.Join(actions, "synced")); err != nil || !fi.IsDir() {
		return ""
	}
	if fi, err := os.Stat(filepath.Join(home, "lib", "jk-engine")); err != nil || !fi.IsDir() {
		return ""
	}
	to := filepath.Join(home, "cache", OldActionsDir)
	if _, err := os.Stat(to); err == nil {
		return ""
	}
	if err := os.Rename(actions, to); err != nil {
		return ""
	}
	return to
}
