package toolchain

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// featureKind is a kind whose installs may have the feature "native", with a catalog of builds.
func featureKind(homes string) protocol.ToolchainKindDecl {
	entry := func(vendor, version string, named bool, features ...string) protocol.ToolchainCatalogEntry {
		return protocol.ToolchainCatalogEntry{Vendor: vendor, Version: version, Features: features, Named: named,
			Platform: protocol.Platform(linuxAMD), URL: "https://x.test/" + vendor + "-" + version, SHA256: strings.Repeat("a", 64), Archive: "tar.gz"}
	}
	return protocol.ToolchainKindDecl{
		Kind: "rt", Level: protocol.ToolchainLevel{Components: 1}, Identity: "{vendor}-{version}",
		Vendors:  protocol.ToolchainVendors{Preferred: []string{"plain"}},
		Discover: protocol.ToolchainDiscovery{Dirs: []string{filepath.ToSlash(homes) + "/*"}},
		Inspect: protocol.ToolchainInspection{
			Markers:     []string{"bin/rt"},
			VersionFile: &protocol.ToolchainVersionFile{Path: "VERSION", Version: `ver=([0-9.]+)`, Vendor: `by=(\S+)`},
			Features: []protocol.ToolchainFeature{{Name: "native", Marker: "bin/native", Supplement: true,
				Vendors:  map[string]string{"plain": "plain-native"},
				Table:    "image.maker",
				Activate: &protocol.ToolchainActivation{Env: map[string]string{"NATIVE_HOME": "{home}"}}}},
		},
		Activate: protocol.ToolchainActivation{Env: map[string]string{"RT_HOME": "{home}"}},
		Catalog: protocol.ToolchainCatalog{Entries: []protocol.ToolchainCatalogEntry{
			entry("plain", "25.0.4", false),
			entry("free", "21.0.2", false, "native"),
			entry("free", "25.0.2", false, "native"),
			entry("licensed", "25.0.3", true, "native"),
			entry("licensed", "26.0.0", true, "native"),
		}},
	}
}

func featureService(t *testing.T, homes string) *Service {
	t.Helper()
	s, err := New(Config{Root: filepath.Join(t.TempDir(), "store"), HomeDir: homes, Platform: linuxAMD, Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Register(Descriptor(featureKind(homes))); err != nil {
		t.Fatal(err)
	}
	return s
}

func featureHome(t *testing.T, homes, name, vendor, version string, native bool) string {
	t.Helper()
	files := map[string]string{"bin/rt": "", "VERSION": "ver=" + version + " by=" + vendor + "\n"}
	if native {
		files["bin/native"] = ""
	}
	for f, body := range files {
		p := filepath.Join(homes, name, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(homes, name)
}

// A request with a feature takes only installs and builds that have it, and a build whose licence
// is the user's to accept (Named) only when the request names its vendor, with a feature or without.
func TestSelectByFeature(t *testing.T) {
	native := []string{"native"}
	for _, c := range []struct {
		name, req string
		features  []string
		want      string
	}{
		{"no feature: the preferred vendor", "25", nil, "plain-25.0.4"},
		{"a build with the feature", "free >=21", native, "free-25.0.2"},
		{"the vendor left open", "=25", native, "free-25.0.2"},
		{"nothing says a licensed line", "26", native, ""},
		{"nor without the feature", "26", nil, ""},
		{"the vendor suggested", "licensed-25", native, "licensed-25.0.3"},
		{"the vendor required", "=licensed-26", native, "licensed-26.0.0"},
		{"a vendor without the feature", "=plain-25", native, ""},
	} {
		sel, err := featureService(t, t.TempDir()).Select(context.Background(), Request{Kind: "rt", Requirement: c.req, Features: c.features})
		got := ""
		if err == nil && sel.Download != nil {
			got = sel.Pin.Identity
		}
		if got != c.want {
			t.Errorf("%s: %q %v picks %q (%v), want %q", c.name, c.req, c.features, got, err, c.want)
		}
	}
}

// An install without the feature never answers for one, and one with it is known by the vendor that
// makes such builds, where its version file names another.
func TestAnInstallAnswersForItsFeatures(t *testing.T) {
	homes := t.TempDir()
	s := featureService(t, homes)
	ctx := context.Background()
	featureHome(t, homes, "a", "plain", "25.0.4", false)
	r := Request{Kind: "rt", Requirement: "plain-native >=21", Features: []string{"native"}, Offline: true}
	if sel, err := s.Select(ctx, r); err == nil {
		t.Fatalf("an install without the feature answered: %+v", sel)
	} else if !strings.Contains(err.Error(), "with native") {
		t.Errorf("the error does not name the feature: %v", err)
	}
	featureHome(t, homes, "b", "plain", "25.0.1", true)
	r.Requirement = "=plain-native-25"
	if sel, err := s.Select(ctx, r); err != nil || sel.Installed == nil || sel.Installed.Identity != "plain-native-25.0.1" {
		t.Fatalf("select %+v, %v", sel, err)
	}
}

// Activation supplements a feature from the install the project's own table asks for: a suggestion
// comes first, a required one alone, also before the feature of the project's own install.
func TestSupplementFollowsTheProjectsTable(t *testing.T) {
	homes := t.TempDir()
	s := featureService(t, homes)
	ctx := context.Background()
	featureHome(t, homes, "own", "plain", "25.0.4", false)
	both := featureHome(t, homes, "both", "both", "25.0.5", true)
	free21 := featureHome(t, homes, "free21", "free", "21.0.2", true)
	free25 := featureHome(t, homes, "free25", "free", "25.0.2", true)
	d, _ := s.Descriptor("rt")
	own, err := s.Inspect(ctx, "rt", filepath.Join(homes, "own"))
	if err != nil {
		t.Fatal(err)
	}
	has, err := s.Inspect(ctx, "rt", both)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name            string
		sel             Installed
		vendor, version string
		required        bool
		want            string
	}{
		{"nothing asked: the member's line", own, "", "", false, both},
		{"suggested", own, "free", "21", false, free21},
		{"required", own, "free", ">=25.0.1", true, free25},
		{"required, not installed", own, "free", "24", true, ""},
		{"its own install has the feature", has, "free", "21", false, ""},
		{"its own install is not the one required", has, "free", "21", true, free21},
	} {
		asks := map[string]string{"native": d.TableRequest(c.vendor, c.version, c.required)}
		env, _ := s.SupplementActivation(ctx, c.sel, "25", asks, nil)
		if got := env.Set["NATIVE_HOME"]; got != c.want {
			t.Errorf("%s (%q): NATIVE_HOME = %q, want %q", c.name, asks["native"], got, c.want)
		}
	}
}

func TestTableRequest(t *testing.T) {
	d := Descriptor(featureKind(t.TempDir()))
	d.Vendors.Aliases = map[string]string{"libre": "free"}
	for _, c := range []struct {
		vendor, version string
		required        bool
		want            string
	}{
		{"", "", true, ""},
		{"Free", "", false, "free"},
		{"libre", "25", true, "=free-25"},
		{"", "25.0.2", true, "=25.0.2"},
		{"free", ">= 25.0.2", true, "=free >=25.0.2 <26"},
	} {
		got := d.TableRequest(c.vendor, c.version, c.required)
		if got != c.want {
			t.Errorf("TableRequest(%q, %q, %v) = %q, want %q", c.vendor, c.version, c.required, got, c.want)
		}
		if _, err := ParseRequirement(got, nil); err != nil {
			t.Errorf("%q does not parse: %v", got, err)
		}
	}
}
