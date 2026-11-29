package workspace

import (
	"fmt"
	"path"
	"strings"
)

// Candidate is one selectable member: its id and every alias a selector may name it by, in a
// fixed order (path, last path segment, name, name without the workspace's prefix) so messages
// are deterministic.
type Candidate struct {
	ID      string
	Aliases []string
}

// Candidates is the default alias set: each member's id, its last segment, its name, and its name
// without a leading "<root name>-" (jk-engine answers to engine in a workspace named jk). The
// root member also answers to "." and its directory's name.
func (w *Workspace) Candidates() []Candidate {
	prefix := ""
	if w.Manifest != nil && w.Manifest.Name != "" {
		prefix = w.Manifest.Name + "-"
	}
	out := make([]Candidate, 0, len(w.members))
	for _, m := range w.members {
		var al []string
		add := func(s string) {
			if s == "" {
				return
			}
			for _, a := range al {
				if a == s {
					return
				}
			}
			al = append(al, s)
		}
		if m.ID == "." {
			add(".")
		} else {
			add(m.ID)
			add(path.Base(m.ID))
		}
		add(m.Name)
		if prefix != "" && len(m.Name) > len(prefix) && strings.EqualFold(m.Name[:len(prefix)], prefix) {
			add(m.Name[len(prefix):])
		}
		if m.ID == "." {
			add(path.Base(strings.ReplaceAll(w.Root, `\`, "/")))
		}
		out = append(out, Candidate{ID: m.ID, Aliases: al})
	}
	return out
}

// Select resolves a member selector (the -m argument) against the default candidates. See
// SelectFrom.
func (w *Workspace) Select(spec string) ([]string, error) { return SelectFrom(w.Candidates(), spec) }

// SelectFrom resolves a selector to member ids, in the order the tokens first name them.
//
// Grammar: tokens separated by commas outside braces; {a,b} expands (nested and repeated braces
// too: libs/{core,util}); a leading ":" is dropped and other ":" become "/" (:server:engine is
// server/engine); "\" is "/"; a leading "./" and a trailing "/" are dropped. A token with * or ?
// is a glob over every alias; any other token matches an alias exactly. Matching ignores case. A
// literal token that names several members is ambiguous; only globs and braces fan out.
func SelectFrom(cands []Candidate, spec string) ([]string, error) {
	tokens := ExpandSpec(spec)
	if len(tokens) == 0 {
		return nil, fmt.Errorf("--members is empty")
	}
	var out []string
	seen := map[string]bool{}
	for _, tok := range tokens {
		t := NormalizeToken(tok)
		if t == "" {
			continue
		}
		var hits []string
		glob := strings.ContainsAny(t, "*?")
		for _, c := range cands {
			for _, a := range c.Aliases {
				if glob && globFold(t, a) || !glob && strings.EqualFold(a, t) {
					hits = append(hits, c.ID)
					break
				}
			}
		}
		if len(hits) == 0 {
			return nil, fmt.Errorf("no member matched `%s` (known: %s)", tok, knownLabels(cands))
		}
		if !glob && len(hits) > 1 {
			return nil, fmt.Errorf("`%s` is ambiguous: %s; use the full path", tok, strings.Join(hits, ", "))
		}
		for _, h := range hits {
			if !seen[h] {
				seen[h] = true
				out = append(out, h)
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no members matched --members=%s", spec)
	}
	return out, nil
}

// knownLabels lists the candidates as "path (name)" where the first alias that is neither the path
// nor its last segment differs.
func knownLabels(cands []Candidate) string {
	labels := make([]string, 0, len(cands))
	for _, c := range cands {
		label := c.ID
		for _, a := range c.Aliases {
			if a != c.ID && a != path.Base(c.ID) && a != "." {
				label = c.ID + " (" + a + ")"
				break
			}
		}
		labels = append(labels, label)
	}
	return strings.Join(labels, ", ")
}

// ExpandSpec splits a selector on commas outside braces and expands braces.
func ExpandSpec(spec string) []string {
	var out []string
	for _, part := range splitOutsideBraces(strings.TrimSpace(spec)) {
		out = append(out, expandBraces(strings.TrimSpace(part))...)
	}
	return out
}

func splitOutsideBraces(s string) []string {
	var out []string
	var cur strings.Builder
	depth := 0
	for _, c := range s {
		switch c {
		case '{':
			depth++
		case '}':
			depth = max(0, depth-1)
		}
		if c == ',' && depth == 0 {
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteRune(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// expandBraces expands the first {…} group (matching nested braces) and recurses.
func expandBraces(s string) []string {
	open := strings.IndexByte(s, '{')
	if open < 0 {
		return []string{s}
	}
	depth, end := 0, -1
	for i := open; i < len(s); i++ {
		if s[i] == '{' {
			depth++
		} else if s[i] == '}' {
			depth--
			if depth == 0 {
				end = i
				break
			}
		}
	}
	if end < 0 {
		return []string{s}
	}
	prefix, body, suffix := s[:open], s[open+1:end], s[end+1:]
	var out []string
	depth, from := 0, 0
	for i := 0; i <= len(body); i++ {
		if i < len(body) {
			switch body[i] {
			case '{':
				depth++
				continue
			case '}':
				depth--
				continue
			case ',':
				if depth > 0 {
					continue
				}
			default:
				continue
			}
		}
		out = append(out, expandBraces(prefix+strings.TrimSpace(body[from:i])+suffix)...)
		from = i + 1
	}
	return out
}

// NormalizeToken puts a selector token in path form: "\" to "/", a leading ":" dropped and other
// ":" to "/", a leading "./" and a trailing "/" dropped.
func NormalizeToken(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	s = strings.TrimLeft(s, ":")
	s = strings.ReplaceAll(s, ":", "/")
	for strings.HasPrefix(s, "./") {
		s = s[2:]
	}
	return strings.TrimSuffix(s, "/")
}

// globFold matches a selector glob (* any run, ? one character; no other metacharacters) against
// s, ignoring case.
func globFold(pattern, s string) bool {
	p, t := []rune(strings.ToLower(pattern)), []rune(strings.ToLower(s))
	var match func(i, j int) bool
	match = func(i, j int) bool {
		for i < len(p) {
			switch p[i] {
			case '*':
				for k := j; k <= len(t); k++ {
					if match(i+1, k) {
						return true
					}
				}
				return false
			case '?':
				if j >= len(t) {
					return false
				}
			default:
				if j >= len(t) || p[i] != t[j] {
					return false
				}
			}
			i++
			j++
		}
		return j == len(t)
	}
	return match(0, 0)
}
