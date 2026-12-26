package notices

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mitText = "MIT License\n\nPermission is hereby granted, free of charge, to any person obtaining a copy of this software.\n" +
	"The above copyright notice and this permission notice shall be included in all copies.\n"

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const npmLock = `{"lockfileVersion": 3, "packages": {
  "": {"name": "app", "dependencies": {"solid-js": "2.0.6"}},
  "node_modules/solid-js": {"version": "2.0.6", "resolved": "https://registry.npmjs.org/solid-js/-/solid-js-2.0.6.tgz", "license": "MIT"},
  "node_modules/@solidjs/web": {"version": "2.0.6", "resolved": "https://registry.npmjs.org/@solidjs/web/-/web-2.0.6.tgz", "license": "MIT"},
  "node_modules/solid-js/node_modules/@solidjs/web": {"version": "2.0.6", "license": "MIT"},
  "node_modules/eslint": {"version": "10.17.0", "license": "MIT", "dev": true},
  "node_modules/vite": {"version": "8.4.6", "license": "MIT", "dev": true},
  "node_modules/fsevents": {"version": "2.3.3", "license": "MIT", "devOptional": true, "optional": true}}}`

// The shipped packages, and Vite, whose runtime is in every bundle, come from the lock file, and their texts from the installed packages once
// and from the committed directory from then on.
func TestNpm(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"package-lock.json":                      npmLock,
		"licenses/gone@1.0.0/LICENSE":            mitText,
		"node_modules/vite/package.json":         `{"version": "8.4.6"}`,
		"node_modules/vite/LICENSE.md":           mitText,
		"node_modules/solid-js/package.json":     `{"version": "2.0.6"}`,
		"node_modules/solid-js/LICENSE":          mitText,
		"node_modules/@solidjs/web/package.json": `{"version": "2.0.6"}`,
		"node_modules/@solidjs/web/LICENSE.md":   mitText,
	})
	_, err := Npm(dir)
	for _, want := range []string{"no licence text for solid-js@2.0.6", "no licence text for @solidjs/web@2.0.6", "gone@1.0.0 has a licence text and is not shipped"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("before the texts: %v, want %q", err, want)
		}
	}
	if err := SyncNpmTexts(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	cs, err := Npm(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range cs {
		names = append(names, c.Name)
	}
	if got := strings.Join(names, " "); got != "@solidjs/web solid-js vite" {
		t.Errorf("shipped %s", got)
	}
	if c := cs[1]; c.Version != "2.0.6" || c.License != "MIT" || !strings.HasSuffix(c.Source, "solid-js-2.0.6.tgz") || len(c.Texts) != 1 {
		t.Errorf("solid-js: %+v", c)
	}

	// Another version in the lock file: its text is missing, and the installed one is not it.
	writeFiles(t, dir, map[string]string{
		"package-lock.json":                  strings.ReplaceAll(npmLock, "2.0.6", "2.0.7"),
		"node_modules/solid-js/package.json": `{"version": "2.0.6"}`,
	})
	if err := SyncNpmTexts(dir); err == nil || !strings.Contains(err.Error(), "@solidjs/web@2.0.7 is not installed") {
		t.Errorf("a version that is not installed: %v", err)
	}
}

func TestFirstLicense(t *testing.T) {
	const apache = "Licensed under the Apache License, Version 2.0 (the \"License\");\n"
	for _, c := range []struct{ name, text, want string }{
		{"its own alone", mitText, "MIT"},
		{"its own, then a part's", mitText + "\n---\n\nPortions are Adobe's:\n\n" + apache, "MIT"},
		{"the other way round", apache + "\n---\n\n" + mitText, "Apache-2.0"},
		{"none known", "All rights reserved.\n", ""},
	} {
		if got := firstLicense([]Text{{Name: "LICENSE", Body: c.text}}); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestNpmLicenceNamedAndTextDiffer(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"package-lock.json":           `{"lockfileVersion": 3, "packages": {"node_modules/a": {"version": "1.0.0", "license": "Apache-2.0"}}}`,
		"licenses/a@1.0.0/LICENSE.md": mitText,
	})
	if _, err := Npm(dir); err == nil || !strings.Contains(err.Error(), `a@1.0.0 names the licence "Apache-2.0", its text is "MIT"`) {
		t.Errorf("got %v", err)
	}
}

func TestBareChoice(t *testing.T) {
	for in, want := range map[string]string{
		"MIT":                               "MIT",
		"(MPL-2.0 OR Apache-2.0)":           "MPL-2.0 OR Apache-2.0",
		"(MIT OR Apache-2.0) AND (0BSD)":    "(MIT OR Apache-2.0) AND (0BSD)",
		"(MIT OR Apache-2.0) AND CC-BY-4.0": "(MIT OR Apache-2.0) AND CC-BY-4.0",
	} {
		if got := bareChoice(in); got != want {
			t.Errorf("bareChoice(%q) = %q, want %q", in, got, want)
		}
	}
}
