package graph

// SplitByFile is f as one fragment per file it lists, in the order of
// f.Files: each carries f's unit, tier, extractor and version and the facts
// on that file, with file indices renumbered to 0. A fragment of one file is
// returned as is. Every fact sits on one file, so the parts hold exactly f's
// facts; a consumer that refreshes files one at a time can then replace a
// compilation unit's facts file by file.
func (f *Fragment) SplitByFile() []*Fragment {
	if len(f.Files) == 1 {
		return []*Fragment{f}
	}
	out := make([]*Fragment, len(f.Files))
	for i, file := range f.Files {
		out[i] = &Fragment{Unit: f.Unit, Tier: f.Tier, Extractor: f.Extractor, Version: f.Version, Files: []File{file}}
	}
	in := func(i int) *Fragment {
		if i < 0 || i >= len(out) {
			return nil
		}
		return out[i]
	}
	for _, d := range f.Decls {
		if p := in(d.File); p != nil {
			d.File = 0
			p.Decls = append(p.Decls, d)
		}
	}
	for _, r := range f.Refs {
		if p := in(r.File); p != nil {
			r.File = 0
			p.Refs = append(p.Refs, r)
		}
	}
	for _, m := range f.Mentions {
		if p := in(m.File); p != nil {
			m.File = 0
			p.Mentions = append(p.Mentions, m)
		}
	}
	for _, a := range f.Anchors {
		if p := in(a.File); p != nil {
			a.File = 0
			p.Anchors = append(p.Anchors, a)
		}
	}
	return out
}
