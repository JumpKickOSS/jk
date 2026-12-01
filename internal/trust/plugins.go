package trust

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// PluginsFileName is the plugin trust list's file under the state directory, in the Java engine's
// format (shared/toolchain-jdk TrustedPlugins): `plugins = [ "…", … ]`. Either jk reads the other's
// list, and the Java pack's host reads this file before it runs any third-party build plugin.
const PluginsFileName = "trusted-plugins.toml"

// Plugins is a loaded plugin trust list. An entry is a jar pinned by path, by its bytes
// (sha256:<64 hex>), a Maven pin's group:artifact, or a group prefix ("com.example:").
type Plugins struct {
	file    string
	entries []string
}

// LoadPlugins reads the plugin trust list in stateDir (empty when there is none), with the Java
// engine's reader: the quoted strings of the `plugins = [` array, # comments skipped.
func LoadPlugins(stateDir string) (*Plugins, error) {
	p := &Plugins{file: filepath.Join(stateDir, PluginsFileName)}
	b, err := os.ReadFile(p.file)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	in := false
	for _, raw := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !in {
			if !strings.HasPrefix(line, "plugins") {
				continue
			}
			_, rest, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			line = strings.TrimPrefix(strings.TrimSpace(rest), "[")
			in = true
		}
		last := strings.LastIndexByte(line, '"')
		closes := strings.IndexByte(line[last+1:], ']') >= 0
		for _, m := range quoted.FindAllStringSubmatch(line, -1) {
			p.entries = append(p.entries, strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(m[1]))
		}
		if closes {
			break
		}
	}
	return p, nil
}

// List is the entries as stored.
func (p *Plugins) List() []string { return slices.Clone(p.entries) }

// PluginKey checks key as `jk trust plugin` takes it and returns it as stored: sha256:<64 hex>
// (lower-cased), group:artifact or a group: prefix. A path:<alias> key is refused: a jar pinned by
// path is trusted by its bytes, never by the name its manifest gives it, which survives a swap of
// the jar behind it.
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
	case strings.Contains(k, "://") || !strings.Contains(k, ":") || strings.ContainsAny(k, " \t\"\\"):
		return "", fmt.Errorf("expected sha256:<hex> (a jar pinned by path), group:artifact or a group: prefix, got: %s", k)
	}
	if g, a, _ := strings.Cut(k, ":"); g == "" || strings.Contains(a, ":") {
		return "", fmt.Errorf("expected group:artifact or a group: prefix, got: %s", k)
	}
	return k, nil
}

// IsPluginKey reports whether key reads as a plugin trust entry rather than a URL prefix.
func IsPluginKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	return strings.HasPrefix(k, "sha256:") || strings.HasPrefix(k, "path:") || (strings.Contains(k, ":") && !strings.Contains(k, "://"))
}

// Trusted reports whether key (sha256:<hex> or group:artifact) is trusted: an entry equal to it,
// or a group: prefix of it, compared without case as the Java engine compares.
func (p *Plugins) Trusted(key string) bool {
	c := strings.ToLower(strings.TrimSpace(key))
	for _, e := range p.entries {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if strings.HasSuffix(e, ":") && !strings.HasPrefix(e, "sha256:") {
			if strings.HasPrefix(c, e) {
				return true
			}
		} else if c == e {
			return true
		}
	}
	return false
}

// Add stores key (checked by PluginKey); false when it was there already.
func (p *Plugins) Add(key string) (bool, error) {
	k, err := PluginKey(key)
	if err != nil {
		return false, err
	}
	for _, e := range p.entries {
		if strings.EqualFold(strings.TrimSpace(e), k) {
			return false, nil
		}
	}
	p.entries = append(p.entries, k)
	return true, p.save()
}

// Remove drops key (compared without case); false when absent.
func (p *Plugins) Remove(key string) (bool, error) {
	k := strings.TrimSpace(key)
	n := len(p.entries)
	p.entries = slices.DeleteFunc(p.entries, func(e string) bool { return strings.EqualFold(strings.TrimSpace(e), k) })
	if len(p.entries) == n {
		return false, nil
	}
	return true, p.save()
}

func (p *Plugins) save() error {
	var b strings.Builder
	b.WriteString("# Third-party build plugins allowed to run worker code during builds: a Maven\n")
	b.WriteString("# coordinate, or sha256:<hex> for a jar pinned by path. Managed by `jk trust\n")
	b.WriteString("# plugin|remove`; hand edits are fine. A trailing-colon entry (\"com.example:\")\n")
	b.WriteString("# trusts every plugin in the group.\n")
	b.WriteString("plugins = [\n")
	for _, e := range p.entries {
		b.WriteString("  " + strconv.Quote(e) + ",\n")
	}
	b.WriteString("]\n")
	if err := os.MkdirAll(filepath.Dir(p.file), 0o700); err != nil {
		return err
	}
	tmp := p.file + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.file)
}
