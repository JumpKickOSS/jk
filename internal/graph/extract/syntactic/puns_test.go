package syntactic

import (
	"strings"
	"testing"
)

// TestReadPuns reads, at each name marked in the source, whether it is a pun, of which form, and
// whether that is known.
func TestReadPuns(t *testing.T) {
	type at struct {
		word    string
		n       int // the n-th (0-based) occurrence of word
		pun     bool
		pattern bool
		known   bool
	}
	for _, tc := range []struct {
		name, path, src string
		at              []at
	}{
		{"object literal: the value read, the property named", "a.ts",
			"const origin = 1\nexport const o = { n: 2, origin }\n",
			[]at{{"origin", 0, false, false, true}, {"origin", 1, true, false, true}}},
		{"destructuring: the property read, the local declared", "a.ts",
			"export function f(o: { origin: number }) {\n  const { origin } = o\n  return origin\n}\n",
			[]at{{"origin", 1, true, true, true}, {"origin", 2, false, false, true}}},
		{"destructuring with a default, a parameter's", "a.js",
			"export function f({ origin = 1, other: o }) { return origin + o }\n",
			[]at{{"origin", 0, true, true, true}, {"other", 0, false, false, true}}},
		{"an assignment's pattern", "a.tsx",
			"let origin = 0\n;({ origin } = { origin: 2 })\n",
			[]at{{"origin", 1, true, true, true}, {"origin", 2, false, false, true}}},
		{"a component's script", "C.vue",
			"<template><p>{{ origin }}</p></template>\n<script setup lang=\"ts\">\nconst origin = 1\nconst o = { origin }\n</script>\n",
			[]at{{"origin", 0, false, false, true}, {"origin", 2, true, false, true}}},
		{"a component's template: its objects, a slot's pattern, a binding with no value", "C.vue",
			"<script setup lang=\"ts\">\nconst hue = 1\n</script>\n<template>\n<p :style=\"{ hue }\" :hue v-bind:hue.prop :x=\"hue\" hue @click=\"f({ hue }); hue++\">{{ g({ hue, a: { b: 1 } }) }} {{ hue }}</p>\n" +
				"<C #default=\"{ hue }\"><i v-for=\"({ hue }, i) of [{ hue }]\" /></C>\n</template>\n",
			[]at{{"hue", 1, true, false, true}, {"hue", 2, true, false, true}, {"hue", 3, true, false, true}, {"hue", 4, false, false, true},
				{"hue", 5, false, false, true}, {"hue", 6, true, false, true}, {"hue", 7, false, false, true}, {"hue", 8, true, false, true}, {"hue", 9, false, false, true},
				{"hue", 10, true, false, true}, {"hue", 11, true, false, true}, {"hue", 12, true, false, true}}},
		{"a component with a template alone", "C.vue", "<template><C :hue /></template>\n", []at{{"hue", 0, true, false, true}}},
		{"a syntax error around the name: unknown", "a.ts",
			"const origin = 1\nexport const o = { origin @@ }\n",
			[]at{{"origin", 1, false, false, false}}},
		{"Go and Java have none", "a.go",
			"package a\nvar origin = 1\nvar o = struct{ origin int }{origin}\n",
			[]at{{"origin", 2, false, false, true}}},
		{"a language not read: none", "a.py",
			"origin = 1\no = { origin }\n",
			[]at{{"origin", 1, false, false, true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ps, err := ReadPuns(tc.path, []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range tc.at {
				off := -1
				for range a.n + 1 {
					j := strings.Index(tc.src[off+1:], a.word)
					if j < 0 {
						t.Fatalf("no %s #%d", a.word, a.n)
					}
					off += 1 + j
				}
				u, pun, known := ps.At(off)
				if pun != a.pun || known != a.known || (pun && u.Pattern() != a.pattern) {
					t.Errorf("%s #%d: pun %v pattern %v known %v, want %v %v %v", a.word, a.n, pun, u.Pattern(), known, a.pun, a.pattern, a.known)
				}
			}
		})
	}
}

// TestPunApart writes a pun's two names apart, and keeps one name one.
func TestPunApart(t *testing.T) {
	if text, at := (Pun{kind: boundPun}).Apart("label", "title"); text != `label="title"` || at != 7 {
		t.Errorf("a binding with no value apart: %q, %d", text, at)
	}
	u := Pun{kind: punKinds["shorthand_property_identifier"]}
	for _, tc := range []struct {
		prop, value, text string
		at                int
	}{
		{"origin", "source", "origin: source", 8},
		{"start", "origin", "start: origin", 7},
		{"start", "start", "start", 0},
	} {
		if text, at := u.Apart(tc.prop, tc.value); text != tc.text || at != tc.at {
			t.Errorf("Apart(%s, %s) = %q, %d; want %q, %d", tc.prop, tc.value, text, at, tc.text, tc.at)
		}
	}
}
