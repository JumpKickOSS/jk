package packsdk

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// Value is the key item name with the value v.
func Value(name, v string) protocol.KeyItem { return protocol.KeyItem{Name: name, Value: &v} }

// Skips reports whether the request drops the steps of kind (BuildRequest.SkipKinds: a kind, or a
// pattern of kinds). A pack whose one step both builds and tests runs it without the tests.
func Skips(req *protocol.BuildRequest, kind string) bool {
	return req != nil && slices.ContainsFunc(req.SkipKinds, func(pat string) bool {
		ok, _ := path.Match(pat, kind)
		return ok || pat == kind
	})
}

// Absent is what FileDigest says of a file that is not there.
const Absent = "absent"

// FileDigest is a file's content as a key's value: "sha256:<hex>", or Absent when it cannot be
// read.
func FileDigest(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return Absent
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Personal is the key item name for the digest of a file of the person's own, outside the workspace:
// when there is one it may hold a login (protocol.KeyItem.Personal).
func Personal(name, digest string) protocol.KeyItem {
	item := Value(name, digest)
	item.Personal = digest != Absent
	return item
}

// MustJSON is v, one of the pack's own types, as JSON; one that has none is a defect of the pack
// and panics.
func MustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("packsdk: %T: %v", v, err))
	}
	return b
}

// ErrDiag is an error of the pack's with code ("maven:plan"), at file unless that is "".
func ErrDiag(code, file, format string, args ...any) protocol.Diagnostic {
	d := protocol.Diagnostic{Severity: protocol.SeverityError, Message: fmt.Sprintf(format, args...), Code: code}
	if file != "" {
		d.Location = &protocol.Location{File: file}
	}
	return d
}

// UnknownKey is the error of a key in the pack's table of jk.toml that the pack does not have, in the
// words of the core's own tables: the nearest of keys, those it has, else all of them. table is
// dotted as the file writes it ("go.image").
func UnknownKey(code, table, key string, keys []string) protocol.Diagnostic {
	msg := fmt.Sprintf("[%s] unknown key `%s` — expected one of: %s", table, key, strings.Join(keys, ", "))
	if best, ok := args.Closest(key, keys); ok {
		msg = fmt.Sprintf("[%s] unknown key `%s`; did you mean `%s`?", table, key, best)
	}
	return protocol.Diagnostic{Severity: protocol.SeverityError, Message: msg, Code: code, ManifestKey: table + "." + key}
}

// Members is what member/read learned of each member, for the requests that follow it. The zero
// value is ready, and it is safe for concurrent requests.
type Members[M any] struct {
	mu sync.Mutex
	m  map[memberKey]heldMember[M]
}

// memberKey is a member of a workspace: its root cleaned, so that one root spelled two ways (jkd
// names none in some requests as it does in others) is one workspace.
type memberKey struct{ root, id string }

func keyOf(root, id string) memberKey { return memberKey{filepath.Clean(root), id} }

type heldMember[M any] struct {
	dir string
	m   M
}

// Put holds m, the member id of the workspace at root, whose directory is dir.
func (s *Members[M]) Put(root, id, dir string, m M) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[memberKey]heldMember[M]{}
	}
	s.m[keyOf(root, id)] = heldMember[M]{dir, m}
}

// Get is the member id of the workspace at root; M's zero value when it was not read.
func (s *Members[M]) Get(root, id string) M {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[keyOf(root, id)].m
}

// In are the members read of the workspace at root, by id.
func (s *Members[M]) In(root string) []M {
	s.mu.Lock()
	defer s.mu.Unlock()
	root = filepath.Clean(root)
	var ids []string
	for k := range s.m {
		if k.root == root {
			ids = append(ids, k.id)
		}
	}
	slices.Sort(ids)
	out := make([]M, len(ids))
	for i, id := range ids {
		out[i] = s.m[memberKey{root, id}].m
	}
	return out
}

// Collected is the member whose reports test/collect hands over: in's own, or, when it names no
// root, the one of that id whose directory holds the reports, the innermost of several.
func (s *Members[M]) Collected(in protocol.CollectParams) M {
	if in.Root != "" {
		return s.Get(in.Root, in.Member)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var best heldMember[M]
	if len(in.Reports) == 0 {
		return best.m
	}
	for _, k := range slices.SortedFunc(maps.Keys(s.m), func(a, b memberKey) int { return cmp.Compare(a.root, b.root) }) {
		h := s.m[k]
		if k.id == in.Member && osfile.Holds(h.dir, in.Reports[0]) && len(h.dir) > len(best.dir) {
			best = h
		}
	}
	return best.m
}

// indexTimeout bounds a FetchIndex whose client is nil.
const indexTimeout = 30 * time.Second

// maxIndex bounds a release index: Go's whole one was under 4 MiB in 2026.
const maxIndex = 64 << 20

// FetchIndex is the body of the release index at url, for a pack's catalog; client nil takes one
// with a timeout. Any answer but 200, or one larger than any index, is an error that names url.
func FetchIndex(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	if client == nil {
		client = &http.Client{Timeout: indexTimeout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxIndex+1))
	if err == nil && len(b) > maxIndex {
		return nil, fmt.Errorf("%s: larger than %d MiB, more than a release index is", url, maxIndex>>20)
	}
	return b, err
}

// OfflineProblem is the pattern an action of an offline run carries for a tool that says, in a line
// regexp matches, that it lacks something it may not fetch: the run then says that jk is offline and
// the way out, whatever the tool advises.
func OfflineProblem(what, regexp string) protocol.ProblemPattern {
	return protocol.ProblemPattern{Regexp: regexp, Code: "offline", Message: protocol.NotHere("something " + what + " needs")}
}
