package toolchain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/validate"
)

func validator(t *testing.T) *validate.Validator {
	t.Helper()
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The fixtures are written as a pack would declare them: each is a valid ToolchainKindDecl, and
// a Descriptor and its declaration are the same data.
func TestFixturesAreProtocolDeclarations(t *testing.T) {
	v := validator(t)
	for _, name := range []string{"go-like.json", "jdk-like.json"} {
		t.Run(name, func(t *testing.T) {
			d := loadFixture(t, name, "https://catalog.example.test", "/fake")
			decl := d.Protocol()
			if err := v.Validate("pack-describe.schema.json#/$defs/ToolchainKindDecl", decl); err != nil {
				t.Fatalf("schema: %v", err)
			}
			back, err := FromProtocol(decl)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(back, d) {
				t.Errorf("FromProtocol(Protocol()) changed the descriptor:\n%+v\n%+v", back, d)
			}
			a, _ := json.Marshal(d)
			b, _ := json.Marshal(decl)
			if string(a) != string(b) {
				t.Errorf("JSON differs:\n%s\n%s", a, b)
			}
		})
	}
}

func TestFromProtocol(t *testing.T) {
	sha := strings.Repeat("a", 64)
	entry := protocol.ToolchainCatalogEntry{Version: "1.0.0", Platform: linuxAMD, URL: "https://x.test/a.tgz", SHA256: sha, Archive: "tar.gz"}
	tests := []struct {
		name    string
		decl    protocol.ToolchainKindDecl
		wantErr string
	}{
		{"minimal", protocol.ToolchainKindDecl{Kind: "rt"}, ""},
		{"full", protocol.ToolchainKindDecl{Kind: "rt", Label: "RT", Download: true, SoftPin: true,
			Level: protocol.ToolchainLevel{Components: 2, Compat: CompatSame}, Identity: "{vendor}-{version}-{os}-{arch}",
			Channels: []string{"lts"}, Vendors: protocol.ToolchainVendors{Aliases: map[string]string{"ACME Corp": "acme"}, Preferred: []string{"acme"}},
			Discover: protocol.ToolchainDiscovery{Env: []string{"RT_HOME"}, Dirs: []string{"~/rt/*"}, OnPath: []protocol.PathProbe{{Name: "rt", Up: 1}}, HomeSubdirs: []string{"Contents/Home"}},
			Inspect: protocol.ToolchainInspection{Markers: []string{"bin/rt{exe}"},
				VersionFile: &protocol.ToolchainVersionFile{Path: "VERSION", Version: `^(\S+)`},
				Probe:       &protocol.ToolchainProbe{Argv: []string{"bin/rt{exe}", "--version"}, Stream: "stdout", Version: `rt (\S+)`},
				Features:    []protocol.ToolchainFeature{{Name: "fast", Marker: "lib/fast"}}},
			Activate: protocol.ToolchainActivation{Path: []string{"bin"}, Env: map[string]string{"RT_HOME": "{home}"}, Unset: []string{"RT_OPTS"}},
			Catalog:  protocol.ToolchainCatalog{URL: "https://x.test/index.json", TTLMs: 1000, Entries: []protocol.ToolchainCatalogEntry{entry}}}, ""},
		{"bad kind", protocol.ToolchainKindDecl{Kind: "Go"}, "not a kind name"},
		{"bad compat", protocol.ToolchainKindDecl{Kind: "rt", Level: protocol.ToolchainLevel{Compat: "newer"}}, "level compat"},
		{"marker outside home", protocol.ToolchainKindDecl{Kind: "rt", Inspect: protocol.ToolchainInspection{Markers: []string{"../bin/rt"}}}, "not below the home"},
		{"activation path absolute", protocol.ToolchainKindDecl{Kind: "rt", Activate: protocol.ToolchainActivation{Path: []string{"/usr/bin"}}}, "not below the home"},
		{"version file without path", protocol.ToolchainKindDecl{Kind: "rt", Inspect: protocol.ToolchainInspection{VersionFile: &protocol.ToolchainVersionFile{Version: "x"}}}, "version file path"},
		{"bad expression", protocol.ToolchainKindDecl{Kind: "rt", Inspect: protocol.ToolchainInspection{VersionFile: &protocol.ToolchainVersionFile{Path: "VERSION", Version: "("}}}, "missing closing"},
		{"probe outside home", protocol.ToolchainKindDecl{Kind: "rt", Inspect: protocol.ToolchainInspection{Probe: &protocol.ToolchainProbe{Argv: []string{"/bin/sh"}}}}, "probe must run"},
		{"probe stream", protocol.ToolchainKindDecl{Kind: "rt", Inspect: protocol.ToolchainInspection{Probe: &protocol.ToolchainProbe{Argv: []string{"bin/rt"}, Stream: "both"}}}, "probe stream"},
		{"feature without name", protocol.ToolchainKindDecl{Kind: "rt", Inspect: protocol.ToolchainInspection{Features: []protocol.ToolchainFeature{{Marker: "x"}}}}, "feature"},
		{"home subdir absolute", protocol.ToolchainKindDecl{Kind: "rt", Discover: protocol.ToolchainDiscovery{HomeSubdirs: []string{"/x"}}}, "home subdir"},
		{"bad catalog entry", protocol.ToolchainKindDecl{Kind: "rt", Catalog: protocol.ToolchainCatalog{Entries: []protocol.ToolchainCatalogEntry{{Version: "1", URL: "u", Archive: "rar"}}}}, "catalog entry 0"},
	}
	v := validator(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := FromProtocol(tt.decl)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				if d.Kind != tt.decl.Kind || !reflect.DeepEqual(d.Protocol(), tt.decl) {
					t.Errorf("descriptor %+v is not the declaration", d)
				}
				if err := v.Validate("pack-describe.schema.json#/$defs/ToolchainKindDecl", tt.decl); err != nil {
					t.Errorf("a declaration FromProtocol accepts fails the schema: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestEntryFromDownload(t *testing.T) {
	sha := strings.Repeat("b", 64)
	mac := protocol.Platform{OS: "darwin", Arch: "arm64"}
	sig := &protocol.Signature{Alg: "ed25519", URL: "https://x.test/a.sha256.sig", PublicKey: "AAAA"}
	tests := []struct {
		name    string
		dl      protocol.Download
		want    Entry
		wantErr string
	}{
		{"digest", protocol.Download{URL: "https://x.test/a.tgz", Digest: "sha256:" + sha, Archive: "tar.gz", StripComponents: 1, SizeBytes: 9},
			Entry{URL: "https://x.test/a.tgz", SHA256: sha, Archive: "tar.gz", StripComponents: 1, SizeBytes: 9, Platform: linuxAMD}, ""},
		{"checksum file and signature", protocol.Download{URL: "https://x.test/a.tar", ChecksumURL: "https://x.test/a.sha256", Signature: sig, Archive: "tar"},
			Entry{URL: "https://x.test/a.tar", ChecksumURL: "https://x.test/a.sha256", Signature: sig, Archive: "tar", Platform: linuxAMD}, ""},
		{"own platform and file name", protocol.Download{URL: "https://x.test/tool", Digest: "sha256:" + sha, Archive: "none", Platform: &mac, FileName: "tool"},
			Entry{URL: "https://x.test/tool", SHA256: sha, Archive: "none", Platform: mac, FileName: "tool"}, ""},
		{"not sha256", protocol.Download{URL: "u", Digest: "md5:" + sha, Archive: "zip"}, Entry{}, "not sha256"},
		{"nothing vouches", protocol.Download{URL: "u", Archive: "zip"}, Entry{}, "neither a digest nor a checksumUrl"},
		{"signature without checksum file", protocol.Download{URL: "u", Digest: "sha256:" + sha, Signature: sig, Archive: "zip"}, Entry{}, "signature needs"},
		{"file name with separator", protocol.Download{URL: "u", Digest: "sha256:" + sha, Archive: "none", FileName: "a/b"}, Entry{}, "fileName"},
	}
	v := validator(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, err := EntryFromDownload("id-1", "", "1.0.0", linuxAMD, tt.dl)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tt.want.Identity, tt.want.Version = "id-1", "1.0.0"
			if !reflect.DeepEqual(e, tt.want) {
				t.Errorf("entry\n%+v\nwant\n%+v", e, tt.want)
			}
			back := e.Download()
			if err := v.Validate("pack-toolchain.schema.json#/$defs/Download", back); err != nil {
				t.Errorf("Download(): %v", err)
			}
			again, err := EntryFromDownload("id-1", "", "1.0.0", linuxAMD, back)
			if err != nil || !reflect.DeepEqual(again, e) {
				t.Errorf("round trip %+v %v", again, err)
			}
		})
	}
}

// A pin is the protocol's pin: the lock's shape, the select's shape.
func TestPinIsProtocolPin(t *testing.T) {
	p := Pin{Kind: "go", Identity: "1.27.3-linux-amd64", Version: "1.27.3", Request: "1.27", Exact: true,
		SHA256: map[string]string{"linux-amd64": strings.Repeat("c", 64)}}
	v := validator(t)
	if err := v.Validate("pack-toolchain.schema.json#/$defs/ToolchainPin", p.Protocol()); err != nil {
		t.Fatal(err)
	}
	params := protocol.SelectParams{Kind: "go", Pin: new(p.Protocol()), Platform: linuxAMD}
	if err := v.Validate("pack-toolchain.schema.json#/$defs/SelectParams", params); err != nil {
		t.Fatal(err)
	}
	if back := (*Pin)(params.Pin); !reflect.DeepEqual(*back, p) || back.Token() != "toolchain:go:1.27.3-linux-amd64" {
		t.Errorf("pin %+v", back)
	}
}
