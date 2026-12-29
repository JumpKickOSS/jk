package nodepack

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// vueUses is a project whose components use each other in every way a template, <script setup> and the
// options API have.
var vueUses = map[string]string{
	// With a plugin of the tooling's, as Vue Macros is one, for which the tooling makes the code of every
	// component again in each pass.
	"tsconfig.json": strings.TrimSuffix(vueFixture["tsconfig.json"], "}") + `,"vueCompilerOptions":{"plugins":["./volar.cjs"]}}`,
	"volar.cjs":     "let n = 0;\nmodule.exports = () => ({ name: 'local', version: 2.1, requiredCompilerOptions: ['x' + n++] });\n",
	"src/lib/item.ts": `export interface Item {
  label: string;
}
export function format(s: string): string {
  return s;
}
`,
	"src/components/Badge.vue": `<script setup lang="ts">
import type { Item } from '../lib/item';
const model = defineModel<string>();
const props = defineProps<{ label: string; wide?: boolean }>();
const emit = defineEmits<{ done: [n: number] }>();
defineSlots<{ extra(p: { item: Item }): unknown }>();
</script>

<template>
  <b @click="emit('done', 1)">{{ label }} {{ model }} {{ props.label }}</b>
  <slot name="extra" :item="{ label: 'z' }" />
</template>
`,
	"src/components/Setup.vue": `<script setup lang="ts">
import { ref } from 'vue';
import Badge from './Badge.vue';
import { format, type Item } from '../lib/item';
const title = ref('x');
const item: Item = { label: 'a' };
const rows = [item];
const spare = 1;
function save() { title.value = 'y'; }
</script>

<template>
  <button :class="title" @click="save">{{ title }}</button>
  <p v-if="title" @click="save()">{{ format(item.label) }}</p>
  <li v-for="row in rows" :key="row.label" v-text="row.label" />
  <Badge v-model="title" :label="title" wide @done="save"><template #extra="{ item: it }">{{ it.label }}</template></Badge>
  <input v-model="title" />
</template>
`,
	"src/components/Options.vue": `<script lang="ts">
import { defineComponent } from 'vue';
import Badge from './Badge.vue';
export default defineComponent({
  components: { Badge },
  props: { size: { type: Number, required: true } },
  data() { return { count: 0 }; },
  computed: { twice(): number { return this.count * 2; } },
  methods: { add() { this.count += this.size; } },
});
</script>

<template>
  <Badge :label="String(count)" @done="add" />
  <b @click="add()">{{ twice }} {{ size }}</b>
</template>
`,
	"src/components/Card.vue": `<script setup lang="ts">
import type { Item } from '../lib/item';
interface Props { label: string; subTitle?: string; wide?: boolean }
interface Emits { (e: 'close', n: number): void }
interface Events { done: [n: number]; 'update:open': [v: boolean] }
interface Slots { extra(p: { item: Item }): unknown }
withDefaults(defineProps<Props>(), { wide: false });
const emit = defineEmits<Events>();
const open = defineModel<boolean>('open');
defineSlots<Slots>();
defineExpose({ focus });
function focus() { emit('done', 1); }
</script>

<template>
  <b v-if="wide" @click="$emit('done', 2)">{{ label }} {{ subTitle }} {{ open }}</b>
  <slot name="extra" :item="{ label: 'z' }" />
</template>
`,
	"src/components/Page.vue": `<script setup lang="ts">
import { ref } from 'vue';
import Card from './Card.vue';
import * as lib from '../lib/item';
const card = ref<InstanceType<typeof Card>>();
const shown = ref(false);
const color = 'red';
const vFocus = { mounted() {} };
function close(n: number) { card.value?.focus(); return n; }
</script>

<template>
  <Card ref="card" label="a" :sub-title="lib.format('x')" wide v-model:open="shown" @done="close"><template #extra="{ item }">{{ item.label }}</template></Card>
  <Card label="b" @done="(n) => close(n)" @click="shown = !shown" />
  <component :is="Card" v-bind="{ label: 'c' }" />
  <i v-focus :style="{ color }" />
</template>

<style scoped>
.a { color: v-bind(color); }
</style>
`,
	"src/components/Kebab.vue": `<script lang="ts">
import { defineComponent, type PropType } from 'vue';
import MyCard from './Card.vue';
import Options from './Options.vue';
import Js from './Setup.vue';
import type { Item } from '../lib/item';
export default defineComponent({
  components: { MyCard, 'old-options': Options, Js },
  props: { firstItem: { type: Object as PropType<Item>, required: true }, plain: String },
  emits: { someDone(n: number) { return n > 0; } },
  setup(props) {
    const local = props.plain;
    function run() { return local; }
    return { local, run, twin: 2 };
  },
  methods: { fire() { this.$emit('someDone', 1); this.run(); } },
});
</script>

<template>
  <my-card sub-title="t" :label="firstItem.label" @done="fire"><template v-slot:extra="p">{{ p.item.label }}</template></my-card>
  <old-options :size="twin" v-if="local" @click="run" />
  <js />
</template>
`,
	"src/components/Outer.vue": `<script lang="ts">
export const shared = 1;
</script>
<script setup lang="ts" generic="T extends string">
import Kebab from './Kebab.vue';
import * as Parts from './parts';
import { Card as Shown } from './parts';
const { size = 1, name: called } = defineProps<{ size?: number; name: T }>();
const list = [{ label: 'a' }];
function done() {}
function over(e: Event) { return e; }
</script>

<template>
  <Kebab :first-item="list[0]!" plain="a" @some-done="done" @some-done.once="done()" />
  <Parts.Card label="a" /><Shown :label="called" />
  <p v-for="(l, i) of list" :key="i" :[called]="size" @mouseover.prevent="over" @click="() => { done(); }">{{ l.label + shared }}</p>
  <p v-else-if="size" v-bind:title="called" v-html="called" />
</template>
`,
	"src/components/parts.ts": `export { default as Card } from './Card.vue';
`,
	"src/main.ts": `import Setup from './components/Setup.vue';
import Options from './components/Options.vue';
export const all = [Setup, Options];
`,
}

// vueUsesWant is where the names of vueUses are used, by the end of their symbols: file, line and column.
var vueUsesWant = map[string]string{
	"Badge.vue`/default.":                       "Options 3:8 5:17 14:4 Setup 3:8 16:4 16:118",
	"Badge.vue`/default.emits.done.":            "Badge 10:20 Options 14:34 Setup 16:47",
	"Badge.vue`/default.label.":                 "Badge 10:34 10:64 Options 14:11 Setup 16:27",
	"Badge.vue`/default.slots.extra().":         "Badge 11:15 Setup 16:70",
	"Badge.vue`/default.slots.extra().(p)item.": "Badge 11:23 Setup 16:79",
	"Badge.vue`/default.wide.":                  "Setup 16:41",
	"Badge.vue`/emit.":                          "Badge 10:14",
	"Badge.vue`/model.":                         "Badge 10:46",
	"Badge.vue`/props.":                         "Badge 10:58",
	"Card.vue`/Events#done.":                    "Card 12:26 16:33 Kebab 21:52 Page 13:86 14:20",
	"Card.vue`/Props#label.":                    "Card 16:47 Kebab 21:27 Outer 16:15 16:35 Page 13:20 14:9 15:35",
	"Card.vue`/Props#subTitle.":                 "Card 16:59 Kebab 21:12 Page 13:31",
	"Card.vue`/Props#wide.":                     "Card 7:38 16:12 Page 13:59",
	"Card.vue`/Slots#extra().":                  "Card 17:15 Kebab 21:81 Page 13:110",
	"Card.vue`/default.":                        "Kebab 3:8 8:17 21:4 21:122 Outer 7:10 7:18 16:10 16:28 Page 3:8 5:38 13:4 13:156 14:4 15:19 parts 1:10 1:21",
	"Card.vue`/default.open.":                   "Page 13:72",
	"Card.vue`/focus().":                        "Card 11:16",
	"Card.vue`/open.":                           "Card 16:74",
	"Kebab.vue`/default.":                       "Outer 5:8 15:4",
	"Kebab.vue`/default.emits.someDone().":      "Kebab 16:35 Outer 15:44 15:62",
	"Kebab.vue`/default.fire().":                "Kebab 21:58",
	"Kebab.vue`/default.firstItem.":             "Kebab 21:34 Outer 15:11",
	"Kebab.vue`/default.plain.":                 "Kebab 12:25 Outer 15:33",
	"Kebab.vue`/default.twin.":                  "Kebab 22:23",
	"Options.vue`/default.":                     "Kebab 4:8 8:40 main 2:8 3:28",
	"Options.vue`/default.add().":               "Options 14:40 15:14",
	"Options.vue`/default.count.":               "Options 8:45 9:27 14:25",
	"Options.vue`/default.size.":                "Kebab 22:17 Options 9:41 15:36",
	"Options.vue`/default.twice().":             "Options 15:24",
	"Outer.vue`/default.name.":                  "Outer 8:19",
	"Outer.vue`/default.size.":                  "Outer 8:9",
	"Outer.vue`/shared.":                        "Outer 17:121",
	"Page.vue`/card.":                           "Page 9:29 13:14",
	"Page.vue`/close().":                        "Page 13:92 14:33",
	"Page.vue`/color.":                          "Page 16:24 20:20",
	"Page.vue`/shown.":                          "Page 13:78 14:51 14:60",
	"Page.vue`/vFocus.":                         "Page 16:6",
	"Setup.vue`/item.":                          "Setup 7:15 14:45",
	"Setup.vue`/rows.":                          "Setup 15:21",
	"Setup.vue`/save().":                        "Setup 13:34 14:27 16:53",
	"Setup.vue`/spare.":                         "",
	"Setup.vue`/title.":                         "Setup 9:19 13:19 13:43 14:12 16:19 16:34 17:19",
	"item`/Item#label.":                         "Badge 11:31 Card 17:31 Kebab 21:44 21:101 Page 13:135 Setup 6:22 14:50 15:37 15:56 16:97",
	"item`/format().":                           "Page 13:46 Setup 4:10 14:38",
}

// vueToolings are the seed's Vue fixtures, by the vue-tsc they hold: the last of each line jk reads.
var vueToolings = map[string]string{"vue20": "2.0", "vue21": "2.1", "vue22": "2.2", "vue30": "3.0", "vue31": "3.1", "vue32": "3.2", "vue33": "3.3", "vue": "3.4"}

// Each version's vue-tsc generates other code from a component; what the component declares and where that
// is used is the same with all of them, and after an edit.
func TestTSHostVueVersions(t *testing.T) {
	t.Parallel()
	for fixture, version := range vueToolings {
		t.Run(version, func(t *testing.T) {
			dir := vueProjectOn(t, fixture, vueUses)
			h := startTSHost(t, 1024)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			check := func(when string) {
				t.Helper()
				res, err := h.extract(ctx, dir, codeFiles(t, dir)...)
				if err != nil {
					t.Fatal(err)
				}
				if len(res.Diagnostics) > 0 {
					t.Fatalf("%s: %+v", when, res.Diagnostics)
				}
				frags := decodeFacts(t, res)
				declared := map[string]int{}
				for f, frag := range frags {
					if frag.Tier != graph.Exact || len(frag.Files[0].Gaps) > 0 {
						t.Errorf("%s: %s is %v, with gaps %+v", when, f, frag.Tier, frag.Files[0].Gaps)
					}
					for _, d := range frag.Decls {
						declared[d.Symbol]++
						if strings.Contains(d.Symbol+d.Name, "__VLS") {
							t.Errorf("%s: a declaration of generated code: %+v", when, d)
						}
					}
				}
				for name, want := range vueUsesWant {
					sym := "ts . . . `src/components/" + name
					if strings.HasPrefix(name, "item`") {
						sym = "ts . . . `src/lib/" + name
					}
					if n := declared[sym]; n != 1 {
						t.Errorf("%s: %s is declared %d times", when, name, n)
					}
					if got := usesByFile(frags, sym); got != want {
						t.Errorf("%s: %s is used at %q, want %q", when, name, got, want)
					}
				}
			}
			check("first")
			for _, f := range []string{"src/components/Setup.vue", "src/components/Card.vue"} {
				b, err := os.ReadFile(filepath.Join(dir, f))
				if err != nil {
					t.Fatal(err)
				}
				write(t, dir, map[string]string{f: string(b) + "<!-- edited -->\n"})
			}
			check("after an edit")
			// The components that import what is edited are read again and stand as they were, while the tooling
			// writes other code for one that it has written twice.
			for n := 1; n <= 3; n++ {
				write(t, dir, map[string]string{"src/lib/item.ts": vueUses["src/lib/item.ts"] + fmt.Sprintf("export const more%d = 1;\n", n)})
				check(fmt.Sprintf("after edit %d of what they import", n))
			}
		})
	}
}

// usesByFile is where sym is used: each file's name without its ending, and the places in it.
func usesByFile(frags map[string]*graph.Fragment, sym string) string {
	var out []string
	files := slices.SortedFunc(mapKeys(frags), func(a, b string) int { return cmp.Compare(path.Base(a), path.Base(b)) })
	for _, f := range files {
		var at []graph.Pos
		for _, r := range frags[f].Refs {
			if r.To == sym && !slices.Contains(at, r.Span.Start) {
				at = append(at, r.Span.Start)
			}
		}
		slices.SortFunc(at, func(a, b graph.Pos) int { return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Col, b.Col)) })
		if len(at) > 0 {
			out = append(out, strings.TrimSuffix(path.Base(f), path.Ext(f)))
		}
		for _, p := range at {
			out = append(out, fmt.Sprintf("%d:%d", p.Line, p.Col))
		}
	}
	return strings.Join(out, " ")
}

// Where a component cannot be read whole, the facts say so, so that no answer over them is complete: a template
// in another file or language. A component that only its file's name
// tells a template of is a lead, no bound use.
func TestTSHostVueGaps(t *testing.T) {
	t.Parallel()
	script := "<script setup lang=\"ts\">\nconst title = 'x';\n</script>\n"
	dir := vueProjectOn(t, "vue31", map[string]string{
		"tsconfig.json":       vueFixture["tsconfig.json"],
		"src/Src.vue":         script + "<template src=\"./t.html\" />\n",
		"src/Pug.vue":         script + "<template lang=\"pug\">\np {{ title }}\n</template>\n",
		"src/MyCard.vue":      "<script setup lang=\"ts\">\ndefineProps<{ label: string }>();\n</script>\n<template><b>{{ label }}</b></template>\n",
		"src/UsesAGlobal.vue": "<template><my-card label=\"a\" /></template>\n",
		"src/WholeAsItIs.vue": script + "<template>{{ title }}</template>\n",
		"src/t.html":          "<p>{{ title }}</p>\n",
	})
	h := startTSHost(t, 1024)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	extract := func() (map[string]*graph.Fragment, string) {
		res, err := h.extract(ctx, dir, codeFiles(t, dir)...)
		if err != nil {
			t.Fatal(err)
		}
		return decodeFacts(t, res), fmt.Sprintf("%+v", res.Diagnostics)
	}
	frags, _ := extract()
	for f, want := range map[string]bool{"src/Src.vue": true, "src/Pug.vue": true, "src/WholeAsItIs.vue": false, "src/MyCard.vue": false} {
		if frags[f] == nil || (len(frags[f].Files[0].Gaps) > 0) != want {
			t.Errorf("%s: gaps wanted %v: %+v", f, want, frags[f])
		}
	}
	leads := 0
	for _, r := range frags["src/UsesAGlobal.vue"].Refs {
		if strings.Contains(r.To, "MyCard.vue`/default.") {
			leads++
			if r.Grade != graph.Inferred {
				t.Errorf("a use by the file's name alone is %v: %+v", r.Grade, r)
			}
		}
	}
	if leads < 2 {
		t.Errorf("%d leads to the component and its prop: %+v", leads, frags["src/UsesAGlobal.vue"].Refs)
	}
}
