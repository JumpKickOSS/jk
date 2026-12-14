package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"hash/maphash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// A run's test results go to disk as they arrive, so a suite of millions of cases costs jkd a
// few bytes per case, not its results (guava's 1.7 million cases held whole took jkd to 10 GiB).
// The cases a report shows stay whole in the accumulator: failed and aborted ones, and those that
// passed on a later attempt. Every other case, and every nested container that failed nothing and
// took no time worth a mention, is appended to a spill file in the run directory, in its
// tests.jsonl line, and leaves behind a 16-byte entry: its key's hash, its duration, its outermost
// container and its outcome. When the run settles the spill becomes tests.jsonl (a case reported
// twice keeps its last report, as the accumulator always did), the counts come from the entries,
// and the test history is merged from the entries and the spill, line by line.
//
//	<run>/tests.cases.part       passed and skipped cases, one tests.jsonl line each, in order
//	<run>/tests.containers.part  the nested containers not kept, likewise
//
// Both are gone once tests.jsonl is written. A daemon that died mid-run leaves them for recovery,
// which reads the cases back (the details transcript holds no passed case) and replays the
// containers from the transcript.
const (
	casesSpillFile      = "tests.cases.part"
	containersSpillFile = "tests.containers.part"
)

// maxSlowKept is how many of the slowest spilled cases stay whole for the results file's
// slowest-tests table (it shows slowTop).
const maxSlowKept = 32

// spillEntry is one spilled case or container.
type spillEntry struct {
	h    uint64 // the hash of its history key
	ms   uint32 // its duration
	meta uint32 // its outermost container's index (metaOuter bits), metaSkipped, metaReplayed
}

const (
	metaOuter    = 1<<28 - 1
	metaSkipped  = 1 << 28
	metaReplayed = 1 << 29
	chunkBits    = 16
	chunkLen     = 1 << chunkBits
)

// entries is a growing list of spill entries in chunks, so it never copies itself to grow.
type entries struct {
	chunks [][]spillEntry
	n      int
}

func (e *entries) add(x spillEntry) {
	if e.n%chunkLen == 0 {
		e.chunks = append(e.chunks, make([]spillEntry, 0, chunkLen))
	}
	last := &e.chunks[len(e.chunks)-1]
	*last = append(*last, x)
	e.n++
}

func (e *entries) at(i int) *spillEntry { return &e.chunks[i>>chunkBits][i&(chunkLen-1)] }

// index is entries sorted by hash (then position), and the positions dropped or seen.
type index struct {
	e       *entries
	order   []uint32
	dropped []uint64 // bitset by position
	seen    []uint64
}

func newIndex(e *entries) *index {
	x := &index{e: e, order: make([]uint32, e.n), dropped: make([]uint64, (e.n+63)/64), seen: make([]uint64, (e.n+63)/64)}
	for i := range x.order {
		x.order[i] = uint32(i)
	}
	sort.Slice(x.order, func(a, b int) bool {
		ha, hb := e.at(int(x.order[a])).h, e.at(int(x.order[b])).h
		if ha != hb {
			return ha < hb
		}
		return x.order[a] < x.order[b]
	})
	// A key reported twice keeps its last report.
	for i := 0; i+1 < len(x.order); i++ {
		if e.at(int(x.order[i])).h == e.at(int(x.order[i+1])).h {
			setBit(x.dropped, int(x.order[i]))
		}
	}
	return x
}

func setBit(b []uint64, i int)        { b[i>>6] |= 1 << (i & 63) }
func bit(b []uint64, i int) bool      { return b[i>>6]&(1<<(i&63)) != 0 }
func (x *index) isDropped(i int) bool { return bit(x.dropped, i) }

// find is the position of the entry (not dropped) with hash h.
func (x *index) find(h uint64) (int, bool) {
	i := sort.Search(len(x.order), func(i int) bool { return x.e.at(int(x.order[i])).h >= h })
	for ; i < len(x.order) && x.e.at(int(x.order[i])).h == h; i++ {
		if p := int(x.order[i]); !x.isDropped(p) {
			return p, true
		}
	}
	return 0, false
}

// drop drops every entry with hash h: a case kept whole has the last word.
func (x *index) drop(h uint64) bool {
	i := sort.Search(len(x.order), func(i int) bool { return x.e.at(int(x.order[i])).h >= h })
	any := false
	for ; i < len(x.order) && x.e.at(int(x.order[i])).h == h; i++ {
		if !x.isDropped(int(x.order[i])) {
			setBit(x.dropped, int(x.order[i]))
			any = true
		}
	}
	return any
}

// spillWriter appends tests.jsonl lines to one spill file.
type spillWriter struct {
	path string
	f    *os.File
	w    *bufio.Writer
}

func openSpill(path string, trunc bool) (*spillWriter, error) {
	flag := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if trunc {
		flag |= os.O_TRUNC
	}
	f, err := osfile.OpenFile(path, flag, 0o600)
	if err != nil {
		return nil, err
	}
	return &spillWriter{path: path, f: f, w: bufio.NewWriterSize(f, 256<<10)}, nil
}

func (s *spillWriter) line(kind string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.w.WriteString(`{"kind":"` + kind + `",`)
	s.w.Write(b[1:])
	return s.w.WriteByte('\n')
}

func (s *spillWriter) close() error {
	if s == nil || s.f == nil {
		return nil
	}
	err := s.w.Flush()
	if cerr := s.f.Close(); err == nil {
		err = cerr
	}
	s.f = nil
	return err
}

// outerRef is an outermost container of the run.
type outerRef struct {
	member    string
	container []string
}

// spill is a run's spilled test results.
type spill struct {
	dir   string
	seed  maphash.Seed
	cases *spillWriter
	conts *spillWriter

	caseEntries entries
	contEntries entries
	outers      []outerRef
	outerIdx    map[string]uint32
	slow        []CaseRecord

	// Set when the run settles.
	caseIdx, contIdx *index
	err              error
}

func newSpill(dir string, recovering bool) (*spill, error) {
	s := &spill{dir: dir, seed: maphash.MakeSeed(), outerIdx: map[string]uint32{}}
	if recovering {
		s.load()
	}
	var err error
	if s.cases, err = openSpill(filepath.Join(dir, casesSpillFile), false); err != nil {
		return nil, err
	}
	// The containers come back from the details transcript: what a dead daemon spilled goes.
	if s.conts, err = openSpill(filepath.Join(dir, containersSpillFile), true); err != nil {
		s.cases.close()
		return nil, err
	}
	return s, nil
}

// flush writes what the spill files buffer.
func (s *spill) flush() {
	for _, w := range []*spillWriter{s.cases, s.conts} {
		if w != nil && w.f != nil {
			s.fail(w.w.Flush())
		}
	}
}

func (s *spill) fail(err error) {
	if err != nil && s.err == nil {
		s.err = err
	}
}

func (s *spill) hash(key string) uint64 { return maphash.String(s.seed, key) }

// outer is the index of member's outermost container of c, made on first sight: the order of the
// counts is the order the containers first reported.
func (s *spill) outer(member string, c []string) uint32 {
	c = outermost(c)
	k := member + "\x00" + joinKey(c)
	if i, ok := s.outerIdx[k]; ok {
		return i
	}
	i := uint32(len(s.outers))
	s.outers = append(s.outers, outerRef{member: member, container: slices.Clone(c)})
	s.outerIdx[k] = i
	return i
}

func joinKey(c []string) string {
	var b bytes.Buffer
	for i, s := range c {
		if i > 0 {
			b.WriteByte(0x1f)
		}
		b.WriteString(s)
	}
	return b.String()
}

func clampMs(ms int64) uint32 { return uint32(min(max(ms, 0), 1<<32-1)) }

// addCase spills a passed or skipped case whose history key is key.
func (s *spill) addCase(key string, c CaseRecord) {
	meta := s.outer(c.Member, c.Result.Test.Container)
	if c.Result.Outcome == protocol.TestSkipped {
		meta |= metaSkipped
	}
	if c.Result.ReplayedFrom != 0 {
		meta |= metaReplayed
	}
	s.caseEntries.add(spillEntry{h: s.hash(key), ms: clampMs(c.Result.DurationMs), meta: meta})
	s.fail(s.cases.line("case", c))
	if c.Result.ReplayedFrom == 0 && c.Result.DurationMs >= slowMs {
		s.keepSlow(c)
	}
}

func (s *spill) keepSlow(c CaseRecord) {
	c.Result.Output, c.Result.Stack = "", ""
	s.slow = append(s.slow, c)
	if len(s.slow) >= 2*maxSlowKept {
		sort.SliceStable(s.slow, func(a, b int) bool { return s.slow[a].Result.DurationMs > s.slow[b].Result.DurationMs })
		s.slow = slices.Clip(s.slow[:maxSlowKept])
	}
}

// spillsContainer says whether a container need not stay whole: a nested one that failed
// nothing, took no time worth a mention and carries nothing a report shows.
func spillsContainer(r protocol.TestContainerResult) bool {
	return len(r.Container) > 1 && r.Failed == 0 && len(r.Slow) == 0 && r.DurationMs < slowMs && !r.PassedOnRerun && r.Tier == ""
}

// addContainer spills a container spillsContainer allows.
func (s *spill) addContainer(c ContainerRecord) {
	var meta uint32
	if c.Result.Tests > 0 && c.Result.Skipped == c.Result.Tests {
		meta |= metaSkipped
	}
	if c.Result.ReplayedFrom != 0 {
		meta |= metaReplayed
	}
	s.contEntries.add(spillEntry{h: s.hash(historyKey(c.Member, protocol.TestID{Container: c.Result.Container})), ms: clampMs(c.Result.DurationMs), meta: meta})
	s.fail(s.conts.line("container", c))
}

// settle closes the spill files and indexes the entries; keptKeys are the history keys of the
// cases kept whole, which win over a spilled report of the same case.
func (s *spill) settle(keptKeys []string) {
	s.fail(s.cases.close())
	s.fail(s.conts.close())
	s.caseIdx = newIndex(&s.caseEntries)
	s.contIdx = newIndex(&s.contEntries)
	for _, k := range keptKeys {
		s.caseIdx.drop(s.hash(k))
	}
	sort.SliceStable(s.slow, func(a, b int) bool { return s.slow[a].Result.DurationMs > s.slow[b].Result.DurationMs })
	if len(s.slow) > maxSlowKept {
		s.slow = s.slow[:maxSlowKept]
	}
	// A slow case reported again (and dropped) is not shown twice.
	slow := s.slow[:0]
	for _, c := range s.slow {
		if !keptHas(keptKeys, c) {
			slow = append(slow, c)
		}
	}
	s.slow = slow
}

func keptHas(keys []string, c CaseRecord) bool {
	k := c.Member + "\x00" + testKey(c.Result.Test)
	return slices.Contains(keys, k)
}

// count adds the spilled cases (those kept) to c, in the order their containers first reported.
func (s *spill) count(c *counter) {
	ccs := make([]*containerCount, len(s.outers))
	for i, o := range s.outers {
		ccs[i] = c.get(o.member, o.container)
	}
	for i := 0; i < s.caseEntries.n; i++ {
		if s.caseIdx.isDropped(i) {
			continue
		}
		e := s.caseEntries.at(i)
		cc := ccs[e.meta&metaOuter]
		cc.cases = true
		cc.total++
		if e.meta&metaSkipped != 0 {
			cc.skip++
		} else {
			cc.pass++
		}
		if e.meta&metaReplayed != 0 {
			cc.replayed++
		}
		cc.ms += int64(e.ms)
	}
}

// eachLine streams one spill file's lines with their positions, skipping those dropped.
func eachSpillLine(path string, idx *index, fn func(pos int, line []byte) error) error {
	f, err := osfile.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 256<<10)
	for pos := 0; ; pos++ {
		line, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			long := append([]byte(nil), line...)
			for err == bufio.ErrBufferFull {
				line, err = r.ReadSlice('\n')
				long = append(long, line...)
			}
			line = long
		}
		if len(line) > 0 && (idx == nil || pos >= idx.e.n || !idx.isDropped(pos)) {
			if ferr := fn(pos, line); ferr != nil {
				return ferr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// writeTests writes tests.jsonl: the spilled cases (each case once), the cases kept whole, the
// spilled containers and those kept, and removes the spill.
func (s *spill) writeTests(path string, kept []CaseRecord, containers []ContainerRecord) error {
	if s.err != nil {
		return s.err
	}
	tmp := path + ".tmp"
	f, err := osfile.Create(tmp)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(f, 256<<10)
	err = eachSpillLine(filepath.Join(s.dir, casesSpillFile), s.caseIdx, func(_ int, line []byte) error {
		_, err := w.Write(line)
		return err
	})
	out := &spillWriter{w: w}
	for i := range kept {
		if err == nil {
			err = out.line("case", kept[i])
		}
	}
	if err == nil {
		err = eachSpillLine(filepath.Join(s.dir, containersSpillFile), nil, func(_ int, line []byte) error {
			_, err := w.Write(line)
			return err
		})
	}
	for i := range containers {
		if err == nil {
			err = out.line("container", containers[i])
		}
	}
	if err == nil {
		err = w.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = osfile.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	s.remove()
	return nil
}

func (s *spill) remove() {
	_ = os.Remove(filepath.Join(s.dir, casesSpillFile))
	_ = os.Remove(filepath.Join(s.dir, containersSpillFile))
}

// load reads back what a daemon that died spilled of its cases, cutting a torn last line.
func (s *spill) load() {
	path := filepath.Join(s.dir, casesSpillFile)
	var good int64
	_ = eachSpillLine(path, nil, func(_ int, line []byte) error {
		if line[len(line)-1] != '\n' {
			return io.EOF
		}
		var c CaseRecord
		if json.Unmarshal(line, &c) != nil {
			return io.EOF
		}
		good += int64(len(line))
		meta := s.outer(c.Member, c.Result.Test.Container)
		if c.Result.Outcome == protocol.TestSkipped {
			meta |= metaSkipped
		}
		if c.Result.ReplayedFrom != 0 {
			meta |= metaReplayed
		}
		s.caseEntries.add(spillEntry{h: s.hash(c.Member + "\x00" + testKey(c.Result.Test)), ms: clampMs(c.Result.DurationMs), meta: meta})
		if c.Result.ReplayedFrom == 0 && c.Result.DurationMs >= slowMs {
			s.keepSlow(c)
		}
		return nil
	})
	if fi, err := os.Stat(path); err == nil && fi.Size() > good {
		_ = os.Truncate(path, good)
	}
}

// historyMark is the mark a spilled entry leaves in its test's history, and whether it is timed;
// ok is false for a replayed one (its outcome is an earlier run's, already in the history).
// marksHistory reports whether some spilled case or container gives the history a mark (one
// that was not replayed).
func (sp *spill) marksHistory() bool {
	if sp == nil {
		return false
	}
	for _, es := range []*entries{&sp.caseEntries, &sp.contEntries} {
		for i := 0; i < es.n; i++ {
			if _, _, ok := historyMark(es.at(i)); ok {
				return true
			}
		}
	}
	return false
}

func historyMark(e *spillEntry) (mark byte, timed, ok bool) {
	if e.meta&metaReplayed != 0 {
		return 0, false, false
	}
	if e.meta&metaSkipped != 0 {
		return MarkSkipped, false, true
	}
	return MarkPassed, true, true
}

// scanValue is the end (exclusive) of the JSON value starting at b[i]: a string, or an object or
// array (balanced, strings skipped); -1 when b holds none whole.
func scanValue(b []byte, i int) int {
	if i >= len(b) {
		return -1
	}
	if b[i] == '"' {
		for j := i + 1; j < len(b); j++ {
			switch b[j] {
			case '\\':
				j++
			case '"':
				return j + 1
			}
		}
		return -1
	}
	if b[i] != '{' && b[i] != '[' {
		return -1
	}
	depth := 0
	for j := i; j < len(b); j++ {
		switch b[j] {
		case '"':
			end := scanValue(b, j)
			if end < 0 {
				return -1
			}
			j = end - 1
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				return j + 1
			}
		}
	}
	return -1
}

// spillIdentity is the member and test (as JSON) of a spill line the spill wrote: a case's
// {"kind":"case","member":M,…,"result":{"test":T,…}} or a container's
// {"kind":"container","member":M,…,"result":{"container":C,…}} (T is then {"container":C}). ok
// is false for any other shape.
func spillIdentity(line []byte) (member, test []byte, ok bool) {
	var kind string
	switch {
	case bytes.HasPrefix(line, []byte(`{"kind":"case","member":`)):
		kind = "case"
	case bytes.HasPrefix(line, []byte(`{"kind":"container","member":`)):
		kind = "container"
	default:
		return nil, nil, false
	}
	i := len(`{"kind":"","member":`) + len(kind)
	end := scanValue(line, i)
	if end < 0 {
		return nil, nil, false
	}
	member = line[i:end]
	if kind == "case" {
		k := bytes.Index(line[end:], []byte(`"result":{"test":`))
		if k < 0 {
			return nil, nil, false
		}
		i = end + k + len(`"result":{"test":`)
		if end = scanValue(line, i); end < 0 {
			return nil, nil, false
		}
		return member, line[i:end], true
	}
	k := bytes.Index(line[end:], []byte(`"result":{"container":`))
	if k < 0 {
		return nil, nil, false
	}
	i = end + k + len(`"result":{"container":`)
	if end = scanValue(line, i); end < 0 {
		return nil, nil, false
	}
	t := make([]byte, 0, len(line[i:end])+14)
	t = append(append(append(t, `{"container":`...), line[i:end]...), '}')
	return member, t, true
}
