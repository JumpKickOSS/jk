package image

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"
)

type artifact struct {
	ArtifactType string
	Config       descriptor
	Layers       []descriptor
	Subject      descriptor
}

func fetch(t *testing.T, r *reg, path string, into any) {
	t.Helper()
	resp, err := http.Get(r.URL + "/v2/" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
	}
	if s, ok := into.(*string); ok {
		*s = string(b)
	} else if err := json.Unmarshal(b, into); err != nil {
		t.Fatal(err)
	}
}

func TestAttach(t *testing.T) {
	ctx := context.Background()
	for _, platforms := range [][]string{{"linux/amd64"}, {"linux/amd64", "linux/arm64"}} {
		t.Run(fmt.Sprint(len(platforms)), func(t *testing.T) {
			r := newReg(t)
			var bs []Base
			for _, p := range platforms {
				bs = append(bs, scratch(p))
			}
			img, err := Build(bs, []Built{layer(t, "app", "", Entry{Text: text("x"), To: "/x"})}, Settings{})
			if err != nil {
				t.Fatal(err)
			}
			ref, c := tag(t, r.host+"/app:1"), client(nil)
			if _, err := img.Push(ctx, &Bases{Client: c}, ref, silent); err != nil {
				t.Fatal(err)
			}
			bill := Document{Type: CycloneDX, Content: []byte(`{"components":[]}`)}
			how := Document{Type: InToto, Content: []byte(`{"_type":"x"}`)}
			index := "app/manifests/" + strings.Replace(img.Digest.String(), ":", "-", 1)
			for range 2 { // the second changes nothing
				if err := img.Attach(ctx, c, ref.Context(), []Document{bill, how}); err != nil {
					t.Fatal(err)
				}
			}
			// This registry does not list referrers itself: they are in the index at the tag.
			var listed struct{ Manifests []descriptor }
			fetch(t, r, index, &listed)
			if len(listed.Manifests) != 2 || listed.Manifests[0].ArtifactType != CycloneDX || listed.Manifests[1].ArtifactType != InToto {
				t.Fatalf("listed: %+v", listed)
			}
			for i, want := range []Document{bill, how} {
				var a artifact
				fetch(t, r, "app/manifests/"+listed.Manifests[i].Digest.String(), &a)
				var body string
				fetch(t, r, "app/blobs/"+a.Layers[0].Digest.String(), &body)
				if a.ArtifactType != want.Type || a.Subject.Digest != img.Digest || a.Config.MediaType != emptyType || body != string(want.Content) {
					t.Errorf("%+v holding %s", a, body)
				}
			}
			// Another document joins those there.
			if err := img.Attach(ctx, c, ref.Context(), []Document{{Type: "text/plain", Content: []byte("note")}}); err != nil {
				t.Fatal(err)
			}
			if fetch(t, r, index, &listed); len(listed.Manifests) != 3 {
				t.Errorf("then: %+v", listed)
			}
		})
	}
}

// A registry that lists referrers itself says so, and gets no index.
func TestAttachWhereListed(t *testing.T) {
	r := newReg(t)
	inner := r.Config.Handler
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Method == http.MethodPut && strings.Contains(q.URL.Path, "/manifests/") {
			b, _ := io.ReadAll(q.Body)
			q.Body = io.NopCloser(bytes.NewReader(b))
			var m struct{ Subject *v1.Descriptor }
			if json.Unmarshal(b, &m) == nil && m.Subject != nil {
				w.Header().Set("OCI-Subject", m.Subject.Digest.String())
			}
		}
		inner.ServeHTTP(w, q)
	}))
	defer front.Close()
	img, err := Build([]Base{scratch("linux/amd64")}, []Built{layer(t, "app", "", Entry{Text: text("x"), To: "/x"})}, Settings{})
	if err != nil {
		t.Fatal(err)
	}
	ref, c := tag(t, strings.TrimPrefix(front.URL, "http://")+"/app:1"), client(nil)
	if _, err := img.Push(context.Background(), &Bases{Client: c}, ref, silent); err != nil {
		t.Fatal(err)
	}
	if err := img.Attach(context.Background(), c, ref.Context(), []Document{{Type: InToto, Content: []byte("{}")}}); err != nil {
		t.Fatal(err)
	}
	if n := r.count("PUT", "/manifests/sha256-"); n != 0 {
		t.Errorf("%d indexes written", n)
	}
}

func TestProvenance(t *testing.T) {
	base := scratch("linux/amd64")
	img, err := Build([]Base{base}, []Built{layer(t, "app", "", Entry{Text: text("x"), To: "/x"})}, Settings{})
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	from := Origin{Member: "shop", Version: "1.0", Jk: "9.9", Bases: []Base{{Ref: "bellsoft/jre:25", Digest: "sha256:" + hash}},
		Holds: []Document{{Type: CycloneDX, Content: []byte(`{"components":[{"purl":"pkg:x/b@2"},{"name":"no purl"},{"purl":"pkg:x/a@1","hashes":[{"alg":"MD5","content":"0"},{"alg":"SHA-256","content":"` + hash + `"}]}]}`)}, {Type: "text/plain", Content: []byte("not JSON")}}}
	ref := tag(t, "127.0.0.1:5000/shop:1")
	d, err := img.Provenance(ref, from)
	if err != nil || d.Type != InToto {
		t.Fatal(d.Type, err)
	}
	var said struct {
		Subject []struct {
			Name   string
			Digest map[string]string
		}
		Predicate struct {
			BuildDefinition struct {
				ExternalParameters, InternalParameters map[string]string
				ResolvedDependencies                   []material
			}
		}
	}
	if err := json.Unmarshal(d.Content, &said); err != nil {
		t.Fatal(err)
	}
	if said.Subject[0].Name != "127.0.0.1:5000/shop" || said.Subject[0].Digest["sha256"] != img.Digest.Hex {
		t.Errorf("subject %+v", said.Subject)
	}
	b := said.Predicate.BuildDefinition
	if b.ExternalParameters["command"] != "jk image" || b.InternalParameters["jkVersion"] != "9.9" {
		t.Errorf("parameters %+v", b)
	}
	var got []string
	for _, m := range b.ResolvedDependencies {
		got = append(got, m.URI+" "+m.Digest["sha256"])
	}
	if want := []string{"pkg:docker/docker.io/bellsoft/jre " + hash, "pkg:x/a@1 " + hash, "pkg:x/b@2 "}; strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("built from %q", got)
	}
	if again, _ := img.Provenance(ref, from); !bytes.Equal(again.Content, d.Content) {
		t.Error("the same image has two statements")
	}
	if _, err := img.Provenance(ref, Origin{Holds: []Document{{Type: CycloneDX, Content: []byte("x")}}}); err == nil {
		t.Error("a bill that is none is taken")
	}
}
