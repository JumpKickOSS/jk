package image

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

type member struct {
	name string
	typ  byte
	body string // a link's target
	mode int64
}

func tarOf(t *testing.T, ms ...member) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, m := range ms {
		h := &tar.Header{Name: m.name, Typeflag: m.typ, Mode: m.mode, ModTime: time.Unix(1000, 0), Format: tar.FormatPAX}
		if m.mode == 0 {
			h.Mode = 0o644
		}
		if m.typ == tar.TypeReg {
			h.Size = int64(len(m.body))
		} else {
			h.Linkname = m.body
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if m.typ == tar.TypeReg {
			_, _ = w.Write([]byte(m.body))
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &b
}

func TestApplyLayers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a base is laid out on Linux alone")
	}
	reg := func(n, body string) member { return member{name: n, typ: tar.TypeReg, body: body} }
	dir := func(n string) member { return member{name: n, typ: tar.TypeDir, mode: 0o755} }
	sym := func(n, to string) member { return member{name: n, typ: tar.TypeSymlink, body: to} }
	hard := func(n, to string) member { return member{name: n, typ: tar.TypeLink, body: to} }
	for _, c := range []struct {
		name   string
		layers [][]member
		want   map[string]string // file -> what reading it gives; "" for one that is not there
	}{
		{"a file over a file", [][]member{{reg("a", "1")}, {reg("a", "2")}}, map[string]string{"a": "2"}},
		{"a whiteout", [][]member{{reg("d/a", "1"), reg("d/b", "1")}, {reg("d/.wh.a", "")}}, map[string]string{"d/a": "", "d/b": "1", "d/.wh.a": ""}},
		{"a whiteout of a directory", [][]member{{reg("d/x/a", "1")}, {reg("d/.wh.x", "")}}, map[string]string{"d/x/a": ""}},
		{"a whiteout spares its own layer", [][]member{{reg("d/a", "1"), reg("d/b", "1")}, {reg("d/a", "2"), reg("d/.wh..wh..opq", "")}}, map[string]string{"d/a": "2", "d/b": ""}},
		{"an opaque directory", [][]member{{reg("d/a", "1"), reg("d/x/b", "1")}, {dir("d"), reg("d/.wh..wh..opq", ""), reg("d/c", "2")}}, map[string]string{"d/a": "", "d/x/b": "", "d/c": "2"}},
		{"names that are no whiteout", [][]member{{reg("d/a", "1")}, {reg("d/.wh.", ""), reg("d/.wh..", ""), reg("d/.wh...", "")}}, map[string]string{"d/a": "1"}},
		{"a file over a directory", [][]member{{reg("d/a", "1")}, {reg("d", "2")}}, map[string]string{"d": "2"}},
		{"a directory over a file", [][]member{{reg("d", "1")}, {reg("d/a", "2")}}, map[string]string{"d/a": "2"}},
		{"a directory over a directory", [][]member{{reg("d/a", "1")}, {dir("d"), reg("d/b", "2")}}, map[string]string{"d/a": "1", "d/b": "2"}},
		{"a file over a link does not write through it", [][]member{{reg("a", "1"), sym("l", "a")}, {reg("l", "2")}}, map[string]string{"a": "1", "l": "2"}},
		{"an absolute link", [][]member{{reg("usr/lib/x", "1"), sym("opt/deep/l", "/usr/lib"), sym("top", "/usr/lib/x")}}, map[string]string{"opt/deep/l/x": "1", "top": "1"}},
		{"a file through a link to a directory", [][]member{{dir("usr/lib"), sym("lib", "usr/lib")}, {reg("lib/x", "2")}}, map[string]string{"usr/lib/x": "2"}},
		{"an absolute link through a link", [][]member{{dir("usr/lib"), sym("lib", "usr/lib"), reg("etc/x", "1")}, {sym("lib/l", "/etc/x")}}, map[string]string{"usr/lib/l": "1", "lib/l": "1"}},
		{"a hard link", [][]member{{reg("a", "1"), hard("d/b", "a")}}, map[string]string{"d/b": "1"}},
		{"a hard link to a lower layer's file", [][]member{{reg("a", "1")}, {hard("b", "/a")}}, map[string]string{"b": "1"}},
		{"links that lead out", [][]member{{reg("a", "1"), sym("d/up", "../../a"), sym("d/round", "x/../../../a"), hard("h", "../../a")}}, map[string]string{"d/up": "", "d/round": "", "h": ""}},
		{"names that climb", [][]member{{reg("../a", "1"), reg("x/../../b", "1"), reg("/c", "1")}}, map[string]string{"../a": "", "../b": "", "c": "1"}},
		{"what is no file", [][]member{{member{name: "null", typ: tar.TypeChar}, reg("a", "1")}}, map[string]string{"null": "", "a": "1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			at := filepath.Join(t.TempDir(), "in", "root")
			if err := os.MkdirAll(at, 0o755); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(at)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			for _, l := range c.layers {
				if err := applyLayer(tarOf(t, l...), root); err != nil {
					t.Fatal(err)
				}
			}
			for f, want := range c.want {
				b, err := os.ReadFile(filepath.Join(at, f))
				if string(b) != want || (err == nil) != (want != "") {
					t.Errorf("%s: %q %v, want %q", f, b, err, want)
				}
			}
		})
	}
}

// A file keeps its time, by which a runtime judges what was recorded of it.
func TestLayBase(t *testing.T) {
	r := newReg(t)
	other := "linux/arm64"
	if runtime.GOARCH == "arm64" {
		other = "linux/amd64"
	}
	here := "linux/" + runtime.GOARCH
	seed(t, r, "base:1", here, other)
	have := bases(t, client(nil))
	for _, pf := range []string{here, other} {
		b, err := have.Resolve(context.Background(), r.host+"/base:1", pf)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(t.TempDir(), "base")
		if err := have.Lay(context.Background(), b, dir); err != nil {
			t.Fatal(err)
		}
		var said struct{ Image, Platform string }
		raw, err := os.ReadFile(filepath.Join(dir, protocol.ImageBaseFile))
		if err != nil || json.Unmarshal(raw, &said) != nil || said.Platform != pf || said.Image != r.host+"/base@"+b.Digest {
			t.Errorf("%s: %s %v", pf, raw, err)
		}
		fi, err := os.Stat(filepath.Join(dir, protocol.ImageBaseRoot, "etc", "base"))
		if RunsHere(pf) != (err == nil) {
			t.Errorf("%s: its files: %v", pf, err)
		}
		if err == nil && fi.ModTime().Unix() != 1 {
			t.Errorf("%s: %v", pf, fi.ModTime())
		}
	}
}

func TestPinnedBase(t *testing.T) {
	d := "sha256:" + strings.Repeat("a", 64)
	for ref, want := range map[string]string{
		"bellsoft/jre:25": "docker.io/bellsoft/jre@" + d, "alpine": "docker.io/library/alpine@" + d, "quay.io/x/y:1": "quay.io/x/y@" + d} {
		if got, err := (Base{Ref: ref, Digest: d}).Pinned(); err != nil || got != want {
			t.Errorf("%s: %s %v", ref, got, err)
		}
	}
}
