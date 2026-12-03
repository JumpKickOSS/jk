package pack

import (
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/protocol"
)

// RequestPath is a path a confined caller's request section names: Name is where
// ("build.packs.<pack>.<key>"), Value the path as sent.
type RequestPath struct{ Name, Value string }

// ConfinedRequestPaths is the one rule for the pack sections of a build request
// (BuildRequest.packs) a caller jkd confines sends: an HTTP job, and any other channel that lets
// such a caller name them. The core reads nothing inside a section; each pack declares which keys
// a confined caller may send (protocol.Descriptor.RequestKeys) and which of them are paths.
//
// sections is the request's packs member as encoding/json decodes it into an interface (nil when
// absent); at names it in errors ("build.packs"). decls answers a pack's declaration, false for a
// pack this daemon does not load. A section of an unknown pack or of one that declares nothing, a
// key the pack does not declare (matched in any case, as a pack's struct decodes it), or a path
// key whose value is not a string or an array of strings is an error naming the key; otherwise
// the path keys' values, for the caller to hold to its confinement.
func ConfinedRequestPaths(sections any, at string, decls func(pack string) ([]protocol.RequestKeyDecl, bool)) ([]RequestPath, error) {
	if sections == nil {
		return nil, nil
	}
	m, ok := sections.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s is not an object of per-pack sections", at)
	}
	var out []RequestPath
	for _, p := range sortedKeys(m) {
		sec := m[p]
		if sec == nil {
			continue
		}
		name := at + "." + p
		keys, known := decls(p)
		if !known {
			return nil, fmt.Errorf("%s: no pack named %s is loaded", name, p)
		}
		fields, ok := sec.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s is not an object", name)
		}
		for _, k := range sortedKeys(fields) {
			v := fields[k]
			i := slices.IndexFunc(keys, func(d protocol.RequestKeyDecl) bool { return strings.EqualFold(d.Key, k) })
			if i < 0 {
				return nil, fmt.Errorf("refused: %s.%s is not a key the %s pack takes from this caller%s", name, k, p, declared(keys))
			}
			if keys[i].Kind != protocol.RequestKeyPath {
				if keys[i].Kind != protocol.RequestKeyValue {
					return nil, fmt.Errorf("refused: the %s pack declares %s with an unknown kind %q", p, keys[i].Key, keys[i].Kind)
				}
				continue
			}
			paths, ok := strs(v)
			if !ok {
				return nil, fmt.Errorf("%s.%s is a path: a string or an array of strings", name, k)
			}
			for _, s := range paths {
				out = append(out, RequestPath{Name: name + "." + k, Value: s})
			}
		}
	}
	return out, nil
}

func declared(keys []protocol.RequestKeyDecl) string {
	if len(keys) == 0 {
		return " (it takes none)"
	}
	var names []string
	for _, d := range keys {
		names = append(names, d.Key)
	}
	return " (it takes " + strings.Join(names, ", ") + ")"
}

func strs(v any) ([]string, bool) {
	switch t := v.(type) {
	case nil:
		return nil, true
	case string:
		return []string{t}, true
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			s, ok := e.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}
