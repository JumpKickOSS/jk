package nodepack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/protocol"
)

// Kind is the Node.js toolchain kind: toolchain:node:<version>.
const Kind = "node"

// DistBase is where Node.js releases are published: index.json lists them, v<version>/ holds each
// release's archives and its SHASUMS256.txt.
const DistBase = "https://nodejs.org/dist/"

// MinCatalogMajor is the oldest line the catalog offers: older lines are past their end of life.
const MinCatalogMajor = 18

// KindDecl describes the node kind as data for jkd's toolchain service: where installs already
// are (nvm, fnm, Volta, mise, asdf, nodenv, Homebrew, PATH, jk's store), how a home is told apart
// (bin/node, its --version), what it puts on PATH, and that the pack serves its catalog.
func KindDecl(p protocol.Platform) protocol.ToolchainKindDecl {
	if p.OS == "" {
		p = protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	}
	exe, bin := "bin/node", "bin"
	if p.OS == "windows" {
		exe, bin = "node.exe", "."
	}
	dirs := []string{
		"~/.nvm/versions/node/*", "$NVM_DIR/versions/node/*",
		"~/.local/share/fnm/node-versions/*/installation", "$FNM_DIR/node-versions/*/installation",
		"~/.volta/tools/image/node/*", "~/.local/share/mise/installs/node/*", "~/.asdf/installs/nodejs/*",
		"~/.nodenv/versions/*",
	}
	switch p.OS {
	case "darwin":
		dirs = append(dirs, "/opt/homebrew/opt/node*", "/usr/local/opt/node*", "~/Library/Application Support/fnm/node-versions/*/installation")
	case "windows":
		dirs = append(dirs, `C:\Program Files\nodejs`, "~/AppData/Roaming/nvm/v*", "~/AppData/Roaming/fnm/node-versions/*/installation")
	}
	return protocol.ToolchainKindDecl{
		Kind: Kind, Label: "Node.js", Download: true,
		Level:    protocol.ToolchainLevel{Components: 1, Compat: "floor"},
		Identity: "{version}",
		Channels: []string{"lts"},
		Discover: protocol.ToolchainDiscovery{
			Dirs:   dirs,
			OnPath: []protocol.PathProbe{{Name: "node", Up: upFor(p)}},
		},
		Inspect: protocol.ToolchainInspection{
			Markers: []string{exe},
			Probe:   &protocol.ToolchainProbe{Argv: []string{exe, "--version"}, Stream: "stdout", TimeoutMs: 10000, Version: `^v(\d+\.\d+\.\d+)`},
		},
		Activate: protocol.ToolchainActivation{Path: []string{bin}},
		Catalog:  protocol.ToolchainCatalog{FromPack: true, TTLMs: (12 * time.Hour).Milliseconds()},
	}
}

func upFor(p protocol.Platform) int {
	if p.OS == "windows" {
		return 0
	}
	return 1
}

// Release is one entry of nodejs.org's dist/index.json.
type Release struct {
	Version string   `json:"version"` // "v24.21.0"
	Files   []string `json:"files"`   // "linux-x64", "osx-arm64-tar", "win-x64-zip", …
	LTS     any      `json:"lts"`     // false, or the line's code name
}

// ReleaseIndex supplies the release list.
type ReleaseIndex interface {
	Releases(ctx context.Context) ([]Release, error)
}

// StaticIndex is a fixed list (tests).
type StaticIndex []Release

// Releases implements ReleaseIndex.
func (s StaticIndex) Releases(context.Context) ([]Release, error) { return s, nil }

// HTTPIndex reads dist/index.json over HTTPS. jkd keeps the catalog it is turned into for the
// kind's TTL, so the index is fetched at most that often.
type HTTPIndex struct {
	URL    string // default DistBase + "index.json"
	Client *http.Client
}

// Releases implements ReleaseIndex.
func (h HTTPIndex) Releases(ctx context.Context) ([]Release, error) {
	u := h.URL
	if u == "" {
		u = DistBase + "index.json"
	}
	c := h.Client
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	var rs []Release
	if err := json.Unmarshal(data, &rs); err != nil {
		return nil, fmt.Errorf("node release index: %w", err)
	}
	return rs, nil
}

// platformFile maps a platform to the index's files token and the archive's name and format.
func platformFile(p protocol.Platform) (token, suffix, archive string, ok bool) {
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[p.Arch]
	if arch == "" {
		return "", "", "", false
	}
	switch p.OS {
	case "linux":
		return "linux-" + arch, "linux-" + arch + ".tar.xz", "tar.xz", true
	case "darwin":
		return "osx-" + arch + "-tar", "darwin-" + arch + ".tar.xz", "tar.xz", true
	case "windows":
		return "win-" + arch + "-zip", "win-" + arch + ".zip", "zip", true
	}
	return "", "", "", false
}

// Catalog turns the release list into catalog entries for platform p: each release from
// MinCatalogMajor on that publishes an archive for it, verified against the release's
// SHASUMS256.txt, its LTS releases on the lts channel.
func Catalog(rs []Release, p protocol.Platform) []protocol.ToolchainCatalogEntry {
	token, suffix, archive, ok := platformFile(p)
	if !ok {
		return nil
	}
	var out []protocol.ToolchainCatalogEntry
	for _, r := range rs {
		ver := strings.TrimPrefix(r.Version, "v")
		major, err := strconv.Atoi(strings.SplitN(ver, ".", 2)[0])
		if err != nil || major < MinCatalogMajor || !contains(r.Files, token) {
			continue
		}
		e := protocol.ToolchainCatalogEntry{
			Version: ver, Platform: p,
			URL:             DistBase + "v" + ver + "/node-v" + ver + "-" + suffix,
			ChecksumURL:     DistBase + "v" + ver + "/SHASUMS256.txt",
			Archive:         archive,
			StripComponents: 1,
		}
		if lts, isStr := r.LTS.(string); isStr && lts != "" {
			e.Channels = []string{"lts"}
		}
		out = append(out, e)
	}
	return out
}

func contains(xs []string, x string) bool {
	for _, s := range xs {
		if s == x {
			return true
		}
	}
	return false
}
