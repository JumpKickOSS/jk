package javapack_test

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/packs/java/javatest"
)

// TestJavaProcessorsRandomEditsAsClean makes random edits to a workspace whose processors read the
// model of types their annotated sources name only indirectly (a mapped bean's property, a base
// class, a type argument, a constructor's parameter, in the module and in a sibling), and holds each
// incremental build's classes and generated sources against a build that keeps no state.
//
// JK_PACK_RANDOM_EDITS=<edits>[:<seed>] makes more of them, or others.
func TestJavaProcessorsRandomEditsAsClean(t *testing.T) {
	edits, seed := 14, uint64(7)
	if v := os.Getenv("JK_PACK_RANDOM_EDITS"); v != "" {
		n, s, seeded := strings.Cut(v, ":")
		var err error
		if edits, err = strconv.Atoi(n); err != nil {
			t.Fatal(err)
		}
		if seeded {
			if seed, err = strconv.ParseUint(s, 10, 64); err != nil {
				t.Fatal(err)
			}
		}
	}
	f := setup(t)
	packages := append(slices.Clone(javatest.FixturePackages), javatest.ProcessorPackages...)
	slices.Sort(packages)
	f.stores = javatest.SeedLocal(t, t.TempDir(), slices.Compact(packages))

	root := t.TempDir()
	w := newBeans(rand.New(rand.NewPCG(seed, 1)))
	members := slices.Concat([]string{"model"}, processedMembers)
	write(t, filepath.Join(root, "jk.toml"), fmt.Sprintf("name = \"beans\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"%s\"]\n", strings.Join(members, `", "`)))
	for _, m := range members {
		write(t, filepath.Join(root, m, "jk.toml"), beanManifest(m))
	}
	out, clean := filepath.Join(t.TempDir(), "out"), filepath.Join(t.TempDir(), "out")
	b := workspaceAt(t, f, root, members, func(c *pack.Config) { c.OutputRoot = out })
	reference := workspaceAt(t, f, root, members, func(c *pack.Config) { c.OutputRoot = clean })

	onDisk := map[string]string{}
	how := map[string]int{}
	for i := range edits + 1 {
		said := "the first build"
		if i > 0 {
			said = w.edit()
		}
		tree := w.sources()
		for name := range onDisk {
			if _, there := tree[name]; !there {
				if err := os.Remove(filepath.Join(root, filepath.FromSlash(name))); err != nil {
					t.Fatal(err)
				}
			}
		}
		for name, text := range tree {
			if onDisk[name] != text {
				write(t, filepath.Join(root, filepath.FromSlash(name)), text)
			}
		}
		onDisk = tree

		did, _ := b.build()
		labels, problems := b.labels(), b.diagnostics()
		if err := os.RemoveAll(filepath.Join(clean, ".state")); err != nil {
			t.Fatal(err)
		}
		want, _ := reference.build()
		for _, m := range members {
			id := m + ":java:compile"
			built, should := did[id] == "ran" || did[id] == "cached", want[id] == "ran" || want[id] == "cached"
			label := strings.Join(labels[id], " ")
			t.Logf("edit %d (%s): %s: %s %s; clean %s", i, said, m, did[id], label, want[id])
			if built != should {
				for _, d := range append(problems, reference.diagnostics()...) {
					t.Logf("%s: %s", d.Severity, d.Message)
				}
				t.Fatalf("edit %d (%s): %s %s, and clean %s", i, said, m, did[id], want[id])
			}
			if !built {
				how["failed"]++
				continue
			}
			switch {
			case strings.Contains(label, "(incremental)"):
				how["incremental"]++
			case strings.Contains(label, "(full"):
				how["full"]++
			}
			for _, kind := range []string{"classes", "processed-sources"} {
				got, want := filesIn(t, filepath.Join(out, m, kind)), filesIn(t, filepath.Join(clean, m, kind))
				names := maps.Clone(got)
				maps.Copy(names, want)
				for _, name := range slices.Sorted(maps.Keys(names)) {
					if got[name] != want[name] {
						_, has := got[name]
						_, should := want[name]
						t.Errorf("edit %d (%s): %s: %s/%s is not what a clean build has (there: %t, in the clean one: %t)", i, said, m, kind, name, has, should)
					}
				}
			}
		}
		if t.Failed() {
			t.FailNow() // the next edits would say it again
		}
	}
	t.Logf("compiles: %v", how)
	if how["incremental"] == 0 {
		t.Error("no compile was incremental: the test holds clean builds against clean builds")
	}
}

// processedMembers are the members with processors: each kind alone, and everything together.
var processedMembers = []string{"mapped", "wired", "valued", "served", "plain", "every"}

func beanManifest(member string) string {
	is := func(kind string) bool { return member == kind || member == "every" }
	deps, provided, processors := "dagger = { group = \"com.google.dagger\", version = \"2.57.2\" }\n", "lombok = \"1.18.48\"\n", "lombok = \"1.18.48\"\n"
	if member != "model" {
		deps += "model.workspace = true\n"
	}
	if is("mapped") {
		deps += "mapstruct = { group = \"org.mapstruct\", version = \"1.6.3\" }\n"
		processors += "mapstruct-processor = { group = \"org.mapstruct\", version = \"1.6.3\" }\nlombok-mapstruct-binding = { group = \"org.projectlombok\", version = \"0.2.0\" }\n"
	}
	if is("wired") {
		processors += "dagger-compiler = { group = \"com.google.dagger\", version = \"2.57.2\" }\n"
	}
	if is("valued") {
		provided += "auto-value-annotations = { group = \"com.google.auto.value\", version = \"1.11.1\" }\nvalue = { group = \"org.immutables\", version = \"2.11.7\" }\n"
		processors += "auto-value = { group = \"com.google.auto.value\", version = \"1.11.1\" }\nvalue = { group = \"org.immutables\", version = \"2.11.7\" }\n"
	}
	if is("served") {
		deps += "spring-boot = { group = \"org.springframework.boot\", version = \"4.1.2\" }\n"
		provided += "auto-service-annotations = { group = \"com.google.auto.service\", version = \"1.1.1\" }\n"
		processors += "auto-service = { group = \"com.google.auto.service\", version = \"1.1.1\" }\nspring-boot-configuration-processor = { group = \"org.springframework.boot\", version = \"4.1.2\" }\n"
	}
	return fmt.Sprintf("name = %q\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\n%s\n[java.provided-dependencies]\n%s\n[java.processor-dependencies]\n%s", member, deps, provided, processors)
}

// beans is the state the sources are written from. Facts are what an edit flips; a property's type
// is one for the whole tree, so that a bean and what it is mapped to agree.
type beans struct {
	r     *rand.Rand
	on    map[string]bool
	count map[string]int
	types map[string]string
	// broken is the source an edit left with a mistake, for the next to undo.
	broken string
}

var (
	propertyNames = []string{"text", "size", "name", "tags"}
	// Beans 0 to 2 are each processed member's own; 3 and 4 are model's.
	ownBeans, modelBeans = []int{0, 1, 2}, []int{3, 4}
)

func newBeans(r *rand.Rand) *beans {
	w := &beans{r: r, on: map[string]bool{}, count: map[string]int{}, types: map[string]string{
		"text": "String", "size": "int", "name": "String", "tags": "java.util.List<String>",
	}}
	for _, fact := range w.facts() {
		w.on[fact] = r.IntN(2) == 0
	}
	for m := range w.members() {
		w.on[m+"/Integer"], w.on[m+"/Late"] = false, false
		for i := range 4 {
			// Dagger names no source for what it generates of model's, and every compile is whole.
			w.on[fmt.Sprintf("%s/Part%d.model", m, i)] = false
		}
		w.on[m+"/Dom0.child1"], w.on[m+"/Dto0.child1"] = true, true
		w.on[m+"/Dom1.child3"], w.on[m+"/Dto1.child3"] = true, true
	}
	return w
}

func (w *beans) members() func(func(string) bool) {
	return slices.Values(slices.Concat([]string{"model"}, processedMembers))
}

// facts are the names of everything that is so or not, sorted.
func (w *beans) facts() []string {
	var out []string
	for m := range w.members() {
		for _, i := range beansOf(m) {
			for _, side := range []string{"Dom", "Dto"} {
				bean := fmt.Sprintf("%s/%s%d", m, side, i)
				out = append(out, bean+".lombok", bean+".base")
				for _, p := range propertyNames {
					out = append(out, bean+"."+p)
				}
				for j := i + 1; j <= 4; j++ {
					out = append(out, fmt.Sprintf("%s.child%d", bean, j))
				}
			}
		}
		for _, shape := range []string{"Base", "Shape"} {
			for _, p := range propertyNames {
				out = append(out, m+"/"+shape+"."+p)
			}
			out = append(out, m+"/"+shape+".child", m+"/"+shape+".up")
		}
		for i := range 4 {
			for j := i + 1; j < 4; j++ {
				out = append(out, fmt.Sprintf("%s/Part%d.part%d", m, i, j))
			}
			out = append(out, fmt.Sprintf("%s/Part%d.base", m, i), fmt.Sprintf("%s/Part%d.model", m, i))
		}
		out = append(out, m+"/PartBase.field", m+"/Provided.param", m+"/App.more", m+"/Outer.uses", m+"/Outer.constant", m+"/Outer.list",
			m+"/Conf.child", m+"/Service1", m+"/Service2", m+"/Late", m+"/Integer")
	}
	slices.Sort(out)
	return out
}

func beansOf(member string) []int {
	if member == "model" {
		return modelBeans
	}
	return ownBeans
}

var counted = []string{"Base.constant", "Base.body", "Base.doc", "Shape.doc", "Part3.body", "Uses.body", "Dom0.body", "Dom1.doc", "Outer.body"}

// edit changes one to three things, and says which.
func (w *beans) edit() string {
	if w.broken != "" {
		was := w.broken
		w.broken = ""
		return was + " mended; " + w.one()
	}
	said := []string{w.one()}
	for w.r.IntN(3) == 0 && len(said) < 3 {
		said = append(said, w.one())
	}
	if w.r.IntN(8) == 0 {
		w.broken = pick(w.r, processedMembers) + "/Uses"
		said = append(said, w.broken+" broken")
	}
	return strings.Join(said, ", ")
}

func (w *beans) one() string {
	switch w.r.IntN(12) {
	case 0:
		p := pick(w.r, []string{"text", "size", "name"})
		w.types[p] = pick(w.r, []string{"String", "int", "long", "CharSequence"})
		return p + " is " + w.types[p]
	case 1, 2, 3:
		c := pick(w.r, slices.Collect(w.members())) + "/" + pick(w.r, counted)
		w.count[c]++
		return c + " again"
	}
	// Every member as often, however many facts it has.
	m := pick(w.r, slices.Collect(w.members()))
	fact := pick(w.r, slices.DeleteFunc(w.facts(), func(f string) bool { return !strings.HasPrefix(f, m+"/") }))
	w.on[fact] = !w.on[fact]
	return fmt.Sprintf("%s %t", fact, w.on[fact])
}

func pick(r *rand.Rand, of []string) string { return of[r.IntN(len(of))] }

func (w *beans) sources() map[string]string {
	out := map[string]string{}
	for m := range w.members() {
		add := func(name, text string) {
			out[m+"/src/main/java/"+m+"/"+name+".java"] = "package " + m + ";\n\n" + text
		}
		is := func(kind string) bool { return m == kind || m == "every" }
		for _, i := range beansOf(m) {
			for _, side := range []string{"Dom", "Dto"} {
				name := fmt.Sprintf("%s%d", side, i)
				add(name, w.bean(m, side, i))
			}
		}
		base := "/** " + w.nth(m+"/Base.doc") + " */\npublic class Base" + w.up(m, "Base", "extends") + " {\n" +
			"    public static final String LIMIT = \"" + w.nth(m+"/Base.constant") + "\";\n"
		for _, p := range w.properties(m, "Base") {
			base += accessors(p[0], p[1])
		}
		add("Base", base+"    public int body() { return "+w.nth(m+"/Base.body")+"; }\n}\n")
		shape := "public interface Shape" + w.up(m, "Shape", "extends") + " {\n    /** " + w.nth(m+"/Shape.doc") + " */\n    String shape();\n"
		for _, p := range w.properties(m, "Shape") {
			shape += "    " + p[1] + " " + p[0] + "();\n"
		}
		add("Shape", shape+"}\n")
		for i := range 4 {
			if m == "model" && i < 3 {
				continue
			}
			add(fmt.Sprintf("Part%d", i), w.part(m, i))
		}
		if m == "model" {
			continue
		}
		// Zinc compiles a member whole once an edit takes half of it.
		for i := range 20 {
			add(fmt.Sprintf("Bystander%d", i), fmt.Sprintf("class Bystander%d {}\n", i))
		}
		if w.on[m+"/Integer"] {
			add("Integer", "public class Integer {}\n")
		}
		field := ""
		if w.on[m+"/PartBase.field"] {
			field = "    @javax.inject.Inject Part3 field;\n"
		}
		add("PartBase", "public class PartBase {\n"+field+"}\n")
		uses := "public class Uses {\n    Object boxes() { return new Integer[" + w.nth(m+"/Uses.body") + "]; }\n    String limit() { return Base.LIMIT + model.Base.LIMIT; }\n"
		if is("mapped") {
			mapper := "@org.mapstruct.Mapper"
			if w.on[m+"/Outer.uses"] {
				mapper += "(uses = Inner.class)"
			}
			constant := ""
			if w.on[m+"/Outer.constant"] && w.on[m+"/Dto0.text"] {
				constant = "    @org.mapstruct.Mapping(target = \"text\", constant = Base.LIMIT)\n"
			}
			list := ""
			if w.on[m+"/Outer.list"] {
				list = "    java.util.List<Dto2> each(java.util.Set<Dom2> all);\n"
			}
			add("Outer", mapper+"\npublic interface Outer {\n"+constant+"    Dto0 map(Dom0 from);\n"+list+"    default int body() { return "+w.nth(m+"/Outer.body")+"; }\n}\n")
			add("Inner", "@org.mapstruct.Mapper\npublic interface Inner {\n    Dto1 map(Dom1 from);\n    model.Dto3 map(model.Dom3 from);\n}\n")
			uses += "    Object mapped() { return new OuterImpl().map(new Dom0()); }\n"
			if w.on[m+"/Late"] {
				add("Late", "@org.mapstruct.Mapper\npublic interface Late {\n    Dom1 back(Dto1 from);\n}\n")
			}
		}
		if is("wired") {
			param, more := "", ""
			if w.on[m+"/Provided.param"] {
				param = "Part2 of"
			}
			if w.on[m+"/App.more"] {
				more = "        Part1 more();\n        java.lang.Runnable provided();\n"
			}
			add("Wiring", "public class Wiring {\n    @dagger.Module\n    public static class Provided {\n        @dagger.Provides static Runnable run("+param+") { return () -> {}; }\n    }\n\n    @dagger.Component(modules = Provided.class)\n    public interface App {\n        Part0 part();\n"+more+"    }\n}\n")
			uses += "    Object wired() { return DaggerWiring_App.create().part(); }\n"
		}
		if is("valued") {
			add("Auto", "@com.google.auto.value.AutoValue\npublic abstract class Auto implements Shape {\n    public abstract Dom2 bean();\n}\n")
			add("Fixed", "@org.immutables.value.Value.Immutable\npublic interface Fixed extends Shape {\n    model.Dom3 bean();\n}\n")
			uses += "    Object valued() { return ImmutableFixed.builder().shape(\"a\"); }\n    Class<?> auto() { return AutoValue_Auto.class; }\n"
		}
		if is("served") {
			for i := range 3 {
				service := ""
				if i == 0 || w.on[fmt.Sprintf("%s/Service%d", m, i)] {
					service = "@com.google.auto.service.AutoService(Runnable.class)\n"
				}
				add(fmt.Sprintf("Service%d", i), fmt.Sprintf("%spublic class Service%d implements Runnable {\n    @Override public void run() {}\n}\n", service, i))
			}
			child := ""
			if w.on[m+"/Conf.child"] {
				child = "    @org.springframework.boot.context.properties.NestedConfigurationProperty\n    private Dom1 child = new Dom1();\n    public Dom1 getChild() { return child; }\n"
			}
			add("Conf", "@org.springframework.boot.context.properties.ConfigurationProperties(\"conf\")\npublic class Conf extends Base {\n"+child+"}\n")
		}
		if w.broken == m+"/Uses" {
			uses += "    int broken() { return \"\"; }\n"
		}
		add("Uses", uses+"}\n")
	}
	return out
}

func (w *beans) nth(counter string) string { return strconv.Itoa(w.count[counter]) }

// up is what a member's own Base and Shape inherit: model's, when it does.
func (w *beans) up(m, of, how string) string {
	if m == "model" || !w.on[m+"/"+of+".up"] {
		return ""
	}
	return " " + how + " model." + of
}

// properties are the name and type of each property of Base or Shape, none model's has.
func (w *beans) properties(m, of string) [][2]string {
	var out [][2]string
	for _, p := range propertyNames {
		if !w.on[m+"/"+of+"."+p] || m != "model" && w.on["model/"+of+"."+p] {
			continue
		}
		out = append(out, [2]string{p, w.types[p]})
	}
	if m != "model" && w.on[m+"/"+of+".child"] {
		out = append(out, [2]string{"kid", "Dom2"})
	}
	return out
}

func (w *beans) bean(m, side string, i int) string {
	bean := fmt.Sprintf("%s/%s%d", m, side, i)
	class, inherits := bean[strings.Index(bean, "/")+1:], ""
	if w.on[bean+".base"] {
		inherits = " extends Base"
	}
	var props [][2]string
	for _, p := range propertyNames {
		if w.on[bean+"."+p] && !(w.on[bean+".base"] && (w.on[m+"/Base."+p] || w.on["model/Base."+p])) {
			props = append(props, [2]string{p, w.types[p]})
		}
	}
	for j := i + 1; j <= 4; j++ {
		if w.on[fmt.Sprintf("%s.child%d", bean, j)] {
			in := ""
			if j >= 3 && m != "model" {
				in = "model."
			}
			props = append(props, [2]string{fmt.Sprintf("child%d", j), fmt.Sprintf("%s%s%d", in, side, j)})
		}
	}
	text := "/** " + w.nth(bean+".doc") + " */\npublic class " + class + inherits + " {\n    int body" + strconv.Itoa(i) + "() { return " + w.nth(bean+".body") + "; }\n"
	if w.on[bean+".lombok"] {
		text = "@lombok.Getter\n@lombok.Setter\n" + text
	}
	for _, p := range props {
		if w.on[bean+".lombok"] {
			text += "    private " + p[1] + " " + p[0] + ";\n"
		} else {
			text += accessors(p[0], p[1])
		}
	}
	return text + "}\n"
}

func accessors(name, of string) string {
	cap := strings.ToUpper(name[:1]) + name[1:]
	return fmt.Sprintf("    private %[1]s %[2]s;\n    public %[1]s get%[3]s() { return %[2]s; }\n    public void set%[3]s(%[1]s %[2]s) { this.%[2]s = %[2]s; }\n", of, name, cap)
}

// part is one of the classes Dagger makes: its constructor takes later ones, and model's.
func (w *beans) part(m string, i int) string {
	part := fmt.Sprintf("%s/Part%d", m, i)
	var params []string
	for j := i + 1; j < 4; j++ {
		if w.on[fmt.Sprintf("%s.part%d", part, j)] {
			params = append(params, fmt.Sprintf("Part%d p%d", j, j))
		}
	}
	inherits := ""
	if m != "model" {
		if w.on[part+".model"] {
			params = append(params, "model.Part3 of")
		}
		if w.on[part+".base"] && i < 3 {
			inherits = " extends PartBase"
		}
	}
	return fmt.Sprintf("public class Part%[1]d%[2]s {\n    @javax.inject.Inject public Part%[1]d(%[3]s) {}\n    int body() { return %[4]s; }\n}\n", i, inherits, strings.Join(params, ", "), w.nth(part+".body"))
}
