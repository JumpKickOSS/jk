package workspace

import (
	"strings"

	"jumpkick.build/jk/internal/secrets"
)

// EnvUses is what the manifest takes from the environment by its shape, whichever table says it and
// whoever owns that table: refs are the strings that hold a ${NAME} or ${env:NAME}, or are env:NAME as a whole (given as
// ${NAME}), each under the
// key it is set by (a variable's name, a login's key; an array's element is under the array's key),
// and forwarded the names an array under a key `env` lists. What [env] require and optional name is
// in Env.
func (m *Manifest) EnvUses() (refs []secrets.Setting, forwarded []string) {
	if m == nil || m.doc == nil {
		return nil, nil
	}
	var walk func(key string, v any, inArray bool)
	walk = func(key string, v any, inArray bool) {
		switch t := v.(type) {
		case string:
			if strings.Contains(t, "${") {
				refs = append(refs, secrets.Setting{Name: key, Value: t})
			} else if name, ok := strings.CutPrefix(t, "env:"); ok {
				refs = append(refs, secrets.Setting{Name: key, Value: "${" + strings.TrimSpace(name) + "}"})
			} else if inArray && key == "env" {
				forwarded = append(forwarded, strings.TrimSpace(t))
			}
		case []any:
			for _, e := range t {
				walk(key, e, true)
			}
		case map[string]any:
			for k, e := range t {
				walk(k, e, false)
			}
		}
	}
	walk("", m.doc.root, false)
	return refs, forwarded
}

// Logins is what is secret of the logins written in the manifest's URLs, whichever table holds them,
// and in the names of images.
func (m *Manifest) Logins() []string {
	if m == nil || m.doc == nil {
		return nil
	}
	var out []string
	var walk func(v any)
	image := func(v any) {
		if s, ok := v.(string); ok {
			out = append(out, secrets.ImageLogins(s)...)
		}
	}
	walk = func(v any) {
		switch t := v.(type) {
		case string:
			out = append(out, secrets.Logins(t)...)
		case []any:
			for _, e := range t {
				walk(e)
			}
		case map[string]any:
			for k, e := range t {
				walk(e)
				if k == "image" {
					image(e)
					if names, ok := e.(map[string]any); ok {
						for _, part := range []string{"base", "name", "registry", "tag"} {
							image(names[part])
						}
					}
				}
			}
		}
	}
	walk(m.doc.root)
	return out
}
