package graphsvc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol/graphwire"
)

// Exact facts from build reports.
//
// A pack whose compiler type-checks can emit the exact facts of what it compiled as an output of
// the compile itself (report format protocol.ReportGraph): one fragment per source, paths
// relative to the member's directory. They cost the build little beyond the compile and are kept
// in a cache record of their own beside the action's (internal/pack: never laid into the output
// tree, never fetched with the action's outputs), so the graph's exact tier for that pack needs no
// pass of its own. The pipeline lists the reports of its plans' actions (Workspace.Reports) and
// names the record holding each one's last build (Workspace.ReportKey); every refresh reads the
// ones whose record changed through Workspace.OpenReport, which may fetch it from a remote cache (a refresh runs only for a
// question or a graph-active workspace: active.go), and lays the
// facts of each source whose content is the one the facts were read from into the linker as that
// pack's exact unit for the file.
//
// A source with such facts for its current content is not parsed by the syntactic extractors
// that read code (syntactic.ReadsCode) when the exact facts supersede everything they would give
// (syntactic.Supersedes: it names no package whose forms give anchors, which no type checker
// reports).
// When the facts go (the source changed, or a later report no longer covers it), the next
// refresh parses it. A report that cannot be opened (a failed compile wrote none, the record was
// evicted) leaves the facts read before in place:
// each still applies only while its file holds the content it was read from.
//
// Facts are of the build of the pack whose compile read them (Workspace.ExtractorBuild): after an
// update of the pack those another build made are dropped, and its report, found under its own build
// alone, is not read again. The members they were of are as those no build compiled: named, not
// complete, and compiled by the background build a question starts, which takes no cached compile
// without the facts (pack.RunOptions.GraphReports).
//
// What no report covers is said, never waited for in silence. A member no plan declared a report
// for, whose pack reports for a sibling (left out of every build's selection), is unplanned
// (View.Unplanned): named in the note and status, and compiled by the background build a question
// starts (internal/front). A file a passing compile read the directory of and left out (an
// exclude) and a file outside every member of a planned workspace are ones no build compiles
// (nobuild.go): read by a parser only, named, not against completeness.

// Report is one action's graph-fact report (protocol.ReportGraph).
type Report struct {
	// Action is the action that writes it: the report's identity across builds.
	Action string
	// Member is the member's id; Dir its directory (absolute), which the report's paths are
	// relative to.
	Member, Dir string
	// Pack is the pack that planned the action: the facts are that pack's exact tier.
	Pack string
	// Output is the name of the action's output holding the report.
	Output string
}

// reportRec is a report as the service last read it (persisted in the table).
type reportRec struct {
	Action string `json:"action"`
	Pack   string `json:"pack"`
	Dir    string `json:"dir"`
	Output string `json:"output"`
	// Key is the record the facts were read from ("" reads the report again).
	Key string `json:"key,omitempty"`
	// Build is the build of Pack that wrote the record read (Workspace.ExtractorBuild).
	Build string `json:"build,omitempty"`
	// Outdated: the facts read from it were another build's of the pack and went; no report of this
	// one was read since.
	Outdated bool `json:"outdated,omitempty"`
	// Written is when the record read was made (its compile ran).
	Written time.Time `json:"written,omitempty"`
	// Lines are the workspace paths its fragments cover, each with the digest of its line.
	Lines map[string]string `json:"lines,omitempty"`
	// Unasked are the workspace paths its fragments cover that the service does not track: what
	// the compile read that the walk left out.
	Unasked []string `json:"unasked,omitempty"`
}

// read reports whether facts of a build were read from the report.
func (r *reportRec) read() bool { return r.Key != "" }

// reportLine is one fragment of a report, as far as a refresh reads it before applying it.
type reportLine struct {
	index  int    // the line's position among the report's non-empty lines
	path   string // workspace-relative, slash-separated
	digest string // the content digest the facts were read from
	sum    string // the line's digest
}

// pendingReport is a report whose record changed since it was read: its lines, read in full again
// when they are applied.
type pendingReport struct {
	rec     *reportRec
	key     string // the record read
	build   string // the build of the pack that wrote it
	written time.Time
	open    func() (io.ReadCloser, error)
	lines   []reportLine // every line, by index
	apply   []bool       // by index: a line whose facts the linker does not hold yet
}

// scanReports opens every report the workspace lists or the service kept (one a later daemon was
// not told of again) whose record changed since it was read, and reads the heads of its lines (the path and digest of each fragment);
// remote lets OpenReport fetch a record this host lacks. It returns them, with the files they will
// hold exact facts for (path → digest), which the refresh then does not parse. Files that lose
// their facts are dropped from the linker here and marked for a parse. Caller holds st.mu.
func (st *wsState) scanReports(ctx context.Context, w Workspace) (pending []pendingReport, exactFor map[string]string) {
	if st.reports == nil {
		st.reports = map[string]*reportRec{}
	}
	for _, r := range w.Reports {
		dir, ok := st.relDir(r.Dir)
		if !ok {
			continue
		}
		key := r.Action + "\x00" + r.Output
		rec := st.reports[key]
		if rec == nil {
			rec = &reportRec{Action: r.Action, Output: r.Output}
			st.reports[key] = rec
		}
		if rec.Pack != r.Pack {
			st.covered = nil
		}
		rec.Pack, rec.Dir = r.Pack, dir
	}
	exactFor = map[string]string{}
	keys := make([]string, 0, len(st.reports))
	for k := range st.reports {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	builds, outdated := map[string]string{}, map[string]int{}
	for _, k := range keys {
		rec := st.reports[k]
		build, asked := builds[rec.Pack]
		if !asked && w.ExtractorBuild != nil {
			build = w.ExtractorBuild(rec.Pack)
			builds[rec.Pack] = build
		}
		if build != "" && build != rec.Build && (rec.read() || len(rec.Lines) > 0) {
			st.dropReport(rec)
			st.outdated = st.svc.cfg.Now()
			outdated[rec.Pack]++
		}
		if w.ReportKey == nil || w.OpenReport == nil {
			continue
		}
		want := w.ReportKey(rec.Action, rec.Output, build)
		if want == "" || want == rec.Key {
			continue
		}
		var written time.Time
		open := func() (io.ReadCloser, error) {
			rc, at, err := w.OpenReport(ctx, want)
			written = at
			return rc, err
		}
		lines, err := readReportHeads(open, rec.Dir)
		if err != nil {
			// Not here (a failed compile wrote none, the record went): the facts read before stay
			// while their files do not change.
			st.svc.log.Debug("graph: a fact report not read", "action", rec.Action, "key", want, "err", err)
			continue
		}
		covered := map[string]bool{}
		pr := pendingReport{rec: rec, key: want, build: build, written: written, open: open, lines: lines, apply: make([]bool, len(lines))}
		any := false
		for i, l := range lines {
			covered[l.path] = true
			exactFor[l.path] = l.digest
			// A line the linker already holds for the file's content is not read again.
			if rec.Lines[l.path] != l.sum || !st.holdsReport(rec.Pack, l.path, l.digest) {
				pr.apply[i], any = true, true
			}
		}
		var gone []string
		still := make(map[string]string, len(rec.Lines))
		for p, sum := range rec.Lines {
			if covered[p] {
				still[p] = sum
			} else {
				st.dropReportFacts(rec, p)
				gone = append(gone, p)
			}
		}
		if len(gone) > 0 {
			st.setLines(rec, still)
			// A source left the member's compile (JK-KYAHT).
			slices.Sort(gone)
			st.svc.log.Info("graph: a fact report no longer covers files", "action", rec.Action, "files", len(gone), "first", gone[0], "lines", len(lines))
		}
		if !any {
			rec.Key, rec.Written, rec.Build, rec.Outdated = want, written, build, false // the same facts (an action that ran again and wrote the same)
			continue
		}
		pending = append(pending, pr)
	}
	for p, n := range outdated {
		st.svc.log.Info("graph: another build of the pack made these facts: dropped", "root", st.root, "pack", p, "reports", n)
	}
	return pending, exactFor
}

// dropReport drops every fact rec gave: another build of its pack made them. Its files are as those
// no build compiled. Caller holds st.mu.
func (st *wsState) dropReport(rec *reportRec) {
	for p := range rec.Lines {
		st.dropReportFacts(rec, p)
		if f := st.files[p]; f != nil {
			f.Reported = false
		}
	}
	st.setLines(rec, nil)
	rec.Key, rec.Build, rec.Written, rec.Unasked, rec.Outdated = "", "", time.Time{}, nil, true
}

// relDir is the member directory dir (absolute) relative to the workspace root, slash-separated;
// false when it is outside the root.
func (st *wsState) relDir(dir string) (string, bool) {
	rel, ok := osfile.Below(st.root, dir)
	return filepath.ToSlash(rel), ok
}

// joinMember is the workspace path of a report's member-relative path p; false when it leaves the
// workspace (a generated source in the action's state, say).
func joinMember(dir, p string) (string, bool) {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return "", false
	}
	full := filepath.ToSlash(filepath.Clean(filepath.Join(filepath.FromSlash(dir), filepath.FromSlash(p))))
	if full == ".." || strings.HasPrefix(full, "../") || full == "." {
		return "", false
	}
	return full, true
}

// readReportHeads reads the path and digest of every fragment of the report open opens (member
// dir dir, workspace-relative), and each line's digest, holding no more than a line's head.
func readReportHeads(open func() (io.ReadCloser, error), dir string) ([]reportLine, error) {
	var out []reportLine
	err := streamLines(open, nil, func(i int, head []byte, sum [32]byte, _ []byte) error {
		var h struct {
			Files []struct {
				Path   string `json:"path"`
				Digest string `json:"digest"`
			} `json:"files"`
		}
		if err := headOf(head, &h); err != nil || len(h.Files) != 1 {
			return nil // a line not in this form is skipped (graphwire.Decode would refuse it too)
		}
		p, ok := joinMember(dir, h.Files[0].Path)
		if !ok {
			return nil
		}
		out = append(out, reportLine{index: i, path: p, digest: h.Files[0].Digest, sum: hex.EncodeToString(sum[:])})
		return nil
	})
	return out, err
}

// headMax bounds the head of a line streamLines keeps: the fields before a fragment's symbols.
const headMax = 16 << 10

// headOf decodes the fields before a fragment's symbols (unit, tier, extractor, version, files)
// from the head of its line: a writer of the canonical form puts them first.
func headOf(head []byte, into any) error {
	i := bytes.Index(head, []byte(`,"symbols":`))
	if i <= 0 {
		return json.Unmarshal(head, into) // a whole line without symbols, or not this form
	}
	return json.Unmarshal(append(head[:i:i], '}'), into)
}

// streamLines reads what open opens line by line without holding a line whole unless want(i)
// asks for it: f gets each non-empty line's index, its head (at most headMax bytes), its
// sha256, and the whole line when wanted (nil otherwise). A line ends at '\n'; a trailing '\r'
// and surrounding spaces are not part of it. A read that ends in error is an error (a blob that
// does not verify).
func streamLines(open func() (io.ReadCloser, error), want func(i int) bool, f func(i int, head []byte, sum [32]byte, full []byte) error) error {
	file, err := open()
	if err != nil {
		return err
	}
	defer file.Close()
	r := bufio.NewReaderSize(file, 64<<10)
	h := sha256.New()
	var head, full []byte
	i, started, keep := 0, false, false
	// Leading and trailing white space is dropped: a line is hashed from its first non-space
	// byte, and spaces are held back until a later byte shows they are inside it.
	var pending []byte
	flush := func() error {
		if !started {
			return nil
		}
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		var whole []byte
		if keep {
			whole = full
		}
		err := f(i, head, sum, whole)
		i++
		h.Reset()
		head, full, pending, started, keep = head[:0], full[:0], pending[:0], false, false
		return err
	}
	add := func(b []byte) {
		for len(b) > 0 {
			if !started {
				j := bytes.IndexFunc(b, func(r rune) bool { return r != ' ' && r != '\t' && r != '\r' })
				if j < 0 {
					return
				}
				b = b[j:]
				started = true
				keep = want != nil && want(i)
			}
			// Hold back trailing white space of this piece; emit what precedes it.
			k := len(bytes.TrimRight(b, " \t\r"))
			body, tail := b[:k], b[k:]
			if len(body) > 0 {
				put := func(x []byte) {
					h.Write(x)
					if len(head) < headMax {
						head = append(head, x[:min(len(x), headMax-len(head))]...)
					}
					if keep {
						full = append(full, x...)
					}
				}
				put(pending)
				pending = pending[:0]
				put(body)
			}
			pending = append(pending, tail...)
			return
		}
	}
	for {
		chunk, err := r.ReadSlice('\n')
		line := chunk
		end := len(line) > 0 && line[len(line)-1] == '\n'
		if end {
			line = line[:len(line)-1]
		}
		add(line)
		if end {
			if ferr := flush(); ferr != nil {
				return ferr
			}
		}
		switch {
		case err == nil, err == bufio.ErrBufferFull:
			continue
		case err == io.EOF:
			return flush()
		default:
			return err
		}
	}
}

// holdsReport reports whether file p's exact facts from pack were read from content digest.
// Caller holds st.mu.
func (st *wsState) holdsReport(pack, p, digest string) bool {
	f := st.files[p]
	if f == nil || f.Digest != digest {
		return false
	}
	unit := exactUnit(pack, p)
	return slices.ContainsFunc(f.Exact, func(r fragRef) bool { return r.Unit == unit && r.Digest == digest })
}

// applyReports lays the facts of the pending reports into the linker: only the lines scanReports
// found new are read whole and decoded. It reports whether facts changed. Caller holds st.mu,
// with the linker built.
func (st *wsState) applyReports(pending []pendingReport) bool {
	changed := false
	start, lines, put := time.Now(), 0, 0
	defer func() {
		st.svc.log.Info("graph: fact reports read", "root", st.root, "reports", len(pending), "lines", lines, "linked", put, "wall", time.Since(start))
	}()
	for _, pr := range pending {
		rec := pr.rec
		byIndex := map[int]reportLine{}
		next := map[string]string{}
		var unasked []string
		for i, l := range pr.lines {
			if st.files[l.path] == nil {
				// Compiled, not tracked: no facts to lay in (the project's ignore files may name
				// it: compiledIgnored).
				unasked = append(unasked, l.path)
				continue
			}
			if pr.apply[i] {
				byIndex[l.index] = l
			} else {
				next[l.path] = l.sum // held already
			}
		}
		stale := false
		// Lines are decoded and their blobs stored on every core (jk's tree: 3,366 lines took
		// 3.3 s of a 10 s first index on one); the linker takes them in report order here.
		type decoded struct {
			l    reportLine
			frag *graph.Fragment
			blob string
			err  error
		}
		err := pipeOrdered(readWindow(), func(emit func(func() decoded)) error {
			return streamLines(pr.open, func(i int) bool { _, ok := byIndex[i]; return ok }, func(i int, _ []byte, sum [32]byte, line []byte) error {
				l, ok := byIndex[i]
				if !ok {
					return nil
				}
				if hex.EncodeToString(sum[:]) != l.sum {
					stale = true // not what the scan read: read again next time
					return nil
				}
				line = slices.Clone(line)
				emit(func() decoded {
					frag, blob, err := st.decodeReportLine(rec.Pack, l, line)
					return decoded{l: l, frag: frag, blob: blob, err: err}
				})
				return nil
			})
		}, func(d decoded) {
			l := d.l
			f := st.files[l.path]
			if f == nil {
				return // not tracked
			}
			if f.Digest != l.digest {
				// Changed since the compile read it (an edit landing just after the build): the
				// syntactic facts stand, and the report still covers the file, so it counts as
				// changed since its build, not as a source no build compiles. The line is read
				// again while the file does not hold its facts (holdsReport). The file is marked
				// reported: a build reports it, and the claim must outlive this report, which the
				// next compile rewrites (the Java pack writes javac's facts whole and appends the
				// Kotlin and Groovy facts after them: a refresh between the two reads a report
				// without the file, and the file is still changed since its build, JK-KYAHT).
				next[l.path] = l.sum
				f.Reported = true
				return
			}
			lines++
			if d.err != nil {
				st.svc.log.Warn("graph: a fact report's fragment", "action", rec.Action, "path", l.path, "err", d.err)
			} else if st.putReportFrag(rec, f, l, d.frag, d.blob) {
				changed = true
				put++
			}
			if st.holdsReport(rec.Pack, l.path, l.digest) {
				next[l.path] = l.sum
			}
		})
		if err != nil {
			st.svc.log.Warn("graph: reading a fact report", "action", rec.Action, "key", pr.key, "err", err)
			continue
		}
		slices.Sort(unasked)
		st.setLines(rec, next)
		rec.Key, rec.Build, rec.Written, rec.Unasked, rec.Outdated = pr.key, pr.build, pr.written, unasked, false
		if stale {
			rec.Key = ""
		}
	}
	return changed
}

// decodeReportLine decodes one report line as the exact facts of file l.path and stores its
// blob. Safe on any goroutine.
func (st *wsState) decodeReportLine(pack string, l reportLine, line []byte) (*graph.Fragment, string, error) {
	frag, err := graphwire.Decode(line)
	if err == nil && (frag.Tier != graph.Exact || len(frag.Files) != 1) {
		err = fmt.Errorf("not one file's exact facts")
	}
	if err != nil {
		return nil, "", err
	}
	frag.Unit = exactUnit(pack, l.path)
	frag.Files[0].Path = l.path
	blob, err := st.svc.store(frag)
	if err != nil {
		return nil, "", fmt.Errorf("storing an exact fragment: %w", err)
	}
	return frag, blob, nil
}

// putReportFrag puts a decoded report line in the linker as rec's pack's exact unit for file f;
// it reports whether facts changed. Caller holds st.mu.
func (st *wsState) putReportFrag(rec *reportRec, f *fileRec, l reportLine, frag *graph.Fragment, blob string) bool {
	unit := frag.Unit
	idx := slices.IndexFunc(f.Exact, func(r fragRef) bool { return r.Pack == rec.Pack })
	if idx >= 0 && f.Exact[idx].Blob == blob && f.Exact[idx].Digest == f.Digest && f.Exact[idx].Unit == unit {
		return false
	}
	if idx >= 0 && f.Exact[idx].Unit != unit {
		st.linker.Remove(f.Exact[idx].Unit, graph.Exact)
		delete(st.units, f.Exact[idx].Unit)
	}
	st.units[unit] = blob
	if err := st.linker.Put(frag); err != nil {
		st.svc.log.Warn("graph: linking an exact fragment", "unit", unit, "err", err)
		delete(st.units, unit)
		return false
	}
	ref := fragRef{Unit: unit, Pack: rec.Pack, Digest: f.Digest, Blob: blob}
	if idx >= 0 {
		f.Exact[idx] = ref
	} else {
		f.Exact = append(f.Exact, ref)
	}
	f.Reported = true
	return true
}

// dropReportFacts removes the exact facts rec gave file p (its caller, the line), and marks p to be parsed again when its
// syntactic extractors skipped it for them. Caller holds st.mu.
func (st *wsState) dropReportFacts(rec *reportRec, p string) {
	f := st.files[p]
	if f == nil {
		return
	}
	unit := exactUnit(rec.Pack, p)
	i := slices.IndexFunc(f.Exact, func(r fragRef) bool { return r.Unit == unit })
	if i < 0 {
		return
	}
	if st.linker != nil {
		st.linker.Remove(unit, graph.Exact)
	}
	delete(st.units, unit)
	f.Exact = slices.Delete(f.Exact, i, i+1)
	if slices.ContainsFunc(f.Syn, func(r fragRef) bool { return r.Skipped }) {
		f.Syn = nil // its extractors did not read it: the refresh does now
	}
	st.ahead = true
}

// lostExact marks every file whose syntactic extractors skipped it for exact facts it no longer
// has (current for its content) to be parsed again. Caller holds st.mu.
func (st *wsState) lostExact() {
	for _, f := range st.files {
		if !slices.ContainsFunc(f.Syn, func(r fragRef) bool { return r.Skipped }) {
			continue
		}
		if !slices.ContainsFunc(f.Exact, func(r fragRef) bool { return r.Digest == f.Digest }) {
			f.Syn = nil
		}
	}
}

// skipForExact reports whether extractor x need not read src, a file's content that has exact
// facts: they supersede everything x would read there (syntactic.Supersedes; not the anchors a
// file's framework forms give).
func skipForExact(x graph.Extractor, src []byte) bool { return syntactic.Supersedes(x, src) }

// readsCode reports whether x reads source code: a file it reads is one a pack's compile reports.
func readsCode(x graph.Extractor) bool { return syntactic.ReadsCode(x) }

// reportMembers are the member directories some report covers: they have an exact tier.
func (st *wsState) reportMembers() map[string]bool {
	out := map[string]bool{}
	for _, r := range st.reports {
		if len(r.Lines) > 0 {
			out[r.Dir] = true
		}
	}
	return out
}

// coveredBy are the packs whose build reports cover file p (with whatever content), from an index
// of every report's lines kept until one changes. Caller holds st.mu.
func (st *wsState) coveredBy(p string) []string {
	if st.covered == nil {
		n := 0
		for _, r := range st.reports {
			n += len(r.Lines)
		}
		st.covered = make(map[string][]string, n)
		one := map[string][]string{} // the lone pack of most files, one slice for all of them
		for _, r := range st.reports {
			if one[r.Pack] == nil {
				one[r.Pack] = []string{r.Pack}
			}
			for q := range r.Lines {
				if have := st.covered[q]; have == nil {
					st.covered[q] = one[r.Pack]
				} else if !slices.Contains(have, r.Pack) {
					st.covered[q] = append(slices.Clip(have), r.Pack)
				}
			}
		}
	}
	return st.covered[p]
}

// setLines replaces the lines of report r. A report's lines are never changed in place: the table
// being written shares them (persistLater). Caller holds st.mu.
func (st *wsState) setLines(r *reportRec, lines map[string]string) { r.Lines, st.covered = lines, nil }

// reportState is the members with exact facts from build reports, and, per member, the code
// files of those members with no exact facts for their content (changed since the build read
// them, or never compiled). Caller holds st.mu.
func (st *wsState) reportState() (built map[string]bool, stale, never map[string][]string) {
	built = st.reportMembers()
	// A member whose every report was written and holds no line (its compile had no sources, as
	// a member of tests alone under skip-tests): its code files were never compiled either.
	empty := map[string]bool{}
	for _, r := range st.reports {
		if !built[r.Dir] {
			if _, seen := empty[r.Dir]; !seen {
				empty[r.Dir] = true
			}
			empty[r.Dir] = empty[r.Dir] && r.read()
		}
	}
	if len(built) == 0 && !slices.Contains(slices.Collect(maps.Values(empty)), true) {
		return built, nil, nil
	}
	noBuild := st.noBuildSet()
	for p, rec := range st.files {
		d := st.ws.memberOf(p)
		if !built[d] && !empty[d] || st.reg == nil || noBuild[p] {
			continue // no build compiles a file outside its member's source roots
		}
		code := slices.ContainsFunc(st.reg.For(p), readsCode)
		// A source only a compile reads (compiledonly.go) counts once a build gave it facts: then
		// an edit leaves it stale, and the fresh-facts step compiles it like any code file. One no
		// build ever reported (Scala's today) stays out: it is unread, not stale.
		if !code && !(slices.ContainsFunc(st.reg.For(p), isCompiledOnly) && (len(rec.Exact) > 0 || rec.Reported || len(st.coveredBy(p)) > 0)) {
			continue
		}
		if slices.ContainsFunc(rec.Exact, func(r fragRef) bool { return r.Digest == rec.Digest }) {
			continue
		}
		if stale == nil {
			stale = map[string][]string{}
		}
		stale[d] = append(stale[d], p)
		if len(rec.Exact) == 0 && !rec.Reported && len(st.coveredBy(p)) == 0 {
			if never == nil {
				never = map[string][]string{}
			}
			never[d] = append(never[d], p)
		}
	}
	for _, ps := range never {
		slices.Sort(ps)
	}
	return built, stale, never
}

// WithUncompiled has a first index on ctx (a refresh of a workspace with no graph yet) call
// early, as soon as it has read the workspace's fact reports and before it parses or links
// anything, with the members whose code files it expects View.Uncompiled to name (earlyUncompiled):
// on a large tree the index takes seconds (jk's Java tree: 8 s), and a compile of those members
// can run beside it. early runs with the workspace's lock held: it must not call the Service.
// Other refreshes do not call it.
func WithUncompiled(ctx context.Context, early func(root string, members []string)) context.Context {
	if early == nil {
		return ctx
	}
	return context.WithValue(ctx, uncompiledCtxKey{}, early)
}

type uncompiledCtxKey struct{}

func uncompiledHook(ctx context.Context) func(string, []string) {
	f, _ := ctx.Value(uncompiledCtxKey{}).(func(string, []string))
	return f
}

// earlyUncompiled are the members (sorted) of the walked code files no report covers (covered:
// scanReports' exactFor) in members whose reports were read: what View.Uncompiled will name, as
// far as a first index tells before its files are read, less those no build compiles by their
// roots. A file a compile left out (leftOut) still counts: that needs the file's record. Caller
// holds st.mu.
func (st *wsState) earlyUncompiled(all map[string]entry, covered map[string]string) []string {
	if st.reg == nil {
		return nil
	}
	read := map[string]bool{} // members with a report on disk: built
	for _, r := range st.reports {
		if r.read() || len(r.Lines) > 0 {
			read[r.Dir] = true
		}
	}
	for p := range covered {
		read[st.ws.memberOf(p)] = true
	}
	out := map[string]bool{}
	for p := range all {
		if _, ok := covered[p]; ok {
			continue
		}
		d := st.ws.memberOf(p)
		if !read[d] || out[d] || !slices.ContainsFunc(st.reg.For(p), readsCode) || st.noBuild(p) {
			continue
		}
		out[d] = true
	}
	return slices.Sorted(maps.Keys(out))
}

// unplanned is, by member, the code files of members no plan of this workspace declared a report
// for, though a pack of theirs reports exact facts for a sibling: members a build would give exact
// facts that none built yet (left out of every build's selection, as `jk build -m a,b` leaves the
// rest), and those of members whose every fact another build of their pack made (reportRec.Outdated).
// Files no build compiles and files with exact facts for their content are not listed.
// Caller holds st.mu.
func (st *wsState) unplanned() map[string][]string {
	if st.reg == nil || len(st.reports) == 0 {
		return nil
	}
	planned, reporting := map[string]bool{}, map[string]bool{}
	for _, r := range st.reports {
		planned[r.Dir] = true
		if len(r.Lines) > 0 {
			reporting[r.Pack] = true
		}
	}
	candidates := map[string]bool{}
	built := st.reportMembers()
	for _, r := range st.reports {
		if r.Outdated && !built[r.Dir] {
			candidates[r.Dir] = true
		}
	}
	for _, m := range st.ws.Members {
		d := cleanDir(m.Dir)
		if !planned[d] && slices.ContainsFunc(m.Packs, func(p string) bool { return reporting[p] }) {
			candidates[d] = true
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	var out map[string][]string
	noBuild := st.noBuildSet()
	for p, rec := range st.files {
		d := st.ws.memberOf(p)
		if !candidates[d] || noBuild[p] {
			continue
		}
		xs := st.reg.For(p)
		if !slices.ContainsFunc(xs, readsCode) && !slices.ContainsFunc(xs, isCompiledOnly) {
			continue
		}
		if slices.ContainsFunc(rec.Exact, func(r fragRef) bool { return r.Digest == rec.Digest }) {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		out[d] = append(out[d], p)
	}
	for _, ps := range out {
		slices.Sort(ps)
	}
	return out
}

// unwritten is, by member, the code files without exact facts of members whose plans declared
// reports that no build wrote (its compile failed, or has not run since it was planned). Files no
// build compiles are not listed. Caller holds st.mu.
func (st *wsState) unwritten() map[string][]string {
	if st.reg == nil || len(st.reports) == 0 {
		return nil
	}
	written := map[string]bool{}
	declared := map[string]bool{}
	for _, r := range st.reports {
		declared[r.Dir] = true
		if r.read() || len(r.Lines) > 0 || r.Outdated {
			written[r.Dir] = true // an outdated one is the unplanned's
		}
	}
	var out map[string][]string
	noBuild := st.noBuildSet()
	for p, rec := range st.files {
		d := st.ws.memberOf(p)
		if !declared[d] || written[d] || noBuild[p] {
			continue
		}
		xs := st.reg.For(p)
		if !slices.ContainsFunc(xs, readsCode) && !slices.ContainsFunc(xs, isCompiledOnly) {
			continue
		}
		if slices.ContainsFunc(rec.Exact, func(r fragRef) bool { return r.Digest == rec.Digest }) {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		out[d] = append(out[d], p)
	}
	for _, ps := range out {
		slices.Sort(ps)
	}
	return out
}

// unwrittenNote says which members' builds wrote no facts.
func unwrittenNote(unwritten map[string][]string) string {
	dirs := slices.Sorted(maps.Keys(unwritten))
	n := 0
	for _, ps := range unwritten {
		n += len(ps)
	}
	list := strings.Join(dirs, ", ")
	if len(dirs) > 3 {
		list = strings.Join(dirs[:3], ", ") + fmt.Sprintf(", … (%d members)", len(dirs))
	}
	return fmt.Sprintf("%d file%s of member%s %s, whose build wrote no facts (it failed, or has not run since it was planned), answer%s from syntactic facts",
		n, plural(n), plural(len(dirs)), list, map[bool]string{true: "s", false: ""}[n == 1])
}

// unplannedNote says which members no build compiled yet answer from syntactic facts.
func unplannedNote(unplanned map[string][]string) string {
	dirs := slices.Sorted(maps.Keys(unplanned))
	n := 0
	for _, ps := range unplanned {
		n += len(ps)
	}
	list := strings.Join(dirs, ", ")
	if len(dirs) > 3 {
		list = strings.Join(dirs[:3], ", ") + fmt.Sprintf(", … (%d members)", len(dirs))
	}
	return fmt.Sprintf("%d file%s of member%s %s, which this jk has not compiled yet, answer%s from syntactic facts until a build of %s",
		n, plural(n), plural(len(dirs)), list, map[bool]string{true: "s", false: ""}[n == 1], map[bool]string{true: "it", false: "them"}[len(dirs) == 1])
}

// staleNote says which built members have code files answering from syntactic facts.
func staleNote(stale map[string][]string) string {
	dirs := make([]string, 0, len(stale))
	n, first := 0, ""
	for d, ps := range stale {
		dirs = append(dirs, d)
		n += len(ps)
		for _, p := range ps {
			if first == "" || p < first {
				first = p
			}
		}
	}
	slices.Sort(dirs)
	return fmt.Sprintf("%d file%s of member%s %s changed since %s last build or did not compile (first: %s); %s answer%s from syntactic facts until the next build",
		n, plural(n), plural(len(dirs)), strings.Join(dirs, ", "), map[bool]string{true: "its", false: "their"}[len(dirs) == 1], first,
		map[bool]string{true: "it", false: "they"}[n == 1], map[bool]string{true: "s", false: ""}[n == 1])
}
