package gopack

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/protocol"
)

func planImage(t *testing.T, root, dir, tables string, set protocol.ImageSettings, req *protocol.BuildRequest, env map[string]string) protocol.PlanResult {
	t.Helper()
	p, inst := realPack(t)
	ctx := context.Background()
	if _, err := p.memberRead(ctx, protocol.MemberReadParams{Root: root, Member: "shop", Dir: dir, Tables: []byte(tables)}); err != nil {
		t.Fatal(err)
	}
	if len(set.Platforms) == 0 {
		set.Platforms = []string{"linux/amd64"}
	}
	res, err := p.plan(ctx, protocol.PlanParams{Root: root, Verb: "image", Members: []protocol.PlanInput{{Member: "shop", Dir: dir, Image: &set}}, Request: req, Platform: *inst.Platform, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

var shopFiles = map[string]string{
	"go.mod":               "module ex/shop\n\ngo 1.25\n",
	"cmd/server/main.go":   "package main\n\nimport \"ex/shop/store\"\n\nfunc main() { println(store.N) }\n",
	"cmd/worker/main.go":   "package main\n\nfunc main() {}\n",
	"store/store.go":       "package store\n\nconst N = 1\n",
	"store/linux_arm64.go": "package store\n\nvar arm = 1\n",
}

func TestImagePlans(t *testing.T) {
	dir := t.TempDir()
	writeAll(t, dir, shopFiles)
	res := planImage(t, dir, dir, `{"go":{"targets":["darwin/arm64"]}}`, protocol.ImageSettings{Platforms: []string{"linux/amd64", "linux/arm64"}}, nil, nil)
	if len(res.Diagnostics) > 0 || len(res.Images) != 2 || len(res.Actions) != 4 {
		t.Fatalf("plan: %+v", res)
	}
	img := res.Images[0]
	if img.Program != "server" || img.Base != imageBase || img.User != "65532" || !slices.Equal(img.Entrypoint, []string{"/app/server"}) || len(img.Layers) != 2 || img.Rides {
		t.Fatalf("image: %+v", img)
	}
	for i, l := range img.Layers {
		if l.Platform != []string{"linux/amd64", "linux/arm64"}[i] || l.Entries[0].To != "/app/server" {
			t.Errorf("layer %+v", l)
		}
	}
	for _, a := range res.Actions {
		env, argv := a.Run.Exec.Env, a.Run.Exec.Argv
		if env["GOOS"] != "linux" || env["CGO_ENABLED"] != "0" || !slices.Contains(argv, "-trimpath") || !slices.Contains(argv, "-buildvcs=false") || env["GOARCH"] != a.Target.Arch {
			t.Errorf("%s: %v %v", a.ID, env, argv)
		}
		// The files are the target's: an arm64 file is the arm64 program's alone.
		if a.Target.Arch == "arm64" && strings.Contains(a.ID, "server") != slices.ContainsFunc(a.Inputs, func(in protocol.Input) bool { return in.Path == "store/linux_arm64.go" }) {
			t.Errorf("%s: inputs %v", a.ID, a.Inputs)
		}
	}
}

// Which programs ship: [go.image] programs, and --main over it.
func TestImagePrograms(t *testing.T) {
	dir := t.TempDir()
	writeAll(t, dir, shopFiles)
	main := func(m string) *protocol.BuildRequest {
		return &protocol.BuildRequest{Image: &protocol.ImageRequest{Main: m}}
	}
	for _, c := range []struct {
		name, tables string
		req          *protocol.BuildRequest
		want         []string
		says         string
	}{
		{"every one", `{}`, nil, []string{"server", "worker"}, ""},
		{"named", `{"go":{"image":{"programs":["cmd/server"]}}}`, nil, []string{"server"}, ""},
		{"none such", `{"go":{"image":{"programs":["cmd/sever"]}}}`, nil, nil, `"cmd/sever" is no main package`},
		{"--main a directory", `{}`, main("./cmd/worker"), []string{"worker"}, ""},
		{"--main a name", `{"go":{"image":{"programs":["cmd/server"]}}}`, main("worker"), []string{"worker"}, ""},
		{"--main of another member", `{}`, main("app.Main"), nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := planImage(t, dir, dir, c.tables, protocol.ImageSettings{}, c.req, nil)
			var got []string
			for _, i := range res.Images {
				got = append(got, i.Program)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("images %v, want %v", got, c.want)
			}
			if said := diagText(res); c.says == "" && said != "" || !strings.Contains(said, c.says) {
				t.Errorf("says %q, want %q", said, c.says)
			}
		})
	}
}

func diagText(res protocol.PlanResult) string {
	var out []string
	for _, d := range res.Diagnostics {
		out = append(out, d.Message)
	}
	return strings.Join(out, "\n")
}

// A program that uses cgo is refused, naming who uses it; [go] cgo = false says it works without.
func TestImageCgo(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "shop")
	writeAll(t, root, map[string]string{
		"shop/go.mod":    "module ex/shop\n\ngo 1.25\n\nrequire ex/db v0.0.0\n\nreplace ex/db => ../db\n",
		"shop/main.go":   "package main\n\nimport \"ex/db\"\n\nfunc main() { db.Open() }\n",
		"db/go.mod":      "module ex/db\n\ngo 1.25\n",
		"db/db_cgo.go":   "package db\n\nimport \"C\"\n\nfunc Open() {}\n",
		"db/db_nocgo.go": "//go:build !cgo\n\npackage db\n\nfunc Open() { panic(\"needs cgo\") }\n",
	})
	for _, c := range []struct {
		name, tables string
		env          map[string]string
		says         string
	}{
		{"undeclared", `{}`, nil, "ex/db uses cgo"},
		{"works without", `{"go":{"cgo":false}}`, nil, ""},
		{"off in the environment", `{}`, map[string]string{"CGO_ENABLED": "0"}, ""},
		{"asked for", `{"go":{"cgo":true}}`, nil, "[go] cgo = true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := planImage(t, root, dir, c.tables, protocol.ImageSettings{}, nil, c.env)
			said := diagText(res)
			if c.says == "" && (said != "" || len(res.Images) != 1) || !strings.Contains(said, c.says) || c.says != "" && len(res.Images) > 0 {
				t.Errorf("%d images, says %q, want %q", len(res.Images), said, c.says)
			}
		})
	}
}

func TestImageProgramNames(t *testing.T) {
	dir := t.TempDir()
	writeAll(t, dir, map[string]string{"go.mod": "module ex/shop/v2\n\ngo 1.25\n", "main.go": "package main\n\nfunc main() {}\n"})
	res := planImage(t, dir, dir, `{}`, protocol.ImageSettings{}, nil, nil)
	if len(res.Images) != 1 || res.Images[0].Program != "shop" {
		t.Fatalf("images %+v %s", res.Images, diagText(res))
	}
	writeAll(t, dir, map[string]string{"a/web/main.go": "package main\n\nfunc main() {}\n", "b/web/main.go": "package main\n\nfunc main() {}\n"})
	res = planImage(t, dir, dir, `{}`, protocol.ImageSettings{}, nil, nil)
	if !strings.Contains(diagText(res), "a/web and b/web are both named web") {
		t.Fatalf("says %q", diagText(res))
	}
}

// The program is linked anew when a platform, a file of its own or a setting of the build changes.
func TestImageKeys(t *testing.T) {
	keys := func(edit map[string]string, set protocol.ImageSettings, env map[string]string) packtest.Items {
		dir := filepath.Join(t.TempDir(), "shop")
		writeAll(t, dir, shopFiles)
		writeAll(t, dir, edit)
		res := planImage(t, dir, dir, `{"go":{"image":{"programs":["cmd/server"]}}}`, set, nil, env)
		return packtest.Keyed{Root: dir, Dir: dir, Env: env}.KeyItems(t, res.Actions...)
	}
	same := func(a, b packtest.Items) bool {
		for id, items := range a {
			for k, v := range items {
				if b[id][k] != v {
					return false
				}
			}
		}
		return len(a) == len(b)
	}
	base := keys(nil, protocol.ImageSettings{}, nil)
	if !same(base, keys(map[string]string{"cmd/worker/main.go": "package main\n\nfunc main() { println() }\n"}, protocol.ImageSettings{}, nil)) {
		t.Error("another program's edit moved it")
	}
	for name, k := range map[string]packtest.Items{
		"a file":     keys(map[string]string{"store/store.go": "package store\n\nconst N = 2\n"}, protocol.ImageSettings{}, nil),
		"a platform": keys(nil, protocol.ImageSettings{Platforms: []string{"linux/arm64"}}, nil),
		"GOAMD64":    keys(nil, protocol.ImageSettings{}, map[string]string{"GOAMD64": "v3"}),
		"GOFLAGS":    keys(nil, protocol.ImageSettings{}, map[string]string{"GOFLAGS": "-ldflags=-w"}),
	} {
		if same(base, k) {
			t.Errorf("%s did not move the key", name)
		}
	}
}
