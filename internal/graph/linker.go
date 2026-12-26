package graph

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// A Linker merges fragments into a graph and resolves their mentions. It is
// incremental: [Linker.Put] and [Linker.Remove] recompute only the files the
// fragment covers, re-resolve only the mentions whose candidates changed (those
// of the touched files, and those elsewhere whose lookup key a touched file's
// declarations, files or anchors moved), and [Linker.Graph] returns the last
// full graph with the changed files laid over it (see "Overlay" below). A
// Linker is not safe for concurrent use; the Graphs it returns are.
//
// Resolution follows the Java linker's rules, generalised (see [MentionKind]):
// a mention that names exactly one target by a qualified name, a member, a
// path or a module takes its tier's grade (bound for exact, declared for
// syntactic); a bare name matched to one declaration is inferred, to several
// ambiguous (or dropped when the mention is Unique, as prose is); an anchor
// mention links only to an anchor some file defines or uses, inferred; a
// mention that matches nothing is dropped, and so is one that matches only the
// declaration it sits in. A reference the extractor bound to the declaration
// it sits in (a recursive call) is an edge from that node to itself.
//
// Tiers: for each file, an exact fragment whose digest matches the file's
// syntactic fragment supersedes the syntactic facts it covers: a syntactic
// declaration of the same symbol or at the same name span is replaced (and
// references from it follow the exact symbol), a syntactic reference or
// mention at a span where the exact tier has an occurrence is dropped. Facts
// only the syntactic tier has (anchors, declarations the compiler did not
// see) stay. An exact fragment read from other contents is left out and listed
// by [Graph.Stale].
//
// Local symbols ("local <id>") are file-scoped: in the graph each becomes the
// node [LocalNodeID](path, id), so equal local ids in two files are two nodes.
// They take part in references and containment inside their file and never in
// name, qualified or member lookups.
//
// Memory: the linker holds every string once ([strtab]) and its facts as
// records of string ids. It does not keep fragments when it has a [Loader]
// (see [Linker.SetLoader]), nor any string of one (a decoded binary fragment's
// strings share one allocation): it reads a fragment back only when a file
// covered by several fragments must be merged again and the fragment is not
// the one in hand.
//
// Overlay: [Linker.Graph] keeps the last graph it built from every file (the
// base) and returns it with the files changed since laid over it, which costs
// about the changed files' size. When the overlay grows past a fraction of
// the base, a new base is built on another goroutine from an immutable view of
// the linker's facts and adopted by a later call; [Linker.Compact] builds one
// at once.
type Linker struct {
	id   uint64 // tells its graphs from other linkers' (a graph must not keep its linker alive)
	key  string
	strs *strtab
	load Loader

	units  map[unitKey]*unitInfo
	byFile map[uint32][]unitEntry // path id -> fragments covering it
	files  map[uint32]*fileState

	declCount    dense[int32]  // symbol -> declarations
	declKind     dense[uint32] // symbol -> kind of its winning declaration
	declFirst    dense[uint32] // symbol -> path id of one declaring file
	declMore     map[uint32][]uint32
	toRefs       dense[int32] // id -> edges arriving at it, and declarations naming it as parent
	anchorCount  dense[int32]
	anchorLabels map[uint32]memberSet // anchor id -> display labels

	byName   idIndex // nameKey(name, reach) -> symbols
	byQual   idIndex // hash(qualified) -> symbols
	children idIndex // parent<<32|leaf name -> symbols
	supers   idIndex // symbol -> supertypes (refs and resolved mentions)
	byKind   idIndex // anchor kind id -> anchor ids

	dependents idIndex             // lookup key -> files whose mentions or edges use it
	dirty      map[uint32]struct{} // files whose mentions must resolve again
	changed    map[uint64]struct{} // lookup keys whose candidates moved
	pending    map[pendKey]int32   // (key, candidate) -> net appearances since settle
	kindCheck  map[uint32]struct{} // symbols whose winning declaration may have moved
	lists      map[uint32][]string // list id -> words

	relInherits, relImplements uint32

	epoch     uint64
	changedAt map[uint32]uint64 // path id -> epoch of its last change
	// orphans are the ids a declaration named as its parent last, by the epoch it went: nothing
	// else may lead an overlay to one. The graph keeps the parent of a symbol's winning declaration
	// alone, so another file's declaration of that symbol under another parent goes without a trace
	// of the parent in the graph's own edges.
	orphans   map[uint32]uint64
	base      *Graph
	baseEpoch uint64
	ovc       *ovCache
	tune      linkerTuning
	bg        *compaction
	// compactions counts the background compactions started, syncCompactions the bases Graph
	// built at once for an overlay too big.
	compactions, syncCompactions int

	frozen     *frozenBase // the mapped tables a frozen linker reads (frozen.go); nil: none
	since      int         // files linked again since the linker was frozen (or made)
	blobs      *blobGen    // where file states' new facts go
	err        error       // the first error reading them back
	diskErr    error       // why the last base was not built on disk
	diskBuilds int         // bases built on disk
	// unionRead is the items their merges' pacers counted (budgetPacer total), unionDrops the
	// times the pacers let the segments' pages go.
	unionRead, unionDrops int
	rd                    factReader // the linker's own reads of them
	ebuf                  []byte     // encoding buffer
}

// Loader reads back the fragment of unit and tier that was put earlier (from
// the content-addressed cache it was stored in).
type Loader func(unit string, tier Tier) (*Fragment, error)

type linkerTuning struct {
	// overlayRatio: an overlay with more edges than base/overlayRatio starts
	// a background compaction; syncRatio: more than base/syncRatio builds a
	// new base at once. minOverlay edges never compact.
	overlayRatio, syncRatio, minOverlay int
	background                          bool
	// blobChunk is the size of a fact blob chunk (heap) or write buffer (spilled);
	// collectMin the fact bytes below which garbage is not collected.
	blobChunk  int
	collectMin uint64
	// diskDir, when set, is where a base built from nothing is built: as segments of about
	// diskBatch edges' files each, merged into one snapshot file (compactOnDisk), never as one
	// graph in the heap.
	diskDir   string
	diskBatch int
	// diskWorkers is how many of those segments are built at once (defaultDiskWorkers when 0).
	diskWorkers int
	// paceEvery, when set, has the merge of those segments let their pages go every this many
	// items it reads, whatever the resident set says (tests; budgetPacer.every).
	paceEvery int
}

var defaultTuning = linkerTuning{overlayRatio: 32, syncRatio: 4, minOverlay: 4096, background: true,
	blobChunk: 1 << 20, collectMin: 32 << 20}

type unitKey struct {
	unit string
	tier Tier
}

func (k unitKey) String() string { return fmt.Sprintf("%s@%s", k.unit, k.tier) }

type unitInfo struct {
	files []uint32
	frag  *Fragment // kept only without a loader
}

// unitEntry is one fragment's file entry, kept so staleness and kinds are
// known without reading the fragment back.
type unitEntry struct {
	key     unitKey
	digest  string
	kind    string
	partial bool
	order   string // [File.Order]
	gaps    string // [File.Gaps], encoded by encodeGaps
}

type pendKey struct {
	k    uint64
	a, b uint32
}

// Lookup key kinds; a key is kind<<56 | value.
const (
	depName       = iota + 1 // name id
	depQual                  // hash(qualified)
	depMember                // the member lookups (any change to children or supers)
	depFile                  // path id
	depAnchor                // anchor id
	depAnchorKind            // anchor kind id
	depDeclared              // symbol id: whether it is declared
)

func dep(kind uint64, v uint64) uint64 { return kind<<56 | v&(1<<56-1) }

// qualHash is fixed (FNV-1a), not seeded per process: a frozen linker's facts and indices hold
// it (frozen.go).
func qualHash(q string) uint64 { return fnv(q) & (1<<56 - 1) }

func pair(a, b uint32) uint64 { return uint64(a)<<32 | uint64(b) }

// A declaration's reach is who may write its name, by its visibility: any file, a file of its own
// namespace (package), or its own file (private). A name mention finds a declaration by its exact
// name within its reach ([Linker.named]); a protected or internal one is taken as any file's.
type reach uint32

const (
	reachAny reach = iota
	reachNamespace
	reachFile
)

func reachOf(vis string) reach {
	switch vis {
	case VisPrivate:
		return reachFile
	case VisPackage:
		return reachNamespace
	}
	return reachAny
}

// nameKey is byName's key of the declarations of one name and reach.
func nameKey(name uint32, r reach) uint64 { return pair(uint32(r), name) }

// fileState is the effective facts of one file. It is never changed once the
// linker publishes it in files: a change makes a new one, so a background
// compaction can read the old ones. The facts themselves are in blobs (see
// facts.go): the fragments' facts, then the type-level and the member
// resolution of its mentions.
type fileState struct {
	path, kind uint32
	order      uint32 // [File.Order]
	gaps       uint32 // [File.Gaps], encoded by encodeGaps
	exact      bool   // a current exact fragment covers it
	outline    bool   // every fragment it merges is of the outline tier
	partial    bool
	single     unitKey // the one fragment these facts are, verbatim; unit "" when merged
	stale      []string

	nFacts, nTypes, nMembers int32 // declarations, references and anchors; edges of each phase
	facts, types, members    blobRef
}

// tier is the file's: exact when a current exact fragment covers it, outline when every
// fragment it merges is of the outline tier, else syntactic.
func (fs *fileState) tier() Tier {
	switch {
	case fs.exact:
		return Exact
	case fs.outline:
		return Outline
	}
	return Syntactic
}

type pspan [4]uint32

type cdecl struct {
	sym, name, kind, sub, vis, parent, sig, doc uint32
	look, leaf                                  uint32 // the name it is found by, and the symbol's last descriptor name
	qual                                        uint64 // hash(Qualified)
	span, extent                                pspan
	tier                                        Tier
	local                                       bool
	partial                                     bool // Decl.Partial
}

type cref struct {
	from, to, rel, ctx uint32
	span               pspan
	grade              Grade
	tier               Tier
}

type cmention struct {
	key                                                        uint64 // name: its id; qualified: hash; member: hash(owner)
	from, text, rel, ctx, scheme, dis, anchor, kinds, suffixes uint32
	leaf                                                       uint32 // member: the member name; file: the path
	span                                                       pspan
	kind                                                       mentionKind
	tier                                                       Tier
	unique, literal                                            bool
	hidden                                                     bool // Mention.Hidden
}

// mentionKind is a MentionKind as a byte.
type mentionKind uint8

const (
	mName mentionKind = iota
	mQualified
	mMember
	mFile
	mModule
	mAnchor
)

func (k mentionKind) kind() MentionKind { return mentionKinds[k] }

func mentionKindOf(k MentionKind) mentionKind {
	for i, mk := range mentionKinds {
		if mk == k {
			return mentionKind(i)
		}
	}
	return mName
}

type canchor struct {
	from, kind, name, rel uint32
	id, label             uint32 // anchor id and display label; id 0 when the kind is not one
	span                  pspan
	grade                 Grade
	tier                  Tier
}

// cedge is a resolved mention's edge; from 0 is the file itself.
type cedge struct {
	from, to, rel, ctx uint32
	span               pspan
	grade              Grade
}

var linkerIDs atomic.Uint64

// NewLinker is an empty linker; key is recorded on every graph it builds.
func NewLinker(key string) *Linker {
	l := &Linker{
		id:           linkerIDs.Add(1),
		key:          key,
		strs:         newStrtab(),
		units:        map[unitKey]*unitInfo{},
		byFile:       map[uint32][]unitEntry{},
		files:        map[uint32]*fileState{},
		declMore:     map[uint32][]uint32{},
		anchorLabels: map[uint32]memberSet{},
		byName:       newIDIndex(),
		byQual:       newIDIndex(),
		children:     newIDIndex(),
		supers:       newIDIndex(),
		byKind:       newIDIndex(),
		dependents:   newIDIndex(),
		dirty:        map[uint32]struct{}{},
		changed:      map[uint64]struct{}{},
		pending:      map[pendKey]int32{},
		kindCheck:    map[uint32]struct{}{},
		lists:        map[uint32][]string{},
		changedAt:    map[uint32]uint64{},
		orphans:      map[uint32]uint64{},
		tune:         defaultTuning,
		blobs:        newHeapGen(defaultTuning.blobChunk),
	}
	l.relInherits = l.strs.id(RelInherits)
	l.relImplements = l.strs.id(RelImplements)
	return l
}

// MergedByOwner says the linker's owner persists every graph it publishes (an overlay as a
// delta file, merged into a new base snapshot on disk when it grows) and gives the linker what
// it wrote ([Linker.AdoptDelta], [Linker.AdoptBase]). The linker then never builds a second
// whole graph in the heap: no background compaction, and no base built again at once for an
// overlay however large (its segment is a few words per edge; the owner merges it on disk).
func (l *Linker) MergedByOwner(on bool) {
	l.tune.background = !on
	if on {
		l.tune.syncRatio = 0
	} else if l.tune.syncRatio == 0 {
		l.tune.syncRatio = defaultTuning.syncRatio
	}
}

// BuildOnDisk makes the linker build a base from nothing (its first graph) in dir: segments
// of a batch of files at a time written there and merged into a snapshot file there, which the
// base maps ([Graph.SnapshotFile] names it; the owner may rename it). The heap holds one
// segment and a few integers per string, node and edge, not the graph. "" builds in the heap.
func (l *Linker) BuildOnDisk(dir string) { l.tune.diskDir = dir }

// Compactions is how many background compactions the linker has started, and how many times
// Graph built a whole new base at once because the overlay had grown too big.
func (l *Linker) Compactions() (background, now int) { return l.compactions, l.syncCompactions }

// SetKey changes the key recorded on the next graph.
func (l *Linker) SetKey(key string) { l.key = key }

// SetLoader makes the linker drop every fragment once its facts are merged,
// and read one back with load when it must merge a file again (another
// fragment covering the same file changed). Without a loader the linker keeps
// every fragment it was given.
func (l *Linker) SetLoader(load Loader) {
	l.load = load
	if load != nil {
		for _, u := range l.units {
			u.frag = nil
		}
	}
}

// Fragments is how many fragments the linker holds (or can read back).
func (l *Linker) Fragments() int { return len(l.units) }

// Put adds f, replacing the fragment of the same unit and tier. The linker
// does not change f; without a loader it keeps it.
func (l *Linker) Put(f *Fragment) error {
	if err := f.Validate(); err != nil {
		return err
	}
	unit := f.Unit
	if l.load != nil {
		unit = strings.Clone(unit) // kept: see keptEntry
	}
	return l.replace(unitKey{unit, f.Tier}, f)
}

// Remove drops the fragment of unit and tier, if any. When a file it covered
// is covered by another fragment that must be read back and cannot be, the
// file keeps only the facts that could be read; [Linker.RemoveUnit] reports
// that error.
func (l *Linker) Remove(unit string, tier Tier) { _ = l.RemoveUnit(unit, tier) }

// RemoveUnit is [Linker.Remove] with the error of reading back another
// fragment of a file it covered.
func (l *Linker) RemoveUnit(unit string, tier Tier) error {
	k := unitKey{unit, tier}
	if l.units[k] == nil {
		return nil
	}
	return l.replace(k, nil)
}

// replace puts f (nil: removes) as unit k: it works out every fragment the
// touched files need before changing anything, so a failed read-back leaves
// the linker as it was (Put) or merges what it could (Remove).
func (l *Linker) replace(k unitKey, f *Fragment) error {
	old := l.units[k]
	touched := map[uint32]string{}
	if old != nil {
		for _, p := range old.files {
			touched[p] = l.strs.str(p)
		}
	}
	var newFiles []uint32
	if f != nil {
		for _, file := range f.Files {
			p := l.strs.id(file.Path)
			newFiles = append(newFiles, p)
			touched[p] = file.Path
		}
	}
	paths := make([]uint32, 0, len(touched))
	for p := range touched {
		paths = append(paths, p)
	}
	slices.SortFunc(paths, func(a, b uint32) int { return strings.Compare(touched[a], touched[b]) })

	// The entries each touched file will have.
	entries := make(map[uint32][]unitEntry, len(paths))
	for _, p := range paths {
		var es []unitEntry
		for _, e := range l.byFile[p] {
			if e.key != k {
				es = append(es, e)
			}
		}
		if f != nil {
			if i := fileIndex(f, touched[p]); i >= 0 {
				es = append(es, l.keptEntry(k, f.Files[i]))
			}
		}
		sortEntries(es)
		entries[p] = es
	}
	// Every other fragment a touched file merges.
	frags := map[unitKey]*Fragment{}
	if f != nil {
		frags[k] = f
	}
	var loadErr error
	for _, p := range paths {
		for _, e := range usedEntries(entries[p]) {
			if _, ok := frags[e.key]; ok {
				continue
			}
			got, err := l.fragment(e.key, p)
			if err != nil {
				if f != nil {
					return err
				}
				loadErr = errors.Join(loadErr, err)
				continue
			}
			frags[e.key] = got
		}
		// A stale exact fragment's declarations name the file's symbols as the other files'
		// exact facts do (keptIDs); its facts are not merged. One that cannot be read back
		// leaves the other files' exact uses pointing at symbols nothing declares (an answer
		// with no target): the linker's error, so it is dropped and relinked from the cache
		// rather than answer so.
		for _, e := range entries[p] {
			if _, ok := frags[e.key]; ok || e.key.tier != Exact || e.key == k {
				continue
			}
			got, err := l.fragment(e.key, p)
			if err != nil {
				l.noteErr(fmt.Errorf("graph linker: the stale exact facts of %s: %w", touched[p], err))
				continue
			}
			frags[e.key] = got
		}
	}

	if old != nil {
		delete(l.units, k)
	}
	if f != nil {
		u := &unitInfo{files: newFiles}
		if l.load == nil {
			u.frag = f
		}
		l.units[k] = u
	}
	l.epoch++
	for _, p := range paths {
		if len(entries[p]) == 0 {
			delete(l.byFile, p)
		} else {
			l.byFile[p] = entries[p]
		}
		l.recompute(p, touched[p], frags)
	}
	return loadErr
}

// keptEntry is file's entry of unit k. With a loader the linker keeps none of a fragment's
// strings: a decoded binary fragment's strings are views of one string of all of them
// (Fragment.UnmarshalBinary), and an entry holding one kept that whole table alive for the
// linker's life (13.6 MB of the 3,509 cached fragments of a first index of jk's Java tree).
// Not through the strtab: a frozen one's strings are views of a mapping a later freeze lets go.
func (l *Linker) keptEntry(k unitKey, file File) unitEntry {
	e := unitEntry{key: k, digest: file.Digest, kind: file.Kind, partial: file.Partial, order: file.Order,
		gaps: encodeGaps(file.Gaps)}
	if l.load != nil {
		e.digest, e.kind, e.order = strings.Clone(e.digest), strings.Clone(e.kind), strings.Clone(e.order)
	}
	return e
}

func sortEntries(es []unitEntry) {
	slices.SortFunc(es, func(a, b unitEntry) int {
		if a.key.tier != b.key.tier {
			return int(a.key.tier) - int(b.key.tier)
		}
		return strings.Compare(a.key.unit, b.key.unit)
	})
}

// usedEntries is the entries whose facts a file merges: every syntactic and
// outline one and every exact one read from their contents.
func usedEntries(es []unitEntry) []unitEntry {
	digest := ""
	for _, e := range es {
		if e.key.tier != Exact && digest == "" {
			digest = e.digest
		}
	}
	var out []unitEntry
	for _, e := range es {
		if e.key.tier == Exact && e.digest != "" && digest != "" && e.digest != digest {
			continue
		}
		out = append(out, e)
	}
	return out
}

// fragment is unit k's fragment, for merging file p: kept, rebuilt from the
// file's facts when they are k's verbatim, or read back.
func (l *Linker) fragment(k unitKey, p uint32) (*Fragment, error) {
	u := l.units[k]
	if u != nil && u.frag != nil {
		return u.frag, nil
	}
	if fs := l.files[p]; fs != nil && fs.single == k && len(u.files) == 1 {
		return l.rebuild(fs, k), nil
	}
	if l.load == nil {
		return nil, fmt.Errorf("graph linker: no fragment for %s", k)
	}
	f, err := l.load(k.unit, k.tier)
	if err != nil {
		return nil, fmt.Errorf("graph linker: reading back %s: %w", k, err)
	}
	if f == nil || f.Unit != k.unit || f.Tier != k.tier {
		return nil, fmt.Errorf("graph linker: reading back %s gave another fragment", k)
	}
	if err := f.Validate(); err != nil {
		return nil, fmt.Errorf("graph linker: reading back %s: %w", k, err)
	}
	return f, nil
}

func fileIndex(f *Fragment, p string) int {
	for i, file := range f.Files {
		if file.Path == p {
			return i
		}
	}
	return -1
}

// recompute rebuilds the effective facts of the file at p from every fragment
// covering it, and moves the indices from its old facts to its new ones.
func (l *Linker) recompute(p uint32, ps string, frags map[unitKey]*Fragment) {
	l.changedAt[p] = l.epoch
	l.since++
	if old := l.files[p]; old != nil {
		of := l.rd.factsOf(old)
		ot, om := l.rd.resOf(old.types), l.rd.resOf(old.members)
		l.contribute(old, of, -1)
		l.edgeRefs(ot.edges, -1)
		l.edgeRefs(om.edges, -1)
		l.dropSupers(ot.supers)
		l.setDeps(p, ot.deps, nil)
		l.setDeps(p, om.deps, nil)
		l.setDeps(p, of.fromDeps, nil)
		delete(l.files, p)
		l.flip(dep(depFile, uint64(p)), 0, 0, -1)
	}
	used := usedEntries(l.byFile[p])
	if len(l.byFile[p]) == 0 {
		delete(l.dirty, p)
		l.settle()
		return
	}
	fs, ff := l.effective(ps, p, l.byFile[p], used, frags)
	l.files[p] = fs
	l.rd.prime(fs, ff)
	l.contribute(fs, ff, +1)
	l.setDeps(p, nil, ff.fromDeps)
	l.flip(dep(depFile, uint64(p)), 0, 0, +1)
	l.dirty[p] = struct{}{}
	l.settle()
}

// effective merges every fragment's facts on p, the exact tier superseding
// the syntactic one, into the file's compact state.
func (l *Linker) effective(ps string, p uint32, all, used []unitEntry, frags map[unitKey]*Fragment) (*fileState, *fileFacts) {
	fs := &fileState{path: p}
	for _, e := range all {
		if !slices.Contains(used, e) {
			fs.stale = append(fs.stale, e.key.unit)
		}
	}
	kind, order, gaps := "", "", ""
	fs.outline = len(used) > 0
	for _, e := range used {
		if e.key.tier != Outline {
			fs.outline = false
		}
		if kind == "" {
			kind = e.kind
		}
		if order == "" {
			order = e.order
		}
		if gaps == "" {
			gaps = e.gaps
		}
		if e.key.tier == Exact {
			fs.exact = true
		}
	}
	fs.kind, fs.order, fs.gaps = l.strs.id(kind), l.strs.id(order), l.strs.id(gaps)
	for _, e := range used {
		// A syntactic parse that stopped early matters only where no type checker read the
		// file; an exact fragment marked partial (the checker reported problems in it) always.
		if e.partial && (e.key.tier == Exact || !fs.exact) {
			fs.partial = true
		}
	}
	if len(used) == 1 {
		fs.single = used[0].key
	}
	var syn, ex []*Fragment
	for _, e := range used {
		if f := frags[e.key]; f != nil {
			if e.key.tier == Exact {
				ex = append(ex, f)
			} else {
				syn = append(syn, f)
			}
		}
	}
	if len(frags) == 0 || len(syn)+len(ex) != len(used) {
		fs.single = unitKey{}
	}

	c := compactor{l: l, path: ps, fs: fs, ff: &fileFacts{}}
	c.reserve(append(slices.Clip(syn), ex...))
	if len(ex) == 0 {
		// One tier: every fact as is (the common case, no maps), but for the ids a stale exact
		// fragment gave the file's declarations (keptIDs).
		var staleEx []*Fragment
		for _, e := range all {
			if e.key.tier == Exact && !slices.Contains(used, e) {
				if f := frags[e.key]; f != nil {
					staleEx = append(staleEx, f)
				}
			}
		}
		remap := keptIDs(ps, syn, staleEx)
		re := func(s string) string {
			if t, ok := remap[s]; ok {
				return t
			}
			return s
		}
		if len(remap) > 0 {
			fs.single = unitKey{}
		}
		seenAnchor := map[AnchorFact]bool{}
		for _, f := range syn {
			i := fileIndex(f, ps)
			for _, d := range f.Decls {
				if d.File == i {
					if len(remap) > 0 {
						d.Symbol, d.Parent = re(d.Symbol), re(d.Parent)
					}
					c.decl(d, f.Tier)
				}
			}
			for _, r := range f.Refs {
				if r.File == i {
					if len(remap) > 0 {
						r.From, r.To = re(r.From), re(r.To)
					}
					c.ref(r, f.Tier)
				}
			}
			for _, m := range f.Mentions {
				if m.File == i {
					if len(remap) > 0 {
						m.From = re(m.From)
					}
					c.mention(m, f.Tier)
				}
			}
			for _, a := range f.Anchors {
				if len(remap) > 0 {
					a.From = re(a.From)
				}
				if a.File == i && !seenAnchor[a] {
					seenAnchor[a] = true
					c.anchor(a, f.Tier)
				}
			}
		}
		if fs.partial && c.keepStaleDecls(syn, staleEx, re) {
			fs.single = unitKey{}
		}
		c.finish()
		return fs, c.ff
	}

	exSyms := map[string]bool{}
	exDeclAt := map[Pos]string{}
	exOcc := map[Pos]bool{}
	// exAnchorOcc are the places of the exact tier's anchor mentions: only one of those
	// supersedes a syntactic anchor mention. A type checker's declaration or reference at the
	// same place (a string key "GET /orders" is a property to it) says nothing of the anchor.
	exAnchorOcc := map[Pos]bool{}
	seenAnchor := map[AnchorFact]bool{}
	for _, f := range ex {
		i := fileIndex(f, ps)
		for _, d := range f.Decls {
			if d.File == i {
				c.decl(d, Exact)
				exSyms[d.Symbol] = true
				if d.Span.Start.Col > 0 {
					exDeclAt[d.Span.Start] = d.Symbol
					exOcc[d.Span.Start] = true
				}
			}
		}
		for _, r := range f.Refs {
			if r.File == i {
				c.ref(r, Exact)
				if r.Span.Start.Col > 0 {
					exOcc[r.Span.Start] = true
				}
			}
		}
		for _, m := range f.Mentions {
			if m.File == i {
				c.mention(m, Exact)
				if m.Span.Start.Col > 0 {
					exOcc[m.Span.Start] = true
					exAnchorOcc[m.Span.Start] = m.Kind == MentionAnchor || exAnchorOcc[m.Span.Start]
				}
			}
		}
		for _, a := range f.Anchors {
			if a.File == i && !seenAnchor[a] {
				seenAnchor[a] = true
				c.anchor(a, Exact)
			}
		}
	}
	remap := map[string]string{}
	type tiered struct {
		d Decl
		t Tier
	}
	var synDecls []tiered
	for _, f := range syn {
		i := fileIndex(f, ps)
		for _, d := range f.Decls {
			if d.File != i || exSyms[d.Symbol] {
				continue
			}
			if s, ok := exDeclAt[d.Span.Start]; ok && d.Span.Start.Col > 0 {
				remap[d.Symbol] = s
				continue
			}
			synDecls = append(synDecls, tiered{d, f.Tier})
		}
	}
	re := func(s string) string {
		if t, ok := remap[s]; ok {
			return t
		}
		return s
	}
	// Exact declarations name only exact parents; a syntactic parent the
	// exact tier renamed follows it.
	for i := range c.ff.decls {
		c.ff.decls[i].parent = l.strs.id(c.local(re(c.unlocal(c.ff.decls[i].parent))))
	}
	for _, td := range synDecls {
		td.d.Parent = re(td.d.Parent)
		c.decl(td.d, td.t)
	}
	superseded := func(sp Span) bool { return sp.Start.Col > 0 && exOcc[sp.Start] }
	supersededMention := func(m Mention) bool {
		if m.Kind == MentionAnchor {
			return m.Span.Start.Col > 0 && exAnchorOcc[m.Span.Start]
		}
		return superseded(m.Span)
	}
	for _, f := range syn {
		i := fileIndex(f, ps)
		for _, r := range f.Refs {
			if r.File == i && !superseded(r.Span) {
				r.From, r.To = re(r.From), re(r.To)
				c.ref(r, f.Tier)
			}
		}
		for _, m := range f.Mentions {
			if m.File == i && !supersededMention(m) {
				m.From = re(m.From)
				c.mention(m, f.Tier)
			}
		}
		for _, a := range f.Anchors {
			if a.File == i {
				a.From = re(a.From)
				if !seenAnchor[a] {
					seenAnchor[a] = true
					c.anchor(a, f.Tier)
				}
			}
		}
	}
	c.finish()
	return fs, c.ff
}

// compactor turns one file's facts into string ids.
type compactor struct {
	l    *Linker
	path string
	fs   *fileState
	ff   *fileFacts
}

// reserve sizes the file's fact lists for the facts frags hold on it, so
// they are allocated once and to size.
func (c *compactor) reserve(frags []*Fragment) {
	var nd, nr, nm, na int
	for _, f := range frags {
		i := fileIndex(f, c.path)
		if len(f.Files) == 1 {
			nd, nr, nm, na = nd+len(f.Decls), nr+len(f.Refs), nm+len(f.Mentions), na+len(f.Anchors)
			continue
		}
		for _, d := range f.Decls {
			if d.File == i {
				nd++
			}
		}
		for _, r := range f.Refs {
			if r.File == i {
				nr++
			}
		}
		for _, m := range f.Mentions {
			if m.File == i {
				nm++
			}
		}
		for _, a := range f.Anchors {
			if a.File == i {
				na++
			}
		}
	}
	c.ff.decls = make([]cdecl, 0, nd)
	c.ff.refs = make([]cref, 0, nr)
	c.ff.mentions = make([]cmention, 0, nm)
	c.ff.anchors = make([]canchor, 0, na)
}

// local is the node id of s: a local symbol qualified by the file.
func (c *compactor) local(s string) string {
	if id, ok := strings.CutPrefix(s, "local "); ok {
		return LocalNodeID(c.path, id)
	}
	return s
}

func (c *compactor) unlocal(id uint32) string {
	s := c.l.strs.str(id)
	if _, local, ok := ParseLocalNodeID(s); ok {
		return "local " + local
	}
	return s
}

func (c *compactor) sym(s string) uint32 { return c.l.strs.id(c.local(s)) }

func (c *compactor) decl(d Decl, tier Tier) {
	t := c.l.strs
	cd := cdecl{sym: c.sym(d.Symbol), name: t.id(d.Name), kind: t.id(string(d.Kind)), sub: t.id(d.Subkind),
		vis: t.id(d.Visibility), parent: c.sym(d.Parent), sig: c.ff.addText(d.Signature), doc: c.ff.addText(d.Doc),
		span: packSpan(d.Span), extent: packSpan(d.Extent), tier: tier, partial: d.Partial}
	if strings.HasPrefix(d.Symbol, "local ") {
		cd.local = true
	} else if s, err := ParseSymbol(d.Symbol); err == nil {
		name := d.Name
		if name == "" {
			name = s.Name()
		}
		cd.look = t.id(name)
		cd.leaf = t.id(s.Name())
		cd.qual = qualHash(s.Qualified())
	}
	c.ff.decls = append(c.ff.decls, cd)
}

func (c *compactor) ref(r Ref, tier Tier) {
	t := c.l.strs
	c.ff.refs = append(c.ff.refs, cref{from: c.sym(r.From), to: c.sym(r.To), rel: t.id(r.Rel), ctx: t.id(r.Context),
		span: packSpan(r.Span), grade: r.Grade, tier: tier})
}

func (c *compactor) mention(m Mention, tier Tier) {
	t := c.l.strs
	kinds := make([]string, len(m.DeclKinds))
	for i, k := range m.DeclKinds {
		kinds[i] = string(k)
	}
	cm := cmention{from: c.sym(m.From), text: t.id(m.Text), rel: t.id(m.rel()), ctx: t.id(m.Context),
		scheme: t.id(m.Scheme), dis: t.id(m.Disambiguator), anchor: t.id(m.AnchorKind), kinds: c.l.list(kinds),
		suffixes: c.l.list(m.Suffixes), span: packSpan(m.Span), kind: mentionKindOf(m.Kind), tier: tier,
		unique: m.Unique, literal: m.Literal, hidden: m.Hidden}
	switch m.Kind {
	case MentionName:
		cm.key = uint64(t.id(m.Text))
	case MentionQualified:
		cm.key = qualHash(m.Text)
	case MentionMember:
		owner, name, _ := strings.Cut(m.Text, "#")
		cm.key = qualHash(owner)
		cm.leaf = t.id(name)
	case MentionFile:
		if p := relativePath(c.path, m.Text); p != "" {
			cm.leaf = t.id(p)
		}
	}
	c.ff.mentions = append(c.ff.mentions, cm)
}

func (c *compactor) anchor(a AnchorFact, tier Tier) {
	t := c.l.strs
	ca := canchor{from: c.sym(a.From), kind: t.id(a.Kind), name: t.id(a.Name), rel: t.id(a.Rel),
		span: packSpan(a.Span), grade: a.Grade, tier: tier}
	if id, err := AnchorID(a.Kind, a.Name); err == nil {
		ca.id = t.id(id)
		ca.label = t.id(AnchorDisplay(a.Kind, a.Name))
	}
	c.ff.anchors = append(c.ff.anchors, ca)
}

// finish lists the symbols the file's facts come from that it does not
// declare (whether they are declared elsewhere decides the facts' source
// node), and stores the facts.
func (c *compactor) finish() {
	fs := c.ff
	own := make(map[uint32]bool, len(fs.decls))
	for _, d := range fs.decls {
		own[d.sym] = true
	}
	var deps []uint64
	add := func(s uint32) {
		if s != 0 && !own[s] {
			deps = append(deps, dep(depDeclared, uint64(s)))
		}
	}
	for _, d := range fs.decls {
		add(d.parent)
	}
	for _, r := range fs.refs {
		add(r.from)
	}
	for _, m := range fs.mentions {
		add(m.from)
	}
	for _, a := range fs.anchors {
		add(a.from)
	}
	slices.Sort(deps)
	fs.fromDeps = slices.Compact(deps)
	c.l.ebuf = encodeFacts(fs, c.l.ebuf)
	c.fs.facts = c.l.blobs.put(c.l.ebuf)
	c.fs.nFacts = int32(len(fs.decls) + len(fs.refs) + len(fs.anchors))
}

func (l *Linker) list(words []string) uint32 {
	id := l.strs.listID(words)
	if id != 0 {
		if _, ok := l.lists[id]; !ok {
			l.lists[id] = slices.Clone(words)
		}
	}
	return id
}

// rebuild is the fragment of unit k on fs's file, from fs's facts (which are
// k's verbatim).
func (l *Linker) rebuild(fs *fileState, k unitKey) *Fragment {
	t := l.strs
	ps := t.str(fs.path)
	c := compactor{l: l, path: ps}
	s := func(id uint32) string { return c.unlocal(id) }
	digest, partial, order, gaps := "", false, "", ""
	for _, e := range l.byFile[fs.path] {
		if e.key == k {
			digest, partial, order, gaps = e.digest, e.partial, e.order, e.gaps
		}
	}
	f := &Fragment{Unit: k.unit, Tier: k.tier, Extractor: "linker", Version: "rebuilt",
		Files: []File{{Path: ps, Digest: digest, Kind: t.str(fs.kind), Partial: partial, Order: order, Gaps: decodeGaps(gaps)}}}
	ff := l.rd.factsOf(fs)
	for _, d := range ff.decls {
		f.Decls = append(f.Decls, Decl{Symbol: s(d.sym), Kind: DeclKind(t.str(d.kind)), Subkind: t.str(d.sub),
			Name: t.str(d.name), Visibility: t.str(d.vis), Span: unpackSpan(d.span), Extent: unpackSpan(d.extent),
			Parent: s(d.parent), Signature: ff.txt(d.sig), Doc: ff.txt(d.doc), Partial: d.partial})
	}
	for _, r := range ff.refs {
		f.Refs = append(f.Refs, Ref{From: s(r.from), To: s(r.to), Rel: t.str(r.rel), Span: unpackSpan(r.span),
			Grade: r.grade, Context: t.str(r.ctx)})
	}
	for _, m := range ff.mentions {
		var kinds []DeclKind
		for _, k := range l.lists[m.kinds] {
			kinds = append(kinds, DeclKind(k))
		}
		rel := t.str(m.rel)
		if rel == m.kind.kind().DefaultRel() {
			rel = ""
		}
		f.Mentions = append(f.Mentions, Mention{From: s(m.from), Kind: m.kind.kind(), Text: t.str(m.text), Rel: rel,
			Span: unpackSpan(m.span), Context: t.str(m.ctx), Scheme: t.str(m.scheme), DeclKinds: kinds,
			Disambiguator: t.str(m.dis), AnchorKind: t.str(m.anchor), Suffixes: l.lists[m.suffixes],
			Unique: m.unique, Literal: m.literal, Hidden: m.hidden})
	}
	for _, a := range ff.anchors {
		f.Anchors = append(f.Anchors, AnchorFact{From: s(a.from), Kind: t.str(a.kind), Name: t.str(a.name),
			Rel: t.str(a.rel), Grade: a.grade, Span: unpackSpan(a.span)})
	}
	return f
}

// LocalNodeID is the graph node id of local symbol "local <id>" in the file
// at path: "local <id> <path>". Local symbols are file-scoped, so the file is
// part of the node's identity.
func LocalNodeID(path, id string) string { return "local " + id + " " + path }

// ParseLocalNodeID reads a [LocalNodeID].
func ParseLocalNodeID(nodeID string) (path, id string, ok bool) {
	rest, ok := strings.CutPrefix(nodeID, "local ")
	if !ok {
		return "", "", false
	}
	id, path, ok = strings.Cut(rest, " ")
	if !ok || path == "" || !isSimple(id) {
		return "", "", false
	}
	return path, id, true
}

// flip records that candidate (a, b) appeared under key (d=+1) or
// disappeared (d=-1). Only a net change, once settled, marks the key: a file
// whose fragment is replaced by one declaring the same things moves nothing.
func (l *Linker) flip(key uint64, a, b uint32, d int32) {
	k := pendKey{key, a, b}
	if v := l.pending[k] + d; v == 0 {
		delete(l.pending, k)
	} else {
		l.pending[k] = v
	}
}

// settle marks every key with a net change since the last settle, and
// re-picks the winning declaration of every symbol whose declarations moved.
func (l *Linker) settle() {
	for s := range l.kindCheck {
		before := l.declKind.at(s)
		after := uint32(0)
		if d, _ := l.winner(&l.rd, s); d != nil {
			after = d.kind
			if before != 0 && before != after {
				l.changed[dep(depName, uint64(d.look))] = struct{}{}
				l.changed[dep(depQual, d.qual)] = struct{}{}
			}
		}
		l.declKind.set(s, after)
	}
	clear(l.kindCheck)
	for k := range l.pending {
		l.changed[k.k] = struct{}{}
	}
	clear(l.pending)
}

// declaring is every file declaring s, once per declaration.
func (l *Linker) declaring(s uint32) []uint32 {
	first := l.declFirst.at(s)
	if first == 0 {
		return nil
	}
	return append([]uint32{first}, l.declMore[s]...)
}

func (l *Linker) addDeclaring(s, p uint32, d int32) {
	if d > 0 {
		if l.declFirst.at(s) == 0 {
			l.declFirst.set(s, p)
		} else {
			l.declMore[s] = append(l.declMore[s], p)
		}
		return
	}
	if l.declFirst.at(s) == p {
		if more := l.declMore[s]; len(more) > 0 {
			l.declFirst.set(s, more[len(more)-1])
			l.declMore[s] = more[:len(more)-1]
			if len(more) == 1 {
				delete(l.declMore, s)
			}
		} else {
			l.declFirst.set(s, 0)
		}
		return
	}
	more := l.declMore[s]
	if i := slices.Index(more, p); i >= 0 {
		more = slices.Delete(more, i, i+1)
		if len(more) == 0 {
			delete(l.declMore, s)
		} else {
			l.declMore[s] = more
		}
	}
}

// winner is s's winning declaration, with its file's facts: the first in the
// file with the least path, as a graph built from scratch picks it.
func (l *Linker) winner(rd *factReader, s uint32) (*cdecl, *fileFacts) {
	best := uint32(0)
	for _, p := range l.declaring(s) {
		if best == 0 || strings.Compare(l.strs.str(p), l.strs.str(best)) < 0 {
			best = p
		}
	}
	fs := l.files[best]
	if fs == nil {
		return nil, nil
	}
	ff := rd.factsOf(fs)
	for i := range ff.decls {
		if ff.decls[i].sym == s {
			return &ff.decls[i], ff
		}
	}
	return nil, nil
}

func (l *Linker) declared(s uint32) bool { return s != 0 && l.declCount.at(s) > 0 }

func sign(d int32) int32 {
	if d > 0 {
		return 1
	}
	return -1
}

// contribute adds (d=+1) or removes (d=-1) a file's facts from the indices,
// marking every lookup key whose candidates changed. Its resolved edges are
// not facts: see [Linker.edgeRefs].
func (l *Linker) contribute(fs *fileState, ff *fileFacts, d int32) {
	for i := range ff.decls {
		dc := &ff.decls[i]
		before := l.declCount.at(dc.sym)
		after := l.declCount.add(dc.sym, d)
		l.addDeclaring(dc.sym, fs.path, d)
		l.kindCheck[dc.sym] = struct{}{}
		if (before > 0) != (after > 0) {
			l.flip(dep(depDeclared, uint64(dc.sym)), 0, 0, sign(d))
		}
		if dc.parent != 0 && l.toRefs.add(dc.parent, d) <= 0 {
			l.orphans[dc.parent] = l.epoch
		}
		if dc.local {
			continue
		}
		reach := reachOf(l.strs.str(dc.vis))
		if l.byName.bump(nameKey(dc.look, reach), dc.sym, d) {
			l.flip(dep(depName, uint64(dc.look)), dc.sym, dc.kind^uint32(reach)<<30, sign(d))
		}
		if reach == reachFile {
			// Which file declares it says who may name it: its move is a change of the name.
			l.flip(dep(depName, uint64(dc.look)), fs.path, 0, sign(d))
		}
		if l.byQual.bump(dc.qual, dc.sym, d) {
			l.flip(dep(depQual, dc.qual), dc.sym, dc.kind, sign(d))
		}
		if dc.parent != 0 && l.children.bump(pair(dc.parent, dc.leaf), dc.sym, d) {
			l.flip(dep(depMember, 0), dc.parent, dc.sym, sign(d))
		}
	}
	for _, r := range ff.refs {
		l.toRefs.add(r.to, d)
		if (r.rel == l.relInherits || r.rel == l.relImplements) && r.from != 0 {
			if l.supers.bump(uint64(r.from), r.to, d) {
				l.flip(dep(depMember, 0), r.from, r.to, sign(d))
			}
		}
	}
	for _, a := range ff.anchors {
		if a.id == 0 {
			continue
		}
		before := l.anchorCount.at(a.id)
		after := l.anchorCount.add(a.id, d)
		labels := l.anchorLabels[a.id]
		if labels == nil {
			labels = memberSet{}
			l.anchorLabels[a.id] = labels
		}
		if n := labels[a.label] + d; n <= 0 {
			delete(labels, a.label)
			if len(labels) == 0 {
				delete(l.anchorLabels, a.id)
			}
		} else {
			labels[a.label] = n
		}
		if (before > 0) != (after > 0) {
			l.flip(dep(depAnchor, uint64(a.id)), 0, 0, sign(d))
			l.flip(dep(depAnchorKind, uint64(a.kind)), a.id, 0, sign(d))
			l.byKind.bump(uint64(a.kind), a.id, sign(d))
		}
	}
}

func (l *Linker) edgeRefs(edges []cedge, d int32) {
	for _, e := range edges {
		l.toRefs.add(e.to, d)
	}
}

func (l *Linker) dropSupers(s [][2]uint32) {
	for _, x := range s {
		if l.supers.bump(uint64(x[0]), x[1], -1) {
			l.flip(dep(depMember, 0), x[0], x[1], -1)
		}
	}
}

func (l *Linker) setDeps(p uint32, old, now []uint64) {
	for _, k := range old {
		l.dependents.bump(k, p, -1)
	}
	for _, k := range now {
		l.dependents.bump(k, p, +1)
	}
}

// relativePath resolves link against the directory of fromFile; a leading '/'
// is the workspace root. A query or fragment is dropped.
func relativePath(fromFile, link string) string {
	p := link
	if i := strings.IndexAny(p, "#?"); i >= 0 {
		p = p[:i]
	}
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "/") {
		p = p[1:]
	} else {
		p = path.Join(path.Dir(fromFile), p)
	}
	p = path.Clean("/" + p)[1:]
	return p
}

// compaction is a base being built on another goroutine.
type compaction struct {
	epoch uint64
	done  chan struct{}
	mu    sync.Mutex
	g     *Graph
	err   error
}
