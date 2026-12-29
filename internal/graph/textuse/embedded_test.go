package textuse

import (
	"regexp"
	"slices"
	"testing"
)

const (
	astro = "---\nimport { TITLE } from '../consts';\nconst size = 1; // TITLE again\n---\n<!-- TITLE -->\n<h1 class=\"TITLE\">{TITLE}</h1>\n<p>TITLE in prose</p>\n<Base title={TITLE} />\n<style>.TITLE { color: red }</style>\n"
	// svelte: an action named by a directive, a store read through its name, a component.
	svelte = "<script lang=\"ts\">\n  import { tooltip, count, Card } from \"$lib/ui\";\n</script>\n<p use:tooltip>{$count} of count</p>\n<Card on:click={() => count.set(`${count}`)} />\n"
	mdx    = "---\ntitle: Card\n---\nimport { Card } from '../ui'\n\n# Card\n\nA `Card` holds a Card.\n\n<Card n={size} />\n\n```js\nimport { Card } from 'x'\nCard()\n```\n"
	page   = "<html><body><p>start the page</p>\n<script type=\"application/json\">{\"start\": 1}</script>\n<script type=\"module\">\nimport { start } from \"/src/main.ts\";\nstart(\"start it\", \"start\");\n</script>\n<button onclick=\"start()\">start</button></body></html>\n"
	other  = "import { start } from './main'\n/* start */ start()\n"
)

func TestEmbeds(t *testing.T) {
	pattern := regexp.MustCompile(`<script\b|\bimport\s[^;]*\bfrom\s*['"]`)
	for _, c := range []struct {
		path, text string
		want       bool
	}{
		{"a.astro", astro, true}, {"a.svelte", svelte, true}, {"a.mdx", mdx, true}, {"a.html", page, true}, {"a.unheard", other, true},
		{"a.html", "<p>import nothing</p>", false},
		{"README.md", "# x\n\n```ts\nimport { a } from 'b'\n```\nWrite `import a from 'b'`.\n\n    import { a } from 'b'\n", false},
		{"docs/page.md", "# x\n\n<script setup>\nimport { a } from 'b'\n</script>\n", true},
		{"notes.txt", other, false}, {"fix.patch", other, false}, {"LICENSE", "Permission is granted", false},
	} {
		if got := Embeds(c.path, []byte(c.text), []string{"<script", "import"}, pattern); got != c.want {
			t.Errorf("%s %q: %v, want %v", c.path, c.text, got, c.want)
		}
	}
}

func TestEmbeddedNames(t *testing.T) {
	for _, c := range []struct {
		path, text, name string
		want             []int
	}{
		{"a.astro", astro, "TITLE", []int{2, 6, 8}},
		{"a.astro", astro, "Base", []int{8}},
		{"a.astro", astro, "size", []int{3}},
		{"a.svelte", svelte, "tooltip", []int{2, 4}},
		{"a.svelte", svelte, "count", []int{2, 4, 5}},
		{"a.svelte", svelte, "Card", []int{2, 5}},
		{"a.svelte", svelte, "of", nil},
		{"a.mdx", mdx, "Card", []int{4, 10}},
		{"a.mdx", mdx, "holds", nil},
		{"a.html", page, "start", []int{4, 5, 7}},
		{"a.unheard", other, "start", []int{1, 2}},
		{"a.unheard", other, "star", nil},
	} {
		if got := EmbeddedNames(c.path, []byte(c.text), []string{c.name}); !slices.Equal(got, c.want) {
			t.Errorf("%s of %s: %v, want %v", c.name, c.path, got, c.want)
		}
	}
}

func TestEmbeddedPaths(t *testing.T) {
	for _, c := range []struct {
		name, path, text, file string
		want                   []int
	}{
		{"relative", "src/pages/a.astro", astro, "src/consts.ts", []int{2}},
		{"relative, to another", "src/pages/deep/a.astro", astro, "src/consts.ts", nil},
		{"an alias, a directory's index", "src/routes/a.svelte", svelte, "src/lib/ui/index.ts", []int{2}},
		{"from the root", "index.html", page, "src/main.ts", []int{4}},
		{"an element's src", "index.html", "<script type=\"module\" src=\"/src/main.ts\"></script>", "src/main.ts", []int{1}},
		{"with a query", "a/b.svelte", "<script>import u from './w.ts?url'</script>", "a/w.ts", []int{1}},
		{"a package of its name", "a/b.svelte", "<script>import u from 'w'</script>", "a/w.ts", nil},
	} {
		if got := EmbeddedPaths(c.path, []byte(c.text), []string{c.file}); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// What never closes ends with the text.
func TestEmbeddedUnclosed(t *testing.T) {
	for _, s := range []string{"<script>a('", "---\nx", "<a b={", "{`${", "<A b=\"", "<!-- a", "<", "<A", "<script", "{/*", "</", "{'a\nb"} {
		for _, p := range []string{"a.astro", "a.mdx", "a.x"} {
			EmbeddedNames(p, []byte(s+"</"), []string{"a", "b", "A"})
			EmbeddedNames(p, []byte(s), []string{"a", "b", "A"})
			EmbeddedPaths(p, []byte(s), []string{"a"})
		}
	}
}
