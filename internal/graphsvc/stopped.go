package graphsvc

import (
	"fmt"
	"slices"
	"strings"
)

// stopped is the files whose last parse a limit stopped, in path order. Caller holds st.mu.
func (st *wsState) stopped() []string {
	var out []string
	for p, pp := range st.partial {
		if pp.stopped {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// stoppedNote names the files a parse limit stopped: an answer may lack what they hold, found or
// not (a listing, a name no node matches), so every answer says it.
func stoppedNote(paths []string) string {
	list := strings.Join(paths, ", ")
	if len(paths) > 3 {
		list = strings.Join(paths[:3], ", ") + ", …"
	}
	return fmt.Sprintf("a parse stopped at its limit in %d file%s (%s): what %s past that point is missing from answers",
		len(paths), plural(len(paths)), list, map[bool]string{true: "it holds", false: "they hold"}[len(paths) == 1])
}
