package anchors

import (
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// Overlaps says, on a passing verdict, that another session is editing what this one edits: the
// same files, or files that meet one of this session's at an anchor (a config key, a column, a
// route, …) that one of the two defines; two files that merely read one key do not meet. The old
// engine's rules (Overlaps.java): each session hears of one shared file or anchor from one other
// session once; a verdict with nothing new carries nothing.
//
// What a session edited: the files the graph saw change since the last claim, claimed by the
// session whose passing build comes next (jkd keeps no per-session diff of the tree; an edit
// another session's build saw first is that session's). A session stops counting as editing
// after Active without a passing build, and once it ended (SetOpen).
type Overlaps struct {
	// Active is how long after its last passing build a session still counts as editing.
	Active time.Duration

	mu       sync.Mutex
	open     func(session string) bool     // nil: every session is
	pending  map[string]map[string]bool    // by root: files changed, not yet claimed
	sessions map[string]map[string]*editor // by root, by session
	told     map[string]map[string]bool    // by session: "<other>\t<file>" and "<other>\t\t<anchor>"
	order    []string                      // sessions told, oldest first (bounded)
}

type editor struct {
	who    string
	files  map[string]bool
	lastAt time.Time
}

// overlapWidth is the widest line a verdict carries; keptSessions how many sessions' told sets are
// remembered.
const (
	overlapWidth = 78
	keptSessions = 512
	// DefaultActive is Overlaps.Active's default.
	DefaultActive = 30 * time.Minute
)

// SetOpen gives what tells whether a session is still open. One that ended edits nothing more: what it
// changed is the tree every session works on (each `jk code rename` of a shell is a session, over with
// its answer).
func (o *Overlaps) SetOpen(open func(session string) bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.open = open
}

// Changed notes files of root a graph refresh saw change (the graph service's refresh hook).
func (o *Overlaps) Changed(root string, files []string) {
	if len(files) == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.pending == nil {
		o.pending = map[string]map[string]bool{}
	}
	p := o.pending[root]
	if p == nil {
		p = map[string]bool{}
		o.pending[root] = p
	}
	for _, f := range files {
		p[f] = true
	}
}

// Forget drops what is remembered of root: its graph is gone, and with it what tells of a change.
func (o *Overlaps) Forget(root string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.pending, root)
	delete(o.sessions, root)
}

// Line is what session's passing build in root says about the others, after claiming the files
// changed since the last claim as its own: "W <who> is also editing <files and anchors>", or "".
// anchorsOf gives the anchors (by label) files define or use, each to whether one of them
// defines it.
func (o *Overlaps) Line(root, session, who string, now time.Time, anchorsOf func(files []string) map[string]bool) string {
	if session == "" {
		return ""
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.sessions == nil {
		o.sessions = map[string]map[string]*editor{}
		o.told = map[string]map[string]bool{}
	}
	ss := o.sessions[root]
	if ss == nil {
		ss = map[string]*editor{}
		o.sessions[root] = ss
	}
	me := ss[session]
	if me == nil {
		me = &editor{files: map[string]bool{}}
		ss[session] = me
	}
	me.who, me.lastAt = who, now
	for f := range o.pending[root] {
		me.files[f] = true
	}
	delete(o.pending, root)
	if len(me.files) == 0 {
		return ""
	}
	active := o.Active
	if active == 0 {
		active = DefaultActive
	}
	others := slices.Sorted(maps.Keys(ss))
	var mineAnchors map[string]bool
	heard := o.told[session]
	if heard == nil {
		heard = map[string]bool{}
		o.told[session] = heard
		o.order = append(o.order, session)
		if len(o.order) > keptSessions {
			delete(o.told, o.order[0])
			o.order = o.order[1:]
		}
	}
	var whos, names []string
	addWho := func(w string) {
		if !slices.Contains(whos, w) {
			whos = append(whos, w)
		}
	}
	addName := func(n string) {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	for _, id := range others {
		other := ss[id]
		if id == session || now.Sub(other.lastAt) > active {
			continue
		}
		if o.open != nil && !o.open(id) {
			delete(ss, id)
			continue
		}
		var shared, mine, theirs []string
		for f := range me.files {
			if other.files[f] {
				shared = append(shared, f)
			} else {
				mine = append(mine, f)
			}
		}
		for f := range other.files {
			if !me.files[f] {
				theirs = append(theirs, f)
			}
		}
		slices.Sort(shared)
		for _, f := range shared {
			if k := id + "\t" + f; !heard[k] {
				heard[k] = true
				addWho(other.who)
				addName(fileName(f))
			}
		}
		if len(mine) == 0 || len(theirs) == 0 || anchorsOf == nil {
			continue
		}
		if mineAnchors == nil {
			mineAnchors = anchorsOf(mine)
		}
		if len(mineAnchors) == 0 {
			continue
		}
		theirAnchors := anchorsOf(theirs)
		for _, a := range slices.Sorted(maps.Keys(mineAnchors)) {
			def, ok := theirAnchors[a]
			if !ok || !def && !mineAnchors[a] {
				continue
			}
			if k := id + "\t\t" + a; !heard[k] {
				heard[k] = true
				addWho(other.who)
				addName(a)
			}
		}
	}
	if len(whos) == 0 {
		return ""
	}
	subject := whos[0] + " is"
	switch n := len(whos) - 1; {
	case n == 1:
		subject = whos[0] + " and 1 more session are"
	case n > 1:
		subject = whos[0] + " and " + strconv.Itoa(n) + " more sessions are"
	}
	return fit("W "+subject+" also editing ", names)
}

// fileName is how a line names a file: its base name without the extension (a type's file reads
// as the type, as the old engine's did).
func fileName(f string) string {
	b := path.Base(f)
	if i := strings.LastIndexByte(b, '.'); i > 0 {
		b = b[:i]
	}
	return b
}

// fit is head and as many of names as fit in overlapWidth, then how many more.
func fit(head string, names []string) string {
	var sb strings.Builder
	sb.WriteString(head)
	for i, n := range names {
		name := n
		if i > 0 {
			name = ", " + n
		}
		left := len(names) - i - 1
		tail := ""
		if left > 0 {
			tail = " (+" + strconv.Itoa(left) + " more)"
		}
		if i > 0 && sb.Len()+len(name)+len(tail) > overlapWidth {
			sb.WriteString(" (+" + strconv.Itoa(len(names)-i) + " more)")
			return sb.String()
		}
		sb.WriteString(name)
	}
	return sb.String()
}

// AnchorsOf is the anchors files define or use in g, by label, each to whether one of the files
// defines it: what Overlaps.Line meets sessions at.
func AnchorsOf(g *graph.Graph, files []string) map[string]bool {
	out := map[string]bool{}
	if g == nil {
		return out
	}
	for _, f := range files {
		for _, e := range g.FileAnchors(f) {
			n, ok := g.Node(e.To)
			if !ok {
				continue
			}
			l := n.Label()
			out[l] = out[l] || e.Rel == graph.RelDefines
		}
	}
	return out
}
