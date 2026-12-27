package trust

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// PluginsFileName is the plugin trust list's file under the state directory: `plugins = [ "…", … ]`.
// The Java pack's host reads it (shared/toolchain-jdk TrustedPlugins) before it runs any
// third-party build plugin.
const PluginsFileName = "trusted-plugins.toml"

// Plugins is a loaded plugin trust list. An entry is a jar's bytes (sha256:<64 hex>), never a name
// or a group (SECURITY.md); any other entry trusts nothing.
type Plugins struct{ list }

// LoadPlugins reads the plugin trust list in stateDir (empty when there is none), as the Java
// pack's host reads it.
func LoadPlugins(stateDir string) (*Plugins, error) {
	p := &Plugins{list{file: filepath.Join(stateDir, PluginsFileName), key: "plugins",
		head: "# Third-party build plugins allowed to run worker code during builds, by the\n" +
			"# sha256:<hex> of a jar pinned by path. Managed by `jk trust plugin|remove`.\n"}}
	if err := p.load(); err != nil {
		return nil, err
	}
	return p, nil
}

// PluginKey checks key as `jk trust plugin` takes it and returns it as stored: sha256:<64 hex>
// (lower-cased). A path:<alias> key is refused (a jar pinned by path is trusted by its bytes, never
// by the name its manifest gives it, which survives a swap of the jar behind it), and so are a
// group:artifact and a group: prefix: a name, which the Java pack does not run plugins by.
func PluginKey(key string) (string, error) {
	k := strings.TrimSpace(key)
	switch {
	case strings.HasPrefix(strings.ToLower(k), "path:"):
		return "", errors.New("a path plugin is trusted by its bytes: jk trust plugin sha256:<hex> from its [java.plugins] row")
	case strings.HasPrefix(strings.ToLower(k), "sha256:"):
		hex := strings.ToLower(strings.TrimSpace(k[len("sha256:"):]))
		if len(hex) != 64 || strings.Trim(hex, "0123456789abcdef") != "" {
			return "", fmt.Errorf("expected sha256:<64 hex chars>, got: %s", k)
		}
		return "sha256:" + hex, nil
	}
	return "", fmt.Errorf("a plugin is trusted by its jar's bytes, never by a name or a group: jk trust plugin sha256:<hex> from its [java.plugins] row, got: %s", k)
}

// IsPluginKey reports whether key reads as a plugin trust entry rather than a URL prefix.
func IsPluginKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	return strings.HasPrefix(k, "sha256:") || strings.HasPrefix(k, "path:") || (strings.Contains(k, ":") && !strings.Contains(k, "://"))
}

// Trusted reports whether the jar digest key (sha256:<hex>) is trusted: an entry equal to it,
// compared without case.
func (p *Plugins) Trusted(key string) bool {
	k, err := PluginKey(key)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(p.entries, func(e string) bool { return strings.EqualFold(strings.TrimSpace(e), k) })
}

// Add stores key (checked by PluginKey); false when it was there already.
func (p *Plugins) Add(key string) (bool, error) {
	k, err := PluginKey(key)
	if err != nil {
		return false, err
	}
	return p.edit(func(entries []string) ([]string, bool) {
		if slices.ContainsFunc(entries, func(e string) bool { return strings.EqualFold(strings.TrimSpace(e), k) }) {
			return entries, false
		}
		return append(entries, k), true
	})
}

// Remove drops key (compared without case); false when absent.
func (p *Plugins) Remove(key string) (bool, error) {
	k := strings.TrimSpace(key)
	return p.edit(func(entries []string) ([]string, bool) {
		n := len(entries)
		entries = slices.DeleteFunc(entries, func(e string) bool { return strings.EqualFold(strings.TrimSpace(e), k) })
		return entries, len(entries) < n
	})
}
