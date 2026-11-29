package nerdfont

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/cli/output"
)

// Scan is the outcome of an installed-font scan: the glyph families some installed font promises,
// and a stamp of the directories visited (path=mtime-ms; each), so a font installed or removed
// changes it.
type Scan struct {
	Caps  output.NerdCaps
	Stamp string
}

// InstalledFonts scans the machine's fonts. Terminals that fall back per glyph (CoreText,
// fontconfig) render the private-use codepoints from any installed Nerd Font.
type InstalledFonts func() Scan

// Bounds of a scan: the deepest directory level visited below a root, and the directory entries
// examined across all roots before the scan gives up.
const (
	maxDepth   = 3
	maxEntries = 20_000
)

// ScanFonts walks roots, reading directory listings only (file names, never contents), bounded in
// depth and entry count.
func ScanFonts(roots []string) Scan {
	w := fontWalk{budget: maxEntries}
	for _, r := range roots {
		w.walk(r, 0)
	}
	return Scan{Caps: w.caps, Stamp: w.stamp.String()}
}

type fontWalk struct {
	caps   output.NerdCaps
	budget int
	stamp  strings.Builder
}

func (w *fontWalk) walk(dir string, depth int) {
	if w.budget <= 0 {
		return
	}
	fi, err := os.Stat(dir) // a root may be a link to a directory
	if err != nil || !fi.IsDir() {
		return
	}
	w.stamp.WriteString(dir + "=" + strconv.FormatInt(fi.ModTime().UnixMilli(), 10) + ";")
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	var subdirs []string
	for done := false; !done; {
		entries, err := f.ReadDir(256)
		for _, e := range entries {
			if w.budget--; w.budget <= 0 {
				done = true
				break
			}
			if e.IsDir() { // a link is not followed: its name is judged like a file's
				if depth < maxDepth {
					subdirs = append(subdirs, filepath.Join(dir, e.Name()))
				}
			} else {
				w.caps = union(w.caps, fontFileCaps(e.Name()))
			}
		}
		done = done || err != nil
		if err != nil && err != io.EOF {
			break // unreadable: the directory contributes its stamp and what was listed
		}
	}
	f.Close()
	sort.Strings(subdirs)
	for _, s := range subdirs {
		w.walk(s, depth+1)
	}
}

// fontFileCaps is the glyph families a font file's name promises: Nerd Fonts and the Symbols
// fallback, or Powerline.
func fontFileCaps(name string) output.NerdCaps {
	l := strings.ToLower(name)
	dot := strings.LastIndexByte(name, '.')
	if dot < 0 || !(strings.HasSuffix(l, ".ttf") || strings.HasSuffix(l, ".otf") || strings.HasSuffix(l, ".ttc")) {
		return output.NerdNone
	}
	if strings.Contains(l, "nerdfont") || strings.Contains(l, "nerd-font") || strings.Contains(l, "nerd_font") {
		return output.NerdAll
	}
	return FontCaps(name[:dot])
}
