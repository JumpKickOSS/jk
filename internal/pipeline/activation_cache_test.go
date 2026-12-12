package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

func TestOfflineAndCachedActivation(t *testing.T) {
	root := t.TempDir()
	jkHome := filepath.Join(root, "jkhome")
	homesDir := filepath.Join(root, "homes")

	makeHome := func(name, ver string, withExtra bool) string {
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
		if withExtra {
			if err := os.WriteFile(filepath.Join(h, "bin", "extra"), []byte("x"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return h
	}

	rt21 := makeHome("rt-21", "21.0.1", false)
	rt25 := makeHome("rt-25", "25.0.1", false)
	extra25 := makeHome("extra-25", "25.0.2", true)

	toyPack := InProcessPack{
		Descriptor: protocol.Descriptor{
			Pack:    "toy",
			Version: "1.0.0",
			Manifest: protocol.ManifestUse{
				Toolchain: "rt",
			},
			Toolchains: []protocol.ToolchainKindDecl{{
				Kind:  "rt",
				Label: "Runtime",
				Level: protocol.ToolchainLevel{Components: 1, Compat: "same"},
				Discover: protocol.ToolchainDiscovery{
					Dirs: []string{filepath.ToSlash(homesDir) + "/*"},
				},
				Inspect: protocol.ToolchainInspection{
					Markers:     []string{"bin/rt"},
					VersionFile: &protocol.ToolchainVersionFile{Path: "VERSION", Version: `^ver=([0-9.]+)`},
					Features: []protocol.ToolchainFeature{{
						Name:       "extra",
						Marker:     "bin/extra",
						Activate:   &protocol.ToolchainActivation{Env: map[string]string{"EXTRA_HOME": "{home}"}},
						Supplement: true,
					}},
				},
				Activate: protocol.ToolchainActivation{
					Path: []string{"bin"},
					Env:  map[string]string{"RT_HOME": "{home}"},
				},
			}},
		},
	}

	ws := filepath.Join(root, "ws")
	modA := filepath.Join(ws, "a")
	modB := filepath.Join(ws, "b")
	for _, d := range []string{modA, modB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "jk.toml"), []byte("name = \"ws\"\n[workspace]\nmembers = [\"a\", \"b\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modA, "jk.toml"), []byte("name = \"a\"\n[toy]\nversion = \"25\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modB, "jk.toml"), []byte("name = \"b\"\n[toy]\nversion = \"21\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	envVars := []string{"HOME=" + root, "USERPROFILE=" + root}
	ctx := context.Background()

	// Cold offline computation populates the cache for the entire workspace.
	gotA, notes := OfflineActivation(ctx, jkHome, modA, envVars, []InProcessPack{toyPack})
	if gotA == nil || len(notes) != 0 {
		t.Fatalf("OfflineActivation(modA) = %+v, notes=%v", gotA, notes)
	}
	if gotA.Set["RT_HOME"] != rt25 && gotA.Set["RT_HOME"] != extra25 {
		t.Fatalf("modA RT_HOME = %q, want %q or %q", gotA.Set["RT_HOME"], rt25, extra25)
	}
	if gotA.Set["EXTRA_HOME"] != extra25 {
		t.Fatalf("modA EXTRA_HOME = %q, want %q", gotA.Set["EXTRA_HOME"], extra25)
	}

	// Tier-1 cache hit works for both modA and modB without running offline discovery again.
	cachedA, ok := ReadCachedActivation(jkHome, modA, envVars)
	if !ok || cachedA.Set["RT_HOME"] != gotA.Set["RT_HOME"] || cachedA.Set["EXTRA_HOME"] != extra25 {
		t.Fatalf("ReadCachedActivation(modA) = %+v, ok=%v", cachedA, ok)
	}
	cachedB, ok := ReadCachedActivation(jkHome, modB, envVars)
	if !ok || cachedB.Set["RT_HOME"] != rt21 || cachedB.Set["EXTRA_HOME"] != extra25 {
		t.Fatalf("ReadCachedActivation(modB) = %+v, ok=%v (want RT_HOME=%s EXTRA_HOME=%s)", cachedB, ok, rt21, extra25)
	}

	// Editing a manifest invalidates the cache.
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(modA, "jk.toml"), future, future); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadCachedActivation(jkHome, modA, envVars); ok {
		t.Fatal("expected cache miss after manifest mtime change")
	}

	// Recompute and verify creating jk-lock.toml invalidates the cache.
	if got, _ := OfflineActivation(ctx, jkHome, modA, envVars, []InProcessPack{toyPack}); got == nil {
		t.Fatal("recompute after manifest change returned nil")
	}
	if _, ok := ReadCachedActivation(jkHome, modA, envVars); !ok {
		t.Fatal("expected cache hit after recompute")
	}
	if err := os.WriteFile(filepath.Join(ws, "jk-lock.toml"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadCachedActivation(jkHome, modA, envVars); ok {
		t.Fatal("expected cache miss after jk-lock.toml created")
	}

	// Recompute and verify BumpActivationEpoch invalidates the cache.
	if got, _ := OfflineActivation(ctx, jkHome, modA, envVars, []InProcessPack{toyPack}); got == nil {
		t.Fatal("recompute after lock returned nil")
	}
	BumpActivationEpoch(jkHome)
	if _, ok := ReadCachedActivation(jkHome, modA, envVars); ok {
		t.Fatal("expected cache miss after BumpActivationEpoch")
	}

	// Recompute and verify deleting a supplemental home invalidates the cache.
	if got, _ := OfflineActivation(ctx, jkHome, modB, envVars, []InProcessPack{toyPack}); got == nil {
		t.Fatal("recompute after epoch bump returned nil")
	}
	if err := os.RemoveAll(extra25); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadCachedActivation(jkHome, modB, envVars); ok {
		t.Fatal("expected cache miss after supplemental home removed")
	}

	// Recomputing now omits EXTRA_HOME since no install with feature "extra" remains.
	gotAfter, _ := OfflineActivation(ctx, jkHome, modB, envVars, []InProcessPack{toyPack})
	if gotAfter == nil || gotAfter.Set["RT_HOME"] != rt21 {
		t.Fatalf("after removing extra25: %+v", gotAfter)
	}
	if _, hasExtra := gotAfter.Set["EXTRA_HOME"]; hasExtra {
		t.Fatalf("expected EXTRA_HOME omitted once no extra install exists: %v", gotAfter.Set)
	}

	// Corrupt cache file is safely ignored.
	if err := os.WriteFile(activationCachePath(jkHome, ws), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadCachedActivation(jkHome, modB, envVars); ok {
		t.Fatal("expected corrupt cache to be ignored")
	}
}
