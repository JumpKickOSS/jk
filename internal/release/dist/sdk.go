package dist

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The plugin SDK a third-party plugin compiles against, published with each release into
// JumpKick's Maven repository (https://jumpkick.build/repo/, which the Java pack resolves the
// cc.jumpkick group from and from nowhere else), at the release's version:
//
//	<repo>/cc/jumpkick/<artifact>/<v>/<artifact>-<v>.jar, -sources.jar, .pom  (+ .sha1 .md5 .sha256)
//	<repo>/cc/jumpkick/<artifact>/maven-metadata.xml                            (every version)
//	<site>/<v>/jk-repo-<v>.sha256         "<hex>  <path under repo>" per file, listed in SHA256SUMS
//
// The jars and POMs are what the Java tree's build wrote for each module (target/), at the
// release's version: a clean checkout of the tag builds them unsuffixed. jk-repo-<v>.sha256 is
// signed with the release (SHA256SUMS lists it), so a mirror of the repository is checked against
// the release key, as the Java-only jk's repository was.

// SDKGroup is the Maven group of the SDK.
const SDKGroup = "cc.jumpkick"

// SDKArtifacts are the modules a plugin's build names, in dependency order: jk-plugin-sdk's POM
// depends on jk-host.
var SDKArtifacts = []string{"jk-host", "jk-plugin-sdk"}

// RepoManifestName is the release file listing the repository files of version.
func RepoManifestName(version string) string { return "jk-repo-" + version + ".sha256" }

// SDKOptions is one SDK staging.
type SDKOptions struct {
	Version string
	// Modules maps an artifact to the module directory whose target/ holds its build.
	Modules map[string]string
	// Out is the repository root the files are laid into.
	Out string
	// AllowSnapshot takes <artifact>-<v>-SNAPSHOT files (a build that was not of the tag) and
	// publishes them as <v>: a rehearsal only.
	AllowSnapshot bool
	// Existing reads a published maven-metadata.xml (rel is its path under the repository), nil
	// when there is none; its versions are kept beside this one.
	Existing func(ctx context.Context, rel string) ([]byte, error)
}

var pomVersion = regexp.MustCompile(`(<groupId>cc\.jumpkick</groupId>\s*<artifactId>[^<]+</artifactId>\s*<version>)([^<]+)(</version>)`)

// StageSDK lays the SDK of o.Version into o.Out and returns the files written (paths under
// o.Out, slash-separated, sorted) with their SHA-256.
func StageSDK(ctx context.Context, o SDKOptions) (map[string]string, error) {
	if !versionOK(o.Version) {
		return nil, fmt.Errorf("version %q", o.Version)
	}
	out := map[string]string{}
	for _, a := range SDKArtifacts {
		mod, ok := o.Modules[a]
		if !ok {
			return nil, fmt.Errorf("no module for %s", a)
		}
		target := filepath.Join(mod, "target")
		built := o.Version
		if _, err := os.Stat(filepath.Join(target, a+"-"+built+".jar")); err != nil {
			if !o.AllowSnapshot {
				return nil, fmt.Errorf("%s has no %s-%s.jar: build the SDK from a clean checkout of the tag v%s", target, a, o.Version, o.Version)
			}
			built = o.Version + "-SNAPSHOT"
		}
		dir := filepath.Join(o.Out, "cc", "jumpkick", a, o.Version)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		for _, suffix := range []string{".jar", "-sources.jar", ".pom"} {
			src := filepath.Join(target, a+"-"+built+suffix)
			b, err := os.ReadFile(src)
			if err != nil {
				return nil, fmt.Errorf("the SDK needs %s: %w", src, err)
			}
			if suffix == ".pom" {
				b = pomVersion.ReplaceAll(b, []byte("${1}"+o.Version+"${3}"))
				if bytes.Contains(b, []byte("-SNAPSHOT")) {
					return nil, fmt.Errorf("%s still names a snapshot after the version is set", src)
				}
				if !bytes.Contains(b, []byte("<artifactId>"+a+"</artifactId>\n  <version>"+o.Version+"</version>")) {
					return nil, fmt.Errorf("%s is not the POM of %s:%s:%s", src, SDKGroup, a, o.Version)
				}
				b = dropTestScoped(b)
				if err := checkSDKPOM(a, o.Version, b); err != nil {
					return nil, fmt.Errorf("%s: %w", src, err)
				}
			}
			name := a + "-" + o.Version + suffix
			if err := writeWithSums(dir, name, b, out, o.Out); err != nil {
				return nil, err
			}
		}
		rel := "cc/jumpkick/" + a + "/maven-metadata.xml"
		var old []byte
		if o.Existing != nil {
			var err error
			old, err = o.Existing(ctx, rel)
			// Only a file that is not there starts a new list: any other failure would publish
			// metadata that forgets the versions already served.
			if err != nil && !errors.Is(err, os.ErrNotExist) && !strings.Contains(err.Error(), "404") {
				return nil, fmt.Errorf("reading the published %s: %w", rel, err)
			}
		}
		meta, err := MavenMetadata(a, o.Version, old)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
		if err := writeWithSums(filepath.Dir(dir), "maven-metadata.xml", meta, out, o.Out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// dropTestScoped is pom without the <dependency> blocks of test scope. A consumer never reads a
// test-scoped edge (Maven does not follow one), but a POM that declares a coordinate twice is read
// as its last declaration: jk-plugin-sdk 0.70.0 and 0.70.1 named jk-host at compile scope and
// again at test scope (the tree's `fixtures = true` edge), and every plugin built on them lost
// jk-host at run time (JK-SKECW). The tree's POM writer no longer writes the repeat; the build
// that writes the SDK's POM is the pinned Java jk's, so the staging drops what no consumer reads.
func dropTestScoped(pom []byte) []byte {
	var out bytes.Buffer
	rest := pom
	for {
		i := bytes.Index(rest, []byte("<dependency>"))
		if i < 0 {
			out.Write(rest)
			return out.Bytes()
		}
		j := bytes.Index(rest[i:], []byte("</dependency>"))
		if j < 0 {
			out.Write(rest)
			return out.Bytes()
		}
		end := i + j + len("</dependency>")
		block := rest[i:end]
		if !bytes.Contains(block, []byte("<scope>test</scope>")) {
			out.Write(rest[:end])
			rest = rest[end:]
			continue
		}
		// The block's own line goes with it: back to the newline before, on to the one after.
		head := bytes.TrimRight(rest[:i], " \t")
		out.Write(head)
		rest = rest[end:]
		if w := out.Bytes(); len(rest) > 0 && rest[0] == '\n' && len(w) > 0 && w[len(w)-1] == '\n' {
			rest = rest[1:]
		}
	}
}

type pomDependency struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Type       string `xml:"type"`
	Classifier string `xml:"classifier"`
	Scope      string `xml:"scope"`
}

// checkSDKPOM refuses an SDK POM a consumer would read wrongly: one declaring a coordinate twice,
// or one of an artifact that does not depend, at compile scope and at version, on the SDK artifact
// before it in SDKArtifacts (jk-plugin-sdk's classes call jk-host's).
func checkSDKPOM(artifact, version string, pom []byte) error {
	var p struct {
		Dependencies []pomDependency `xml:"dependencies>dependency"`
	}
	if err := xml.Unmarshal(pom, &p); err != nil {
		return fmt.Errorf("the POM does not parse: %w", err)
	}
	seen := map[string]bool{}
	for _, d := range p.Dependencies {
		typ := d.Type
		if typ == "" {
			typ = "jar"
		}
		k := d.GroupID + ":" + d.ArtifactID + ":" + typ + ":" + d.Classifier
		if seen[k] {
			return fmt.Errorf("the POM declares %s twice: a consumer reads only the last", k)
		}
		seen[k] = true
	}
	i := slices.Index(SDKArtifacts, artifact)
	if i <= 0 {
		return nil
	}
	want := SDKArtifacts[i-1]
	for _, d := range p.Dependencies {
		if d.GroupID == SDKGroup && d.ArtifactID == want && d.Classifier == "" {
			if d.Scope != "" && d.Scope != "compile" {
				return fmt.Errorf("%s depends on %s at %s scope: a plugin built on it would not load %s's classes", artifact, want, d.Scope, want)
			}
			if d.Version != version {
				return fmt.Errorf("%s depends on %s %s, not %s", artifact, want, d.Version, version)
			}
			return nil
		}
	}
	return fmt.Errorf("%s does not depend on %s:%s: a plugin built on it would not load its classes", artifact, SDKGroup, want)
}

func versionOK(v string) bool { return regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(v) }

// writeWithSums writes name in dir with its .sha1, .md5 and .sha256 sidecars (what Maven clients
// read), recording each file's SHA-256 under its path from root.
// WriteWithSums writes b as dir/name with the .sha1, .md5 and .sha256 files the repository serves
// beside every file (a resolver refuses a file with none): the layout StageSDK publishes, for a
// test that stages a repository of its own.
func WriteWithSums(dir, name string, b []byte) error {
	return writeWithSums(dir, name, b, map[string]string{}, dir)
}

func writeWithSums(dir, name string, b []byte, out map[string]string, root string) error {
	s1 := sha1.Sum(b)
	m5 := md5.Sum(b)
	s2 := sha256.Sum256(b)
	files := map[string][]byte{
		name:             b,
		name + ".sha1":   []byte(hex.EncodeToString(s1[:])),
		name + ".md5":    []byte(hex.EncodeToString(m5[:])),
		name + ".sha256": []byte(hex.EncodeToString(s2[:])),
	}
	for n, data := range files {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		h := sha256.Sum256(data)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(h[:])
	}
	return nil
}

type mavenMetadata struct {
	XMLName    xml.Name `xml:"metadata"`
	GroupID    string   `xml:"groupId"`
	ArtifactID string   `xml:"artifactId"`
	Versioning struct {
		Latest      string   `xml:"latest"`
		Release     string   `xml:"release"`
		Versions    []string `xml:"versions>version"`
		LastUpdated string   `xml:"lastUpdated"`
	} `xml:"versioning"`
}

// MavenMetadata is artifact's maven-metadata.xml with version added to the versions old lists
// (nil: none), latest and release the highest. lastUpdated is fixed by the versions, so the file
// depends on its inputs alone.
func MavenMetadata(artifact, version string, old []byte) ([]byte, error) {
	var m mavenMetadata
	if len(old) > 0 {
		if err := xml.Unmarshal(old, &m); err != nil {
			return nil, err
		}
		if m.GroupID != SDKGroup || m.ArtifactID != artifact {
			return nil, fmt.Errorf("the published metadata is for %s:%s", m.GroupID, m.ArtifactID)
		}
	}
	m.GroupID, m.ArtifactID = SDKGroup, artifact
	vs := m.Versioning.Versions
	if !slices.Contains(vs, version) {
		vs = append(vs, version)
	}
	slices.SortFunc(vs, compareMaven)
	m.Versioning.Versions = vs
	high := vs[len(vs)-1]
	m.Versioning.Latest, m.Versioning.Release = high, high
	// The release's own day would make the file differ between two builds of one commit.
	m.Versioning.LastUpdated = time.Unix(0, 0).UTC().Format("20060102150405")
	b, err := xml.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), append(b, '\n')...), nil
}

func compareMaven(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		var x, y int
		_, ex := fmt.Sscan(pa[i], &x)
		_, ey := fmt.Sscan(pb[i], &y)
		if ex != nil || ey != nil {
			if c := strings.Compare(pa[i], pb[i]); c != 0 {
				return c
			}
			continue
		}
		if x != y {
			return x - y
		}
	}
	return len(pa) - len(pb)
}

// RepoManifest is jk-repo-<v>.sha256 for the files StageSDK wrote: sorted, one per line.
func RepoManifest(files map[string]string) []byte {
	var names []string
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	var b bytes.Buffer
	for _, n := range names {
		fmt.Fprintf(&b, "%s  %s\n", files[n], n)
	}
	return b.Bytes()
}
