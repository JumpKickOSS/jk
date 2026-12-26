package javapack_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// host-jdk.json is what jkd downloads, without a JVM, when no JDK satisfies the pack host's
// toolchainRequest: one Eclipse Temurin build of that line per platform Adoptium ships, pinned by
// sha256 (pack.HostDownloads). The vendor, version, layout (one top directory stripped, the macOS
// home under Contents/Home) and identity are those the pack's own catalog gives the same build
// (JdkCatalogs, from the JetBrains feed), so the install is the one `jk toolchain install jdk 25`
// would make, in the same place.
//
// Refresh to the line's newest release (network):
//
//	JK_HOST_JDK_REFRESH=1 go test ./packs/java -run TestHostJDKTable -count=1
//
// and check the pinned digests against Adoptium's published ones (network):
//
//	JK_E2E_NETWORK=1 go test ./packs/java -run TestHostJDKTable -count=1

const (
	hostJDKFile = "host-jdk.json"
	adoptiumAPI = "https://api.adoptium.net/v3"
	temurinBase = "https://github.com/adoptium/temurin%d-binaries/releases/download/"
)

// The platforms jk is released for; Temurin ships no windows-arm64 build of every line.
var hostJDKPlatforms = []string{"darwin-amd64", "darwin-arm64", "linux-amd64", "linux-amd64-musl", "linux-arm64", "linux-arm64-musl", "windows-amd64"}

// platformKey is p as hostJDKPlatforms names it: a Linux build is glibc's unless it says musl.
func platformKey(p protocol.Platform) string {
	if p.Libc == "musl" {
		return p.OS + "-" + p.Arch + "-musl"
	}
	return p.OS + "-" + p.Arch
}

// hostLaunch is pack.json's host table, as far as the table needs it (pack.json is read without
// describe.json, which only an assembled pack has).
type hostLaunch struct {
	Toolchain          string `json:"toolchain"`
	ToolchainRequest   string `json:"toolchainRequest"`
	ToolchainDownloads string `json:"toolchainDownloads"`
}

func readHostJDK(t *testing.T) (hostLaunch, *pack.HostDownloads) {
	t.Helper()
	b, err := os.ReadFile("pack.json")
	if err != nil {
		t.Fatal(err)
	}
	var pj struct {
		Host hostLaunch `json:"host"`
	}
	if err := json.Unmarshal(b, &pj); err != nil {
		t.Fatal(err)
	}
	if pj.Host.ToolchainDownloads != hostJDKFile || pj.Host.Toolchain != "jdk" {
		t.Fatalf("pack.json host.toolchainDownloads = %q (toolchain %q), want %s", pj.Host.ToolchainDownloads, pj.Host.Toolchain, hostJDKFile)
	}
	h, err := pack.ReadHostDownloads(hostJDKFile)
	if err != nil {
		t.Fatal(err)
	}
	return pj.Host, h
}

func TestHostJDKTable(t *testing.T) {
	if os.Getenv("JK_HOST_JDK_REFRESH") == "1" {
		refreshHostJDK(t)
	}
	host, h := readHostJDK(t)
	line := host.ToolchainRequest
	if h.BaseURL != fmt.Sprintf(temurinBase, atoi(t, line)) || h.BaseURLEnv != "JK_PACK_HOST_JDK_URL" {
		t.Errorf("baseUrl %q (env %q)", h.BaseURL, h.BaseURLEnv)
	}
	var got []string
	version := ""
	for _, e := range h.Entries {
		key := platformKey(e.Platform)
		got = append(got, key)
		if version == "" {
			version = e.Version
		}
		switch {
		case e.Vendor != "temurin" || e.Version != version || !strings.HasPrefix(e.Version, line+"."):
			t.Errorf("%s: %s %s, want temurin %s on line %s", key, e.Vendor, e.Version, version, line)
		case e.StripComponents != 1:
			t.Errorf("%s: stripComponents %d, want 1 (the archive's one directory)", key, e.StripComponents)
		case (e.Platform.OS == "darwin") != (e.HomeSubdir == "Contents/Home"):
			t.Errorf("%s: homeSubdir %q", key, e.HomeSubdir)
		case (e.Platform.OS == "windows") != (e.Archive == "zip"):
			t.Errorf("%s: archive %q", key, e.Archive)
		case e.Platform.OS == "linux" && (e.Platform.Libc == "musl") != strings.Contains(e.URL, "alpine-linux"),
			e.Platform.OS == "linux" && e.Platform.Libc != "gnu" && e.Platform.Libc != "musl":
			t.Errorf("%s: libc %q of %s, want musl for the Alpine build, else gnu", key, e.Platform.Libc, e.URL)
		case e.SizeBytes <= 0 || strings.Contains(e.URL, "://"):
			t.Errorf("%s: size %d, url %q (want a size and a url relative to baseUrl)", key, e.SizeBytes, e.URL)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, hostJDKPlatforms) {
		t.Errorf("platforms %v, want %v", got, hostJDKPlatforms)
	}
	// The mirror variable replaces the base, and nothing else.
	mirror := func(string) (string, bool) { return "http://127.0.0.1:1/m/", true }
	for _, e := range h.Resolved() {
		if u := h.Mirrored(e.URL, mirror); !strings.HasPrefix(u, "http://127.0.0.1:1/m/jdk-") {
			t.Errorf("mirrored url %s", u)
		}
	}
	if other := h.BaseURL + "jdk-25.0.1%2B8/other.tar.gz"; h.Mirrored(other, mirror) != other {
		t.Errorf("%s, which the table does not list, is taken from the mirror", other)
	}
	if os.Getenv("JK_E2E_NETWORK") == "1" {
		checkHostJDKUpstream(t, h)
	}
}

func atoi(t *testing.T, s string) int {
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		t.Fatalf("toolchainRequest %q is not a feature release", s)
	}
	return n
}

// adoptiumAsset is the part of Adoptium's assets answer the table needs.
type adoptiumAsset struct {
	Binary struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
		ImageType    string `json:"image_type"`
		CLib         string `json:"c_lib"`
		Package      struct {
			Name     string `json:"name"`
			Link     string `json:"link"`
			Checksum string `json:"checksum"`
			Size     int64  `json:"size"`
		} `json:"package"`
	} `json:"binary"`
	ReleaseName string `json:"release_name"`
	Version     struct {
		OpenJDKVersion string `json:"openjdk_version"`
	} `json:"version"`
}

func getJSON(t *testing.T, u string, v any) {
	t.Helper()
	c := &http.Client{Timeout: 60 * time.Second}
	resp, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: HTTP %d: %.200s", u, resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", u, err)
	}
}

// entriesFrom turns Adoptium's assets of one release into the table's entries.
func entriesFrom(t *testing.T, line int, assets []adoptiumAsset) []protocol.ToolchainCatalogEntry {
	t.Helper()
	goos := map[string]string{"linux": "linux", "alpine-linux": "linux", "mac": "darwin", "windows": "windows"}
	goarch := map[string]string{"x64": "amd64", "aarch64": "arm64"}
	base := fmt.Sprintf(temurinBase, line)
	var out []protocol.ToolchainCatalogEntry
	for _, a := range assets {
		b := a.Binary
		gos, arch := goos[b.OS], goarch[b.Architecture]
		plat := protocol.Platform{OS: gos, Arch: arch}
		switch b.OS {
		case "linux":
			plat.Libc = "gnu"
		case "alpine-linux":
			plat.Libc = "musl"
		}
		if gos == "" || arch == "" || b.ImageType != "jdk" || !slices.Contains(hostJDKPlatforms, platformKey(plat)) {
			continue
		}
		// The installed version is the runtime's (JAVA_RUNTIME_VERSION up to the build: 25.0.5.1),
		// as the feed and discovery read it.
		v, _, _ := strings.Cut(a.Version.OpenJDKVersion, "+")
		e := protocol.ToolchainCatalogEntry{Vendor: "temurin", Version: v, Platform: plat,
			URL: strings.TrimPrefix(b.Package.Link, base), SHA256: strings.ToLower(b.Package.Checksum),
			SizeBytes: b.Package.Size, Archive: "tar.gz", StripComponents: 1}
		if !strings.HasPrefix(b.Package.Link, base) {
			t.Fatalf("%s is not under %s", b.Package.Link, base)
		}
		if gos == "windows" {
			e.Archive = "zip"
		}
		if gos == "darwin" {
			e.HomeSubdir = "Contents/Home"
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b protocol.ToolchainCatalogEntry) int {
		return strings.Compare(platformKey(a.Platform), platformKey(b.Platform))
	})
	return out
}

// checkHostJDKUpstream holds every pinned entry to what Adoptium publishes for that release.
func checkHostJDKUpstream(t *testing.T, h *pack.HostDownloads) {
	host, _ := readHostJDK(t)
	line := atoi(t, host.ToolchainRequest)
	release, _, _ := strings.Cut(h.Entries[0].URL, "/")
	name, err := url.PathUnescape(release)
	if err != nil {
		t.Fatal(err)
	}
	var assets []adoptiumAsset
	var rel struct {
		Binaries []struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
			ImageType    string `json:"image_type"`
			Package      struct {
				Name     string `json:"name"`
				Link     string `json:"link"`
				Checksum string `json:"checksum"`
				Size     int64  `json:"size"`
			} `json:"package"`
		} `json:"binaries"`
		VersionData struct {
			OpenJDKVersion string `json:"openjdk_version"`
		} `json:"version_data"`
	}
	getJSON(t, adoptiumAPI+"/assets/release_name/eclipse/"+url.PathEscape(name)+"?image_type=jdk", &rel)
	for _, b := range rel.Binaries {
		var a adoptiumAsset
		a.Binary.OS, a.Binary.Architecture, a.Binary.ImageType = b.OS, b.Architecture, b.ImageType
		a.Binary.Package = b.Package
		a.Version.OpenJDKVersion = rel.VersionData.OpenJDKVersion
		assets = append(assets, a)
	}
	want := entriesFrom(t, line, assets)
	if len(want) != len(h.Entries) {
		t.Fatalf("Adoptium lists %d platforms of %s, the table %d", len(want), name, len(h.Entries))
	}
	for i := range want {
		if fmt.Sprint(want[i]) != fmt.Sprint(h.Entries[i]) {
			t.Errorf("entry %d:\n table    %+v\n Adoptium %+v", i, h.Entries[i], want[i])
		}
	}
}

// refreshHostJDK rewrites host-jdk.json from the line's newest Temurin release.
func refreshHostJDK(t *testing.T) {
	b, err := os.ReadFile("pack.json")
	if err != nil {
		t.Fatal(err)
	}
	var pj struct {
		Host struct {
			ToolchainRequest string `json:"toolchainRequest"`
		} `json:"host"`
	}
	if err := json.Unmarshal(b, &pj); err != nil {
		t.Fatal(err)
	}
	line := atoi(t, pj.Host.ToolchainRequest)
	var assets []adoptiumAsset
	getJSON(t, fmt.Sprintf("%s/assets/latest/%d/hotspot?image_type=jdk&vendor=eclipse", adoptiumAPI, line), &assets)
	h := pack.HostDownloads{Source: "Eclipse Adoptium", BaseURL: fmt.Sprintf(temurinBase, line), BaseURLEnv: "JK_PACK_HOST_JDK_URL",
		Entries: entriesFrom(t, line, assets)}
	out, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hostJDKFile, append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s: %d entries, %s", hostJDKFile, len(h.Entries), h.Entries[0].Version)
}
