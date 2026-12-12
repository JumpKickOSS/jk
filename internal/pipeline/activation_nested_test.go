package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/protocol"
)

// toyActivationPack is a pack whose kind "rt" is found under homes/* (or where RT_HOME names) and
// whose projects are a jk.toml with [toy] or a directory holding toy.json.
func toyActivationPack(homes string) InProcessPack {
	return InProcessPack{Descriptor: protocol.Descriptor{
		Pack:        "toy",
		Version:     "1.0.0",
		Manifest:    protocol.ManifestUse{Toolchain: "rt"},
		NativeFiles: []protocol.NativeFile{{Pattern: "toy.json", Role: "marker"}},
		Toolchains: []protocol.ToolchainKindDecl{{
			Kind:     "rt",
			Label:    "Runtime",
			Level:    protocol.ToolchainLevel{Components: 1, Compat: "same"},
			Discover: protocol.ToolchainDiscovery{Env: []string{"RT_HOME"}, Dirs: []string{filepath.ToSlash(homes) + "/*"}},
			Inspect: protocol.ToolchainInspection{
				Markers:     []string{"bin/rt"},
				VersionFile: &protocol.ToolchainVersionFile{Path: "VERSION", Version: `^ver=([0-9.]+)`},
			},
			Activate: protocol.ToolchainActivation{Path: []string{"bin"}, Env: map[string]string{"RT_HOME": "{home}"}},
		}},
	}}
}

func makeRtHome(t *testing.T, homes, name, ver string) string {
	t.Helper()
	h := filepath.Join(homes, name)
	writeFiles(t, "", map[string]string{filepath.Join(h, "bin", "rt"): "x", filepath.Join(h, "VERSION"): "ver=" + ver + "\n"})
	return h
}

// A directory below a cached workspace that is a workspace of its own is answered for itself,
// whether or not its own cache exists yet.
func TestCachedActivationNestedWorkspace(t *testing.T) {
	root := t.TempDir()
	jkHome, homes := filepath.Join(root, "jkhome"), filepath.Join(root, "homes")
	rt21, rt25 := makeRtHome(t, homes, "rt-21", "21.0.1"), makeRtHome(t, homes, "rt-25", "25.0.1")
	toy := []InProcessPack{toyActivationPack(homes)}
	outer := filepath.Join(root, "outer")
	inner := filepath.Join(outer, "inner")
	native := filepath.Join(outer, "tools", "native")
	writeFiles(t, "", map[string]string{
		filepath.Join(outer, "jk.toml"):   "name = \"outer\"\n[toy]\nversion = \"25\"\n",
		filepath.Join(inner, "jk.toml"):   "name = \"inner\"\n[toy]\nversion = \"21\"\n",
		filepath.Join(native, "toy.json"): "{}\n",
		filepath.Join(native, "src", "x"): "",
		filepath.Join(outer, "src", "y"):  "",
	})
	environ := []string{"HOME=" + root, "USERPROFILE=" + root}
	ctx := context.Background()
	rtOf := func(env *protocol.ToolchainEnv) string {
		if env == nil {
			return "<nil>"
		}
		return env.Set["RT_HOME"]
	}

	if got, _ := OfflineActivation(ctx, jkHome, outer, environ, toy); rtOf(got) != rt25 {
		t.Fatalf("outer: RT_HOME %s, want %s", rtOf(got), rt25)
	}
	if got, ok := ReadCachedActivation(jkHome, filepath.Join(outer, "src"), environ); !ok || rtOf(got) != rt25 {
		t.Fatalf("outer/src from the outer cache: %s %v, want %s", rtOf(got), ok, rt25)
	}
	// inner has no cache yet: the outer one must not answer for it.
	if got, ok := ReadCachedActivation(jkHome, inner, environ); ok {
		t.Fatalf("inner answered from the outer cache: %s", rtOf(got))
	}
	if got, _ := OfflineActivation(ctx, jkHome, inner, environ, toy); rtOf(got) != rt21 {
		t.Fatalf("inner: RT_HOME %s, want %s", rtOf(got), rt21)
	}
	if got, ok := ReadCachedActivation(jkHome, inner, environ); !ok || rtOf(got) != rt21 {
		t.Fatalf("inner from its cache: %s %v, want %s", rtOf(got), ok, rt21)
	}
	if got, ok := ReadCachedActivation(jkHome, outer, environ); !ok || rtOf(got) != rt25 {
		t.Fatalf("outer after inner: %s %v, want %s", rtOf(got), ok, rt25)
	}

	// A directory a pack's marker makes a project: one computation, then its own cache answers.
	deep := filepath.Join(native, "src")
	if _, ok := ReadCachedActivation(jkHome, deep, environ); ok {
		t.Fatal("tools/native/src answered from the outer cache")
	}
	OfflineActivation(ctx, jkHome, deep, environ, toy)
	if _, ok := ReadCachedActivation(jkHome, deep, environ); !ok {
		t.Fatal("tools/native/src missed after its computation")
	}

	// inner stops being a workspace: its cache no longer answers, the computation answers with
	// the outer one and removes inner's, and the next prompt hits.
	if err := os.Remove(filepath.Join(inner, "jk.toml")); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadCachedActivation(jkHome, inner, environ); ok {
		t.Fatal("inner's cache answered after its jk.toml went")
	}
	if got, _ := OfflineActivation(ctx, jkHome, inner, environ, toy); rtOf(got) != rt25 {
		t.Fatalf("inner as part of outer: %s, want %s", rtOf(got), rt25)
	}
	if got, ok := ReadCachedActivation(jkHome, inner, environ); !ok || rtOf(got) != rt25 {
		t.Fatalf("inner as part of outer, cached: %s %v, want %s", rtOf(got), ok, rt25)
	}
	if _, err := os.Stat(activationCachePath(jkHome, inner)); !os.IsNotExist(err) {
		t.Fatalf("inner's stale cache file is still there: %v", err)
	}
}

// Each change the computation would see makes the cache miss; with nothing changed it hits.
func TestCachedActivationStaleness(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, root, jkHome string) (lookupEnv []string)
	}{
		{"nothing", nil},
		{"an install unpacked into a discovered directory", func(t *testing.T, root, _ string) []string {
			makeRtHome(t, filepath.Join(root, "homes"), "rt-25b", "25.0.9")
			return nil
		}},
		{"the asker names another home", func(t *testing.T, root, _ string) []string {
			return []string{"RT_HOME=" + filepath.Join(root, "homes", "rt-25")}
		}},
		{"a member added by a glob", func(t *testing.T, root, _ string) []string {
			writeFiles(t, "", map[string]string{filepath.Join(root, "ws", "mods", "c", "jk.toml"): "name = \"c\"\n[toy]\nversion = \"21\"\n"})
			return nil
		}},
		{"a pack installed", func(t *testing.T, _, jkHome string) []string {
			if err := os.MkdirAll(filepath.Join(jkHome, "packs", "other"), 0o755); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
		{"another jk wrote it", func(t *testing.T, root, jkHome string) []string {
			p := activationCachePath(jkHome, filepath.Join(root, "ws"))
			var c ActivationCache
			b, _ := os.ReadFile(p)
			if err := json.Unmarshal(b, &c); err != nil {
				t.Fatal(err)
			}
			c.Binary.ModUnix++
			b, _ = json.Marshal(c)
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
		{"jk installed a toolchain", func(t *testing.T, _, jkHome string) []string {
			BumpActivationEpoch(jkHome)
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			jkHome, homes := filepath.Join(root, "jkhome"), filepath.Join(root, "homes")
			makeRtHome(t, homes, "rt-21", "21.0.1")
			makeRtHome(t, homes, "rt-25", "25.0.1")
			ws := filepath.Join(root, "ws")
			writeFiles(t, "", map[string]string{
				filepath.Join(ws, "jk.toml"):                 "name = \"ws\"\n[workspace]\nmembers = [\"mods/*\"]\n",
				filepath.Join(ws, "mods", "a", "jk.toml"):    "name = \"a\"\n[toy]\nversion = \"25\"\n",
				filepath.Join(ws, "mods", "b", "jk.toml"):    "name = \"b\"\n[toy]\nversion = \"21\"\n",
				filepath.Join(jkHome, "packs", ".keep"):      "",
				filepath.Join(ws, "mods", "a", "src", "x.t"): "",
			})
			environ := []string{"HOME=" + root, "USERPROFILE=" + root}
			if got, _ := OfflineActivation(context.Background(), jkHome, ws, environ, []InProcessPack{toyActivationPack(homes)}); got == nil {
				t.Fatal("no activation")
			}
			lookup := environ
			if tc.change != nil {
				lookup = append(append([]string{}, environ...), tc.change(t, root, jkHome)...)
			}
			for _, dir := range []string{ws, filepath.Join(ws, "mods", "a", "src")} {
				if _, ok := ReadCachedActivation(jkHome, dir, lookup); ok != (tc.change == nil) {
					t.Errorf("%s: cache hit %v, want %v", dir, ok, tc.change == nil)
				}
			}
		})
	}
}

// Directories with a pack's marker inside a member belong to the workspace: after each is computed
// once, every one of them hits, rather than each computation forgetting the last.
func TestCachedActivationKeepsWhatItSaw(t *testing.T) {
	root := t.TempDir()
	jkHome, homes := filepath.Join(root, "jkhome"), filepath.Join(root, "homes")
	rt25 := makeRtHome(t, homes, "rt-25", "25.0.1")
	ws := filepath.Join(root, "ws")
	x, y := filepath.Join(ws, "mods", "a", "x"), filepath.Join(ws, "mods", "a", "y")
	writeFiles(t, "", map[string]string{
		filepath.Join(ws, "jk.toml"):              "name = \"ws\"\n[workspace]\nmembers = [\"mods/*\"]\n",
		filepath.Join(ws, "mods", "a", "jk.toml"): "name = \"a\"\n[toy]\nversion = \"25\"\n",
		filepath.Join(x, "toy.json"):              "{}\n",
		filepath.Join(y, "toy.json"):              "{}\n",
	})
	environ := []string{"HOME=" + root, "USERPROFILE=" + root}
	toy := []InProcessPack{toyActivationPack(homes)}
	for _, d := range []string{x, y} {
		if got, _ := OfflineActivation(context.Background(), jkHome, d, environ, toy); got == nil || got.Set["RT_HOME"] != rt25 {
			t.Fatalf("%s: %+v, want RT_HOME %s", d, got, rt25)
		}
	}
	for _, d := range []string{x, y} {
		if got, ok := ReadCachedActivation(jkHome, d, environ); !ok || got.Set["RT_HOME"] != rt25 {
			t.Errorf("%s: cache %+v %v, want a hit with RT_HOME %s", d, got, ok, rt25)
		}
	}
}
