package javapack_test

import (
	"archive/zip"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// appImages asks an image of app alone, and makes none: what a pack plans for one is the question.
type appImages struct{}

func (appImages) Settings(m pack.PlannedMember) (*protocol.ImageSettings, error) {
	if m.Name != "app" {
		return nil, nil
	}
	return &protocol.ImageSettings{Asked: true, Platforms: []string{"linux/amd64"}}, nil
}

func (appImages) Actions(context.Context, *pack.Plan) ([]*pack.PlannedAction, []string) {
	return nil, nil
}

// TestJavaShipsAMemberThatDependsOnMembers proves that every verb that ships or starts a member,
// with each of its flags, plans it whatever way it depends on another member of its workspace: a
// main, a runtime, a provided and a processor dependency, and one further off (jk dev plans jk run's
// steps). None of those members has a bundle, an image or a program of its own.
func TestJavaShipsAMemberThatDependsOnMembers(t *testing.T) {
	parallelRows(t)
	const main = "\n[java.application]\nmain = \"app.App\"\n"
	assembles := main + "assembly = true\n"
	for _, scope := range []string{"dependencies", "runtime-dependencies", "provided-dependencies", "processor-dependencies"} {
		t.Run(scope, func(t *testing.T) {
			type row struct {
				name, verb, toml string
				req              *protocol.BuildRequest
				want             string // the action the verb is for
			}
			rows := []row{
				{"package", "package", main, nil, "app:java:jar"},
				{"assemble", "assemble", assembles, nil, "app:java:assemble"},
				{"assemble --fat", "assemble", main, &protocol.BuildRequest{Assemble: &protocol.AssembleRequest{Mode: "fat"}}, "app:java:assemble"},
				{"assemble --minified", "assemble", main, &protocol.BuildRequest{Assemble: &protocol.AssembleRequest{Mode: "minified"}}, "app:java:minified"},
				{"dist", "dist", main + "lib-dir = true\n", nil, "app:java:lib-dir"},
				{"run", "run", main, nil, "app:java:launch"},
				{"image", "image", main, nil, "app:java:image"},
				{"image --main --tag --tarball", "image", main, &protocol.BuildRequest{Image: &protocol.ImageRequest{Main: "app.App", Tag: "t", Archive: true}}, "app:java:image"},
				{"image --registry", "image", main, &protocol.BuildRequest{Image: &protocol.ImageRequest{Registry: "localhost:1/a"}}, "app:java:image"},
				{"image --engine", "image", main, &protocol.BuildRequest{Image: &protocol.ImageRequest{Engine: "docker"}}, "app:java:image"},
				{"install", "install", main, nil, "app:java:install"},
				{"publish --dry-run", "publish", main, &protocol.BuildRequest{Publish: &protocol.PublishRequest{DryRun: true, AllowSnapshot: true, Repository: "http://localhost:1/r"}}, "app:java:publish"},
			}
			files := map[string]string{
				"app/src/main/java/app/App.java": "package app;\n\npublic class App {\n    public static void main(String[] args) {\n        System.out.println(\"hello\");\n    }\n}\n",
				"mid/src/main/java/mid/Mid.java": "package mid;\n\npublic class Mid {}\n",
				"lib/src/main/java/lib/Lib.java": "package lib;\n\npublic class Lib {}\n",
				"lib/jk.toml":                    "",
				"mid/jk.toml":                    "[java.dependencies]\nlib.workspace = true\n",
				"app/jk.toml":                    "",
			}
			out := filepath.Join(t.TempDir(), "out")
			b, root := workspaceBuilder(t, []string{"app", "mid", "lib"}, files, func(c *pack.Config) { c.OutputRoot = out })
			manifest := func(toml string) {
				write(t, filepath.Join(root, "app/jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n"+toml+"\n[java."+scope+"]\nmid.workspace = true\n")
			}
			for _, r := range rows {
				t.Run(r.name, func(t *testing.T) {
					manifest(r.toml)
					var images pack.ImagePlanner
					if r.verb == "image" {
						images = appImages{}
					}
					plan, err := b.m.Plan(t.Context(), pack.PlanRequest{Verb: r.verb, Request: r.req, Members: append([]pack.Member{b.member}, b.siblings...), ResolveMode: protocol.ResolveLock, Images: images})
					if err != nil {
						t.Fatal(err)
					}
					for _, d := range plan.Diagnostics {
						if d.Severity == protocol.SeverityError {
							t.Errorf("%s: %s", d.Code, d.Message)
						}
					}
					if r.want == "app:java:image" {
						if len(plan.Images) != 1 {
							t.Errorf("%d images planned, want app's", len(plan.Images))
						}
					} else if plan.Actions[r.want] == nil {
						t.Errorf("%s is not planned", r.want)
					}
				})
			}
			if t.Failed() {
				return
			}
			// What the bundle holds is what ships: neither a provided nor a processor dependency.
			manifest(assembles)
			b.verb, b.request = "assemble", nil
			did, _ := b.build()
			passed(t, b, "assemble", did)
			z, err := zip.OpenReader(filepath.Join(out, "app/app-0.1.0-SNAPSHOT-all.jar"))
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			var classes []string
			for _, f := range z.File {
				if strings.HasSuffix(f.Name, ".class") {
					classes = append(classes, f.Name)
				}
			}
			slices.Sort(classes)
			want := "app/App.class"
			if scope == "dependencies" || scope == "runtime-dependencies" {
				want += " lib/Lib.class mid/Mid.class"
			}
			if got := strings.Join(classes, " "); got != want {
				t.Errorf("the bundle holds %s, want %s", got, want)
			}
		})
	}
}
