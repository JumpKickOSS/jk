package dist

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeSDKModule(t *testing.T, root, artifact, built string) string {
	t.Helper()
	mod := filepath.Join(root, artifact)
	target := filepath.Join(mod, "target")
	_ = os.MkdirAll(target, 0o755)
	dep := ""
	if artifact == "jk-plugin-sdk" {
		dep = "<dependencies><dependency>\n      <groupId>cc.jumpkick</groupId>\n      <artifactId>jk-host</artifactId>\n      <version>" + built + "</version>\n    </dependency></dependencies>"
	}
	files := map[string]string{
		artifact + "-" + built + ".jar":         "jar " + artifact,
		artifact + "-" + built + "-sources.jar": "src " + artifact,
		artifact + "-" + built + ".pom":         "<project>\n  <groupId>cc.jumpkick</groupId>\n  <artifactId>" + artifact + "</artifactId>\n  <version>" + built + "</version>\n  " + dep + "\n</project>\n",
	}
	for n, b := range files {
		if err := os.WriteFile(filepath.Join(target, n), []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return mod
}

// The SDK in Maven's layout at the release's version, with sidecars and metadata that keeps the
// versions already published; a snapshot build is refused unless a rehearsal allows it.
func TestStageSDK(t *testing.T) {
	root := t.TempDir()
	mods := map[string]string{}
	for _, a := range SDKArtifacts {
		mods[a] = fakeSDKModule(t, root, a, "1.2.3-SNAPSHOT")
	}
	out := filepath.Join(t.TempDir(), "repo")
	if _, err := StageSDK(context.Background(), SDKOptions{Version: "1.2.3", Modules: mods, Out: out}); err == nil || !strings.Contains(err.Error(), "clean checkout of the tag v1.2.3") {
		t.Fatalf("a snapshot build: %v", err)
	}
	published := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<metadata><groupId>cc.jumpkick</groupId><artifactId>jk-plugin-sdk</artifactId><versioning><latest>0.60.0</latest><release>0.60.0</release><versions><version>0.53.0</version><version>0.60.0</version></versions></versioning></metadata>`)
	files, err := StageSDK(context.Background(), SDKOptions{Version: "1.2.3", Modules: mods, Out: out, AllowSnapshot: true,
		Existing: func(_ context.Context, rel string) ([]byte, error) {
			if rel == "cc/jumpkick/jk-plugin-sdk/maven-metadata.xml" {
				return published, nil
			}
			return nil, os.ErrNotExist
		}})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"cc/jumpkick/jk-plugin-sdk/1.2.3/jk-plugin-sdk-1.2.3.jar", "cc/jumpkick/jk-plugin-sdk/1.2.3/jk-plugin-sdk-1.2.3-sources.jar",
		"cc/jumpkick/jk-plugin-sdk/1.2.3/jk-plugin-sdk-1.2.3.pom.sha1", "cc/jumpkick/jk-host/1.2.3/jk-host-1.2.3.jar.sha256",
		"cc/jumpkick/jk-host/maven-metadata.xml", "cc/jumpkick/jk-plugin-sdk/maven-metadata.xml.md5"} {
		if _, ok := files[f]; !ok {
			t.Errorf("no %s", f)
		}
	}
	pom, _ := os.ReadFile(filepath.Join(out, "cc/jumpkick/jk-plugin-sdk/1.2.3/jk-plugin-sdk-1.2.3.pom"))
	if strings.Contains(string(pom), "SNAPSHOT") || strings.Count(string(pom), "<version>1.2.3</version>") != 2 {
		t.Errorf("pom:\n%s", pom)
	}
	meta, _ := os.ReadFile(filepath.Join(out, "cc/jumpkick/jk-plugin-sdk/maven-metadata.xml"))
	for _, want := range []string{"<version>0.53.0</version>", "<version>0.60.0</version>", "<version>1.2.3</version>", "<release>1.2.3</release>"} {
		if !strings.Contains(string(meta), want) {
			t.Errorf("metadata lacks %s:\n%s", want, meta)
		}
	}
	m := string(RepoManifest(files))
	if !strings.Contains(m, "  cc/jumpkick/jk-host/1.2.3/jk-host-1.2.3.jar\n") || strings.Count(m, "\n") != len(files) {
		t.Errorf("manifest:\n%s", m)
	}
	if _, err := StageSDK(context.Background(), SDKOptions{Version: "1.2.3", Modules: mods, Out: out, AllowSnapshot: true,
		Existing: func(context.Context, string) ([]byte, error) { return nil, os.ErrPermission }}); err == nil {
		t.Error("an unreadable published metadata was taken for none")
	}
}

// jk-plugin-sdk 0.70.0 and 0.70.1 were published with jk-host at compile scope and again at test
// scope; Maven and jk read the last, and plugins built on the SDK lost jk-host at run time
// (JK-SKECW). The staging drops the test-scoped edges, which no consumer reads, and refuses a POM
// that still names a coordinate twice or no compile edge onto jk-host.
func TestStageSDKPOMKeepsTheHostEdge(t *testing.T) {
	const released = `<project>
  <groupId>cc.jumpkick</groupId>
  <artifactId>jk-plugin-sdk</artifactId>
  <version>1.2.3</version>
  <dependencies>
    <dependency>
      <groupId>cc.jumpkick</groupId>
      <artifactId>jk-host</artifactId>
      <version>1.2.3</version>
    </dependency>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>6.1.3</version>
      <scope>test</scope>
    </dependency>
    <dependency>
      <groupId>cc.jumpkick</groupId>
      <artifactId>jk-host</artifactId>
      <version>1.2.3</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
</project>
`
	got := string(dropTestScoped([]byte(released)))
	if strings.Count(got, "<artifactId>jk-host</artifactId>") != 1 || strings.Contains(got, "<scope>") || strings.Contains(got, "junit") {
		t.Fatalf("test-scoped edges kept:\n%s", got)
	}
	if strings.Contains(got, "\n\n") || !strings.Contains(got, "    </dependency>\n  </dependencies>") {
		t.Errorf("the blocks' lines are left behind:\n%s", got)
	}
	if err := checkSDKPOM("jk-plugin-sdk", "1.2.3", []byte(got)); err != nil {
		t.Errorf("the staged POM: %v", err)
	}
	if err := checkSDKPOM("jk-plugin-sdk", "1.2.3", []byte(released)); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("the released POM, unstaged: %v", err)
	}
	noHost := strings.Replace(got, "jk-host", "jk-other", 1)
	if err := checkSDKPOM("jk-plugin-sdk", "1.2.3", []byte(noHost)); err == nil || !strings.Contains(err.Error(), "does not depend on cc.jumpkick:jk-host") {
		t.Errorf("no host edge: %v", err)
	}
	provided := strings.Replace(got, "<version>1.2.3</version>\n    </dependency>", "<version>1.2.3</version>\n      <scope>provided</scope>\n    </dependency>", 1)
	if err := checkSDKPOM("jk-plugin-sdk", "1.2.3", []byte(provided)); err == nil || !strings.Contains(err.Error(), "provided scope") {
		t.Errorf("a provided host edge: %v", err)
	}
	if err := checkSDKPOM("jk-host", "1.2.3", []byte("<project><dependencies/></project>")); err != nil {
		t.Errorf("jk-host depends on no SDK artifact: %v", err)
	}

	// Through StageSDK: the staged jk-plugin-sdk POM is the released one without its test edges.
	root := t.TempDir()
	mods := map[string]string{}
	for _, a := range SDKArtifacts {
		mods[a] = fakeSDKModule(t, root, a, "1.2.3")
	}
	if err := os.WriteFile(filepath.Join(mods["jk-plugin-sdk"], "target", "jk-plugin-sdk-1.2.3.pom"), []byte(released), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "repo")
	if _, err := StageSDK(context.Background(), SDKOptions{Version: "1.2.3", Modules: mods, Out: out}); err != nil {
		t.Fatal(err)
	}
	staged, _ := os.ReadFile(filepath.Join(out, "cc/jumpkick/jk-plugin-sdk/1.2.3/jk-plugin-sdk-1.2.3.pom"))
	if string(staged) != got {
		t.Errorf("staged:\n%s", staged)
	}
}
