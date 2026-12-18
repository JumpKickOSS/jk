package daemoncmd

import (
	"os"
	"path/filepath"
	"slices"

	"jumpkick.build/jk/internal/release"
)

// withReleasePacks puts this executable's release packs before homePacks in dirs, when it has
// any and they are not homePacks itself (an install.sh install copies them there). The home's
// installed jk reads its own version's packs instead of homePacks: those stay what they were when
// it started, while homePacks become the next version's at a swap.
func withReleasePacks(dirs []string, home, version string) []string {
	homePacks := filepath.Join(home, "packs")
	exe, err := os.Executable()
	if err != nil {
		return dirs
	}
	if own := release.OwnPacks(home, version, exe); own != "" {
		out := slices.Clone(dirs)
		if i := slices.Index(out, homePacks); i >= 0 {
			out[i] = own
			return out
		}
		return append(out, own)
	}
	return insertReleasePacks(dirs, homePacks, release.PacksBeside(exe))
}

func insertReleasePacks(dirs []string, homePacks, rel string) []string {
	if rel == "" || sameDir(rel, homePacks) {
		return dirs
	}
	i := slices.Index(dirs, homePacks)
	if i < 0 {
		return append(dirs, rel)
	}
	return slices.Insert(slices.Clone(dirs), i, rel)
}

func sameDir(a, b string) bool {
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return os.SameFile(fa, fb)
}
