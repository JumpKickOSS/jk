package syntactic

import (
	"bytes"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// blockString is a block as "<tag> lang setup? src? [content]".
func blockString(src []byte, b sfcBlock) string {
	s := b.tag + " " + b.lang
	if b.setup {
		s += " setup"
	}
	if b.external {
		s += " src"
	}
	return s + " [" + string(src[b.start:b.end]) + "]"
}

func TestScanSFC(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"script and template", "<script setup lang=\"ts\">\nconst a = 1\n</script>\n\n<template>\n  <div>{{ a }}</div>\n</template>\n",
			[]string{"script ts setup [\nconst a = 1\n]", "template  [\n  <div>{{ a }}</div>\n]"}},
		{"two scripts, style", "<script lang='ts'>\nexport default {}\n</script>\n<script setup lang=ts>\nlet b\n</script>\n<style scoped>\n.a { color: red }\n</style>\n",
			[]string{"script ts [\nexport default {}\n]", "script ts setup [\nlet b\n]", "style  [\n.a { color: red }\n]"}},
		{"nested templates", "<template>\n  <template v-if=\"x\"><b/></template>\n  <template v-else />\n</template>\n<script>\nlet c\n</script>\n",
			[]string{"template  [\n  <template v-if=\"x\"><b/></template>\n  <template v-else />\n]", "script  [\nlet c\n]"}},
		{"a closing tag in a template string, comments", "<!-- <script>no</script> -->\n<template><!-- </template> --><p>a</p></template>\n<script>\nconst s = '<div></div>'\n</script>\n",
			[]string{"template  [<!-- </template> --><p>a</p>]", "script  [\nconst s = '<div></div>'\n]"}},
		{"script content holding markup", "<script setup lang=\"tsx\">\nconst v = <div>{'</scrip'}</div>\n</SCRIPT >\n",
			[]string{"script tsx setup [\nconst v = <div>{'</scrip'}</div>\n]"}},
		{"external script, custom block", "<script src=\"./a.ts\"></script>\n<i18n lang=\"json\">{\"a\": 1}</i18n>\n",
			[]string{"script  src []", "i18n json [{\"a\": 1}]"}},
		{"unclosed script", "<template><p/></template>\n<script>\nlet d",
			[]string{"template  [<p/>]", "script  [\nlet d]"}},
		{"attributes of every form", "<script setup generic=\"T extends Record<string, unknown>\" lang=\"ts\" >\nlet e\n</script>",
			[]string{"script ts setup [\nlet e\n]"}},
		{"CRLF", "<template>\r\n  <p/>\r\n</template>\r\n<script setup lang=\"ts\">\r\nlet f\r\n</script>\r\n",
			[]string{"template  [\r\n  <p/>\r\n]", "script ts setup [\r\nlet f\r\n]"}},
		{"empty and text only", "just text < 3", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			got := strs(scanSFC(src), func(b sfcBlock) string { return blockString(src, b) })
			if strings.Join(got, "\n---\n") != strings.Join(tc.want, "\n---\n") {
				t.Errorf("got:\n  %q\nwant:\n  %q", got, tc.want)
			}
		})
	}
}

func TestSFCScripts(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		lang      language
		n         int
		ok        bool
	}{
		{"no lang is JavaScript", "<script>let a</script>", langJS, 1, true},
		{"js", "<script lang=\"js\">let a</script>", langJS, 1, true},
		{"jsx parses as JavaScript", "<script lang=\"jsx\">let a = <b/></script>", langJS, 1, true},
		{"ts", "<script lang=\"ts\">let a</script><script setup lang=\"ts\">let b</script>", langTS, 2, true},
		{"tsx", "<script setup lang=\"tsx\">let a</script>", langTSX, 1, true},
		{"ts beside tsx is tsx", "<script lang=\"ts\">let a</script><script setup lang=\"tsx\">let b</script>", langTSX, 2, true},
		{"external scripts are not read", "<script src=\"a.ts\"></script><script setup lang=\"ts\">let b</script>", langTS, 1, true},
		{"another language", "<script lang=\"coffee\">a = 1</script>", 0, 0, false},
		{"template only", "<template><p/></template>", langJS, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scripts, l, ok := sfcScripts(scanSFC([]byte(tc.src)))
			if ok != tc.ok || len(scripts) != tc.n || ok && l != tc.lang {
				t.Errorf("got %d scripts, %v, %v; want %d, %v, %v", len(scripts), langNames[l], ok, tc.n, langNames[tc.lang], tc.ok)
			}
		})
	}
}

func TestSFCCodeKeepsPositions(t *testing.T) {
	src := []byte("<template>\r\n  <p>é {{ x }}</p>\r\n</template>\r\n<script setup lang=\"ts\">const x = 1\r\n</script>\r\n<style>\n.é{}\n</style>")
	scripts, _, _ := sfcScripts(scanSFC(src))
	code := sfcCode(src, scripts)
	if len(code) != len(src) {
		t.Fatalf("length %d, want %d", len(code), len(src))
	}
	if bytes.Count(code, []byte("\n")) != bytes.Count(src, []byte("\n")) || bytes.Count(code, []byte("\r")) != bytes.Count(src, []byte("\r")) {
		t.Errorf("line ends differ:\n%q", code)
	}
	at := bytes.Index(src, []byte("const x"))
	if !bytes.HasPrefix(code[at:], []byte("const x = 1\r\n")) {
		t.Errorf("the script moved: %q", code)
	}
	if strings.TrimSpace(string(code)) != "const x = 1" {
		t.Errorf("markup left in the code: %q", code)
	}
}

func TestVueComponent(t *testing.T) {
	src := "<template>\n" + // 1
		"  <button @click=\"save\">{{ label }}</button>\n" + // 2
		"</template>\n" + // 3
		"\n" + // 4
		"<script lang=\"ts\">\n" + // 5
		"export interface Props { label: string }\n" + // 6
		"</script>\n" + // 7
		"\n" + // 8
		"<script setup lang=\"ts\">\n" + // 9
		"import { format } from '../lib/money'\n" + // 10
		"import Child from './Child.vue'\n" + // 11
		"const props = defineProps<Props>()\n" + // 12
		"function save(): void { format(props.label) }\n" + // 13
		"</script>\n" // 14
	for _, eol := range []string{"\n", "\r\n"} {
		name := map[string]string{"\n": "LF", "\r\n": "CRLF"}[eol]
		t.Run(name, func(t *testing.T) {
			f := extract(t, testOptions, "web/src/ui/Save.vue", []byte(strings.ReplaceAll(src, "\n", eol)))
			if f.Extractor != "vue-syntax" || f.Files[0].Partial {
				t.Errorf("extractor %q, partial %v", f.Extractor, f.Files[0].Partial)
			}
			if !strings.HasPrefix(f.Decls[0].Symbol, "ts npm shop-web 1.0.0 `src/ui/Save.vue`/") {
				t.Errorf("symbol %q: want the component's module, its path with its extension", f.Decls[0].Symbol)
			}
			contains(t, "declarations", globalDecls(f), []string{
				"default. constant/component default public 1:2-10 ^",
				"Props# interface/interface Props public 6:18-23 ^",
				"Props#label. property label public 6:26-31 ^Props#",
				"props. constant props private 12:7-12 ^",
				"save(). function save private 13:10-14 ^",
			})
			contains(t, "mentions", strs(f.Mentions, mentionString), []string{
				" module web/src/lib/money import 10:25-37",
				" qualified src/lib/money.format import 10:10-16",
				" module web/src/ui/Child.vue import 11:20-31",
			})
			contains(t, "refs", strs(f.Refs, refString), []string{
				"props. -> Props# type 12:27-32",
			})
		})
	}
}

// A component with no code it reads declares itself alone; a file with no block, nothing.
func TestVueComponentWithoutCode(t *testing.T) {
	for _, tc := range []struct{ src, decls string }{
		{"<template><p/></template>\n", "default. constant/component default public 1:2-10 ^"},
		{"\n<script lang=\"coffee\">a = 1</script>\n", "default. constant/component default public 2:2-8 ^"},
		{"", ""},
		{"text, no block", ""},
	} {
		f := extract(t, testOptions, "web/src/A.vue", []byte(tc.src))
		if got := strings.Join(globalDecls(f), "; "); got != tc.decls || len(f.Refs)+len(f.Mentions) != 0 || f.Files[0].Partial || f.Files[0].Digest != graph.Digest([]byte(tc.src)) {
			t.Errorf("%q: decls %q, %d refs, %d mentions, partial %v", tc.src, got, len(f.Refs), len(f.Mentions), f.Files[0].Partial)
		}
	}
}
