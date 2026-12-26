package toolchain

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestFeatureActivationValidation(t *testing.T) {
	s, err := New(Config{Root: filepath.Join(t.TempDir(), "tc")})
	if err != nil {
		t.Fatal(err)
	}
	bad := protocol.ToolchainKindDecl{
		Kind: "rt",
		Inspect: protocol.ToolchainInspection{
			Features: []protocol.ToolchainFeature{{
				Name:     "native",
				Marker:   "bin/native",
				Activate: &protocol.ToolchainActivation{Path: []string{"../escape"}},
			}},
		},
	}
	if err := s.Register(Descriptor(bad)); err == nil {
		t.Fatal("expected error for escaping feature activation path")
	}
}

func TestFeatureAndSupplementActivation(t *testing.T) {
	root := t.TempDir()
	homesDir := filepath.Join(root, "homes")

	makeHome := func(name, ver string, withNative bool) string {
		h := filepath.Join(homesDir, name)
		if err := os.MkdirAll(filepath.Join(h, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(h, "bin", "rt"), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(h, "VERSION"), []byte("ver="+ver+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if withNative {
			if err := os.WriteFile(filepath.Join(h, "bin", "native-tool"), []byte("x"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return h
	}

	decl := protocol.ToolchainKindDecl{
		Kind:  "rt",
		Label: "Runtime",
		Level: protocol.ToolchainLevel{Components: 1, Compat: CompatFloor},
		Discover: protocol.ToolchainDiscovery{
			Dirs: []string{filepath.ToSlash(homesDir) + "/*"},
		},
		Inspect: protocol.ToolchainInspection{
			Markers:     []string{"bin/rt"},
			VersionFile: &protocol.ToolchainVersionFile{Path: "VERSION", Version: `^ver=([0-9.]+)`},
			Features: []protocol.ToolchainFeature{{
				Name:       "native-tool",
				Marker:     "bin/native-tool",
				Activate:   &protocol.ToolchainActivation{Env: map[string]string{"NATIVE_HOME": "{home}"}},
				Supplement: true,
			}},
		},
		Activate: protocol.ToolchainActivation{
			Path: []string{"bin"},
			Env:  map[string]string{"RT_HOME": "{home}"},
		},
	}

	// Case 1: Only a plain runtime installed (no native-tool anywhere) -> NATIVE_HOME not set.
	plain25 := makeHome("plain-25", "25.0.1", false)
	s1, err := New(Config{Root: filepath.Join(root, "tc1"), HomeDir: root, Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.Register(Descriptor(decl)); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sel, err := s1.Select(ctx, Request{Kind: "rt", Requirement: "25", Offline: true})
	if err != nil || sel.Installed == nil {
		t.Fatalf("select plain-25: sel=%+v err=%v", sel, err)
	}
	act := s1.Activation(*sel.Installed)
	sup, supHomes := s1.SupplementActivation(ctx, *sel.Installed, "25", nil, nil)
	merged := MergeEnv(act, sup)
	if merged.Set["RT_HOME"] != plain25 {
		t.Fatalf("RT_HOME = %q, want %q", merged.Set["RT_HOME"], plain25)
	}
	if _, ok := merged.Set["NATIVE_HOME"]; ok {
		t.Fatalf("NATIVE_HOME set when no native install exists: %v", merged.Set)
	}
	if len(supHomes) != 0 {
		t.Fatalf("supHomes = %v, want empty", supHomes)
	}

	// Case 2: User also installs a native-capable 21 and 25 -> SupplementActivation picks 25 for req "25".
	native21 := makeHome("native-21", "21.0.2", true)
	native25 := makeHome("native-25", "25.0.2", true)
	s2, err := New(Config{Root: filepath.Join(root, "tc2"), HomeDir: root, Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Register(Descriptor(decl)); err != nil {
		t.Fatal(err)
	}
	sup, supHomes = s2.SupplementActivation(ctx, *sel.Installed, "25", nil, nil)
	merged = MergeEnv(act, sup)
	if merged.Set["RT_HOME"] != plain25 {
		t.Fatalf("RT_HOME = %q, want %q", merged.Set["RT_HOME"], plain25)
	}
	if merged.Set["NATIVE_HOME"] != native25 {
		t.Fatalf("NATIVE_HOME = %q, want %q (not %q)", merged.Set["NATIVE_HOME"], native25, native21)
	}
	if len(supHomes) != 1 || supHomes[0] != native25 {
		t.Fatalf("supHomes = %v, want [%s]", supHomes, native25)
	}

	// Case 3: Selected install itself has native-tool -> Activation sets NATIVE_HOME directly and
	// SupplementActivation returns empty.
	instNative21, err := s2.Inspect(ctx, "rt", native21)
	if err != nil {
		t.Fatal(err)
	}
	actOwn := s2.Activation(instNative21)
	if actOwn.Set["RT_HOME"] != native21 || actOwn.Set["NATIVE_HOME"] != native21 {
		t.Fatalf("own activation = %v, want both RT_HOME and NATIVE_HOME = %s", actOwn.Set, native21)
	}
	supOwn, supOwnHomes := s2.SupplementActivation(ctx, instNative21, "21", nil, nil)
	if len(supOwn.Set) != 0 || len(supOwnHomes) != 0 {
		t.Fatalf("expected empty supplement when selected already has feature: %+v %v", supOwn, supOwnHomes)
	}
}

func TestDiscoveryDirs(t *testing.T) {
	home := t.TempDir()
	for _, tc := range []struct {
		name string
		dirs []string
		env  map[string]string
		want []string
	}{
		{"a trailing wildcard", []string{"~/.rts/*"}, nil, []string{filepath.Join(home, ".rts")}},
		{"a wildcard inside a name", []string{"/opt/rt/openrt*/libexec/rt"}, nil, []string{filepath.FromSlash("/opt/rt")}},
		{"no wildcard", []string{"/usr/local/rt"}, nil, []string{filepath.FromSlash("/usr/local/rt")}},
		{"a variable", []string{"$RT_DIR/candidates/*"}, map[string]string{"RT_DIR": "/sdk"}, []string{filepath.FromSlash("/sdk/candidates")}},
		{"one directory once", []string{"~/.rts/*", "~/.rts/*/x"}, nil, []string{filepath.Join(home, ".rts")}},
		{"discovery off", []string{"~/.rts/*"}, map[string]string{DiscoverEnv: "off"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := New(Config{Root: filepath.Join(t.TempDir(), "tc"), HomeDir: home, Getenv: func(k string) string { return tc.env[k] }})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Register(Descriptor(protocol.ToolchainKindDecl{Kind: "rt", Discover: protocol.ToolchainDiscovery{Dirs: tc.dirs},
				Inspect: protocol.ToolchainInspection{Markers: []string{"bin/rt"}}})); err != nil {
				t.Fatal(err)
			}
			if got := s.DiscoveryDirs("rt"); !slices.Equal(got, tc.want) {
				t.Fatalf("DiscoveryDirs = %q, want %q", got, tc.want)
			}
		})
	}
}
