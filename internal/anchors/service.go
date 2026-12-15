package anchors

import (
	"crypto/sha256"
	"encoding/hex"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
)

// Service keeps the stale record of every workspace the graph service refreshes, persisted under
// its state directory (anchors/<hash of the root>.json) so a restarted daemon still names the
// places an earlier edit left.
type Service struct {
	dir string
	// Overlaps tells sessions editing the same files or anchors about each other.
	Overlaps Overlaps

	mu   sync.Mutex
	recs map[string]*Record
}

// NewService keeps records under stateDir/anchors.
func NewService(stateDir string) *Service {
	return &Service{dir: filepath.Join(stateDir, "anchors"), recs: map[string]*Record{}}
}

func (s *Service) path(root string) string {
	h := sha256.Sum256([]byte(root))
	return filepath.Join(s.dir, hex.EncodeToString(h[:8])+".json")
}

// record is root's record, read from disk the first time; caller holds mu.
func (s *Service) record(root string) *Record {
	r := s.recs[root]
	if r == nil {
		r = &Record{}
		if b, err := os.ReadFile(s.path(root)); err == nil {
			_ = r.Unmarshal(b)
		}
		s.recs[root] = r
	}
	return r
}

// OnRefresh folds one graph refresh of root into its record (the graph service's hook). A first
// index (before nil) has nothing to compare and changes nothing.
func (s *Service) OnRefresh(root string, before, after *graph.Graph, changed []string) {
	if before == nil || after == nil {
		return
	}
	s.Overlaps.Changed(root, changed)
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.record(root)
	had := len(r.Places)
	r.Update(before, after, changed, func(p string) ([]byte, error) {
		return os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	})
	if had == 0 && len(r.Places) == 0 {
		return
	}
	if b, err := r.Marshal(); err == nil {
		if os.MkdirAll(s.dir, 0o700) == nil {
			// Whole or not at all: another daemon of the home may write the same record.
			_ = cas.WriteFileAtomic(s.path(root), b, 0o600)
		}
	}
}

// Places is root's stale places now.
func (s *Service) Places(root string) []Place {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.record(root).Places)
}

// Tail is the lines a passing verdict in root ends with (see Tail), in form; "" when none must
// change.
func (s *Service) Tail(root string, form callform.Form) string { return Tail(s.Places(root), form) }

// ForFile is what a file's usages lead with: the places the last edit of file left under an old
// name, as the verdict's lines in form; "" when it left none.
func (s *Service) ForFile(root, file string, form callform.Form) string {
	file = strings.TrimPrefix(filepath.ToSlash(file), "./")
	var mine []Place
	for _, p := range s.Places(root) {
		if p.Edited == file {
			mine = append(mine, p)
		}
	}
	return Tail(mine, form)
}

// Markdown is the results file's section for the lines, or "".
func Markdown(tail string) string {
	if tail == "" {
		return ""
	}
	lines := strings.Split(strings.TrimRight(tail, "\n"), "\n")
	var sb strings.Builder
	sb.WriteString("## " + strings.TrimSuffix(lines[0], ":") + "\n\n")
	for _, l := range lines[1:] {
		sb.WriteString("- " + strings.TrimSpace(l) + "\n")
	}
	return sb.String()
}
