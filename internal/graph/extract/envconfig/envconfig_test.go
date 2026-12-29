package envconfig

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

func registry(t *testing.T) *graph.Registry {
	t.Helper()
	var r graph.Registry
	if err := Register(&r); err != nil {
		t.Fatal(err)
	}
	return &r
}

func extract(t *testing.T, r *graph.Registry, p, text string) *graph.Fragment {
	t.Helper()
	xs := r.For(p)
	if len(xs) != 1 {
		t.Fatalf("%s: %d extractors", p, len(xs))
	}
	f, err := xs[0].Extract(p, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Validate(); err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	return f
}

const secret = "s3cr3t-value"

// The Java EnvAnchorsTest fixture, less the code fragment, which is built here.
func envFragments(t *testing.T) []*graph.Fragment {
	r := registry(t)
	fs := []*graph.Fragment{
		extract(t, r, "compose.yaml", fmt.Sprintf(`services:
  app:
    image: shop:${IMAGE_TAG}
    environment:
      DATABASE_URL: jdbc:postgresql://db:5432/shop
      SPRING_DATASOURCE_URL: jdbc:postgresql://db:5432/shop
  worker:
    environment:
      - API_TOKEN=%s
      - LOG_LEVEL
`, secret)),
		extract(t, r, ".env", "IMAGE_TAG=1.2.3\nUNUSED_FLAG=on\n"),
		extract(t, r, "Dockerfile", `FROM eclipse-temurin:25
ARG JAR_FILE=target/app.jar
ENV JAVA_OPTS="-Xmx512m" APP_HOME=/app
COPY ${JAR_FILE} $APP_HOME/app.jar
ENTRYPOINT java $JAVA_OPTS -jar $HOME/app.jar
`),
		extract(t, r, ".github/workflows/ci.yml", `jobs:
  test:
    env:
      DATABASE_URL: jdbc:h2:mem:test
    steps:
      - run: ./gradlew test -Ddb=$DATABASE_URL
      - run: echo ${{ env.DATABASE_URL }}
`),
		extract(t, r, "k8s/deployment.yaml", `spec:
  containers:
    - name: app
      env:
        - name: DATABASE_URL
          valueFrom:
            secretKeyRef: { name: db, key: url }
`),
		extract(t, r, "scripts/run.sh", `#!/bin/sh
export SERVER_PORT=8081
java -jar app.jar --db="$DATABASE_URL" --home="$HOME"
`),
		extract(t, r, "src/main/resources/application.yml", `spring:
  datasource:
    url: ${DATABASE_URL:jdbc:h2:mem:dev}
`),
	}
	flags := "lang . . . com/acme/Flags#"
	read := "lang . . . com/acme/Flags#featureX()."
	fs = append(fs, &graph.Fragment{
		Unit: "src/main/x/Flags.x", Tier: graph.Syntactic, Extractor: "test", Version: "1",
		Files: []graph.File{{Path: "src/main/x/Flags.x"}},
		Decls: []graph.Decl{
			{Symbol: flags, Kind: graph.KindType, Name: "Flags", Span: graph.LineSpan(3)},
			{Symbol: read, Kind: graph.KindMethod, Name: "featureX", Parent: flags, Span: graph.LineSpan(5)},
		},
		Anchors: []graph.AnchorFact{{From: read, Kind: graph.AnchorEnv, Name: "FEATURE_X", Rel: graph.RelUses, Grade: graph.Declared, Span: graph.LineSpan(6)}},
	})
	return fs
}

func linkAll(t *testing.T, fs []*graph.Fragment) *graph.Graph {
	t.Helper()
	l := graph.NewLinker("")
	for _, f := range fs {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	return l.Graph()
}

// sites renders the edges into anchor with rel as "file:line grade".
func sites(g *graph.Graph, anchor, rel string) []string {
	var out []string
	for _, e := range g.Incoming(anchor, rel) {
		out = append(out, fmt.Sprintf("%s:%d %s", e.File, e.Span.Line(), e.Grade))
	}
	slices.Sort(out)
	return out
}

func TestEveryFileThatSetsAVariableAndEveryReadIsListedWithItsGrade(t *testing.T) {
	g := linkAll(t, envFragments(t))
	tests := []struct {
		anchor, rel string
		want        []string
	}{
		{"env:DATABASE_URL", graph.RelDefines, []string{".github/workflows/ci.yml:4 declared", "compose.yaml:5 declared", "k8s/deployment.yaml:5 declared"}},
		// $VAR in a run line and ${{ env.VAR }}: two sites in ci.yml.
		{"env:DATABASE_URL", graph.RelUses, []string{".github/workflows/ci.yml:6 inferred", ".github/workflows/ci.yml:7 inferred", "scripts/run.sh:3 inferred", "src/main/resources/application.yml:3 declared"}},
		{"env:API_TOKEN", graph.RelDefines, []string{"compose.yaml:9 declared"}},
		{"env:LOG_LEVEL", graph.RelDefines, []string{"compose.yaml:10 declared"}},
		{"env:IMAGE_TAG", graph.RelUses, []string{"compose.yaml:3 inferred"}},
		{"env:JAVA_OPTS", graph.RelUses, []string{"Dockerfile:5 declared"}},
		{"env:JAR_FILE", graph.RelDefines, []string{"Dockerfile:2 declared"}},
		{"env:APP_HOME", graph.RelDefines, []string{"Dockerfile:3 declared"}},
		{"env:SERVER_PORT", graph.RelDefines, []string{"scripts/run.sh:2 declared"}},
		{"env:UNUSED_FLAG", graph.RelDefines, []string{".env:2 declared"}},
		{"env:UNUSED_FLAG", graph.RelUses, nil},
		{"env:FEATURE_X", graph.RelUses, []string{"src/main/x/Flags.x:6 declared"}},
		{"env:FEATURE_X", graph.RelDefines, nil},
	}
	for _, tt := range tests {
		if got := sites(g, tt.anchor, tt.rel); !slices.Equal(got, tt.want) {
			t.Errorf("%s %s = %v, want %v", tt.anchor, tt.rel, got, tt.want)
		}
	}
	if g.Has("env:HOME") {
		t.Error("a variable every shell has is an anchor")
	}
	g.Nodes(func(n graph.Node) bool {
		if strings.HasPrefix(n.ID, "config:services") {
			t.Errorf("compose's map keys became config keys: %s", n.ID)
		}
		return true
	})
}

func TestAnAnchorEdgeCarriesTheNamesSpan(t *testing.T) {
	g := linkAll(t, envFragments(t))
	for _, e := range g.Incoming("env:APP_HOME") {
		if e.File == "Dockerfile" && e.Rel == graph.RelDefines && e.Span != graph.SpanOn(3, 26, 34) {
			t.Errorf("ENV pair span = %v", e.Span)
		}
		if e.File == "Dockerfile" && e.Rel == graph.RelUses && e.Span != graph.SpanOn(4, 19, 27) {
			t.Errorf("$APP_HOME span = %v", e.Span)
		}
	}
	for _, e := range g.Incoming("env:DATABASE_URL", graph.RelDefines) {
		if e.File == "k8s/deployment.yaml" && e.Span != graph.SpanOn(5, 17, 29) {
			t.Errorf("k8s name value span = %v", e.Span)
		}
		if e.File == "compose.yaml" && e.Span != graph.SpanOn(5, 7, 19) {
			t.Errorf("compose key span = %v", e.Span)
		}
	}
}

func TestNoValueOfAnyVariableIsStoredInAFragment(t *testing.T) {
	for _, f := range envFragments(t) {
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{secret, "jdbc:postgresql", "1.2.3", "-Xmx512m", "8081", "target/app.jar", "jdbc:h2:mem:test"} {
			if strings.Contains(string(b), v) {
				t.Errorf("%s holds %q:\n%s", f.Unit, v, b)
			}
		}
	}
}

// Ported from AnchorsTest.app: a key set in two profile files, read by an
// annotation, a literal and another file.
func appFragments(t *testing.T) []*graph.Fragment {
	r := registry(t)
	cart := "lang . . . com/acme/Cart#"
	limit := "lang . . . com/acme/Cart#limit()."
	report := "lang . . . com/acme/Cart#report()."
	return []*graph.Fragment{
		extract(t, r, "src/main/resources/application.yml", "shop:\n  max-items: 10\n  currency: EUR\n"),
		extract(t, r, "src/main/resources/application-prod.properties", "shop.maxItems=50\n"),
		extract(t, r, "src/test/resources/application.properties", "shop.currency=USD\n"),
		extract(t, r, "deploy/notes.properties", "greeting=${shop.currency} ${never.set}\n"),
		{
			Unit: "src/main/x/Cart.x", Tier: graph.Syntactic, Extractor: "test", Version: "1",
			Files: []graph.File{{Path: "src/main/x/Cart.x"}},
			Decls: []graph.Decl{
				{Symbol: cart, Kind: graph.KindType, Name: "Cart", Span: graph.LineSpan(3)},
				{Symbol: limit, Kind: graph.KindMethod, Name: "limit", Parent: cart, Span: graph.LineSpan(7)},
				{Symbol: report, Kind: graph.KindMethod, Name: "report", Parent: cart, Span: graph.LineSpan(12)},
			},
			Anchors: []graph.AnchorFact{{From: limit, Kind: graph.AnchorConfig, Name: "shop.maxItems", Rel: graph.RelUses, Grade: graph.Declared}},
			Mentions: []graph.Mention{
				{From: report, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorConfig, Text: "shop.currency", Span: graph.LineSpan(13)},
				{From: report, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorConfig, Text: "os.name", Span: graph.LineSpan(14)},
			},
		},
	}
}

func TestAKeySetInSeveralFilesIsOneAnchorThatEveryReaderLinksTo(t *testing.T) {
	g := linkAll(t, appFragments(t))
	key, ok := g.Node("config:shop.maxitems")
	if !ok || key.Name != "shop.max-items" || key.Type != graph.AnchorNode {
		t.Fatalf("the kebab spelling, whichever fragment came first: %+v", key)
	}
	var got []string
	for _, e := range g.Incoming(key.ID) {
		got = append(got, fmt.Sprintf("%s %s %s %q", e.File, e.Rel, e.Grade, e.Context))
	}
	slices.Sort(got)
	want := []string{
		`src/main/resources/application-prod.properties defines declared "shop.maxItems"`,
		`src/main/resources/application.yml defines declared ""`,
		`src/main/x/Cart.x uses declared "shop.maxItems"`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("edges into config:shop.maxitems:\n%s", strings.Join(got, "\n"))
	}
	// A key-shaped literal and a placeholder in a file are matched names, so inferred.
	if got := sites(g, "config:shop.currency", graph.RelUses); !slices.Equal(got, []string{"deploy/notes.properties:1 inferred", "src/main/x/Cart.x:13 inferred"}) {
		t.Errorf("uses of shop.currency: %v", got)
	}
	if got := sites(g, "config:shop.currency", graph.RelDefines); !slices.Equal(got, []string{"src/main/resources/application.yml:3 declared", "src/test/resources/application.properties:1 declared"}) {
		t.Errorf("definitions of shop.currency: %v", got)
	}
	if g.Has("config:os.name") || g.Has("config:never.set") {
		t.Error("a mention that names no anchor made one")
	}
	if n, _ := g.Node("lang . . . com/acme/Cart#report()."); n.Kind != graph.KindMethod {
		t.Error("code node missing")
	}
}

// Ported from ExtractorsTest.springConfigKeysAreNodesAndPlaceholdersLinkToThem,
// less the qualified class name in a value (not ported).
func TestBoundConfigKeysAreAnchorsAndPlaceholdersMentionThem(t *testing.T) {
	r := registry(t)
	yml := extract(t, r, "src/main/resources/application.yml", `server:
  port: 8080
shop:
  currency: EUR
  pricing:
    calculator: com.acme.shop.PriceCalculator
---
spring:
  application:
    name: shop
`)
	var keys []string
	for _, a := range yml.Anchors {
		keys = append(keys, fmt.Sprintf("%s:%s %s %v", a.Kind, a.Name, a.Rel, a.Span))
	}
	want := []string{
		"config:server.port defines 2:3-7",
		"config:shop.currency defines 4:3-11",
		"config:shop.pricing.calculator defines 6:5-15",
		"config:spring.application.name defines 10:5-9",
	}
	if !slices.Equal(keys, want) {
		t.Errorf("keys:\n%s", strings.Join(keys, "\n"))
	}
	props := extract(t, r, "src/main/resources/messages.properties", "greeting=Hi ${user.name}\n")
	if len(props.Anchors) != 0 || len(props.Mentions) != 1 || props.Mentions[0].AnchorKind != graph.AnchorConfig ||
		props.Mentions[0].Text != "user.name" || props.Mentions[0].Span != graph.SpanOn(1, 15, 24) {
		t.Errorf("properties placeholder: %+v", props)
	}
}

func TestExtractors(t *testing.T) {
	r := registry(t)
	tests := []struct {
		name, path, text string
		want             []string // "anchor kind:name rel line" and "mention kind:text line"
	}{
		{"dotenv export and comments", "prod.env", "# c\nexport A_B=1\n  C = 2\nlower=3\n", []string{
			"anchor env:A_B defines 2", "anchor env:C defines 3", "anchor env:lower defines 4"}},
		{"no name out of a value of several lines", ".env", "KEY=\"-----BEGIN KEY-----\nMIIabc=\nzqx9==\n-----END KEY-----\"\nB=1\n", []string{
			"anchor env:KEY defines 1", "anchor env:B defines 5"}},
		{"dockerfile bare ARG", "build/Dockerfile.native", "ARG VERSION\n# ENV NOPE=1\nRUN echo ${VERSION:-x} $PATH\n", []string{
			"anchor env:VERSION defines 1", "anchor env:VERSION uses 3"}},
		{"containerfile", "Containerfile", "env A=1 B=\"two words\"\n", []string{"anchor env:A defines 1", "anchor env:B defines 1"}},
		{"shell", "x.sh", "#!/bin/sh\n# $NOPE\nfoo && export X_Y=1; echo $X_Y ${Z:?} $lower\n", []string{
			"anchor env:X_Y defines 3", "mention env:X_Y 3", "mention env:Z 3"}},
		{"workflow github env", "wf.yml", "steps:\n  - run: echo \"TAG=v1\" >> $GITHUB_ENV\n", []string{"anchor env:TAG defines 2"}},
		{"bound placeholder of a variable", "conf/bootstrap-dev.yaml", "db:\n  url: ${DB_URL}\n  pool: ${db.size:4}\n", []string{
			"anchor config:db.url defines 2", "anchor env:DB_URL uses 2",
			"anchor config:db.pool defines 3", "mention config:db.size 3"}},
		{"openapi", "api.yaml", "openapi: 3.0.0\npaths:\n  /orders/{id}:\n    get:\n      summary: x\n    nope:\n", []string{
			"anchor route:GET /orders/{id} defines 4"}},
		{"properties continuation", "application.properties", "a.b = one \\\n  two ${c.d}\n! comment\nkey\\ with\\ space:1\n", []string{
			"anchor config:a.b defines 1", "mention config:c.d 1", "anchor config:key with space defines 4"}},
		{"block scalars are not leaves", "application.yml", "a:\n  b: |\n    text\n  c: >\n", nil},
		{"yaml list items pop the path", "c.yml", "x:\n  env:\n    - one\n  A_B: 1\n", nil},
	}
	for _, tt := range tests {
		f := extract(t, r, tt.path, tt.text)
		var got []string
		for _, a := range f.Anchors {
			got = append(got, fmt.Sprintf("anchor %s:%s %s %d", a.Kind, a.Name, a.Rel, a.Span.Line()))
		}
		for _, m := range f.Mentions {
			got = append(got, fmt.Sprintf("mention %s:%s %d", m.AnchorKind, m.Text, m.Span.Line()))
		}
		slices.Sort(got)
		want := slices.Clone(tt.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %v\nwant %v", tt.name, got, want)
		}
	}
}

func TestMaxKeys(t *testing.T) {
	var b strings.Builder
	for i := 0; i < MaxKeys+5; i++ {
		fmt.Fprintf(&b, "k%d=v\n", i)
	}
	f := extract(t, registry(t), "application.properties", b.String())
	if len(f.Anchors) != MaxKeys {
		t.Errorf("%d keys kept", len(f.Anchors))
	}
}

func TestRegisterRoutes(t *testing.T) {
	r := registry(t)
	for p, want := range map[string]string{
		".env":                "dotenv",
		".env.local":          "dotenv",
		"app/Dockerfile":      "dockerfile",
		"run.BASH":            "shell-env",
		"a/b.YAML":            "yaml-config",
		"x.properties":        "properties-config",
		"src/main/x/Flags.go": "",
	} {
		var got []string
		for _, x := range r.For(p) {
			got = append(got, x.Name())
		}
		if strings.Join(got, ",") != want {
			t.Errorf("For(%q) = %v, want %q", p, got, want)
		}
	}
}

func TestSplitLines(t *testing.T) {
	got := splitLines("a\r\nb\rc\n\nd")
	if !slices.Equal(got, []string{"a", "b", "c", "", "d"}) {
		t.Errorf("splitLines = %q", got)
	}
}

func TestIsEnvName(t *testing.T) {
	for name, want := range map[string]bool{"A": true, "A_1": true, "_X": true, "__": false, "1A": false, "a": false, "": false} {
		if IsEnvName(name) != want {
			t.Errorf("IsEnvName(%q) != %v", name, want)
		}
	}
}

// A word is written as an environment variable when it is upper case with an underscore inside
// it, bounded by what cannot be in a name.
func TestEnvWords(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
	}{
		{"SHOP_API_URL", []string{"SHOP_API_URL@0"}},
		{"`SHOP_X` and ${SHOP_Y:-1} or $SHOP_Z.", []string{"SHOP_X@1", "SHOP_Y@15", "SHOP_Z@30"}},
		{"SHOP_TIMEOUT_MS: %q is not", []string{"SHOP_TIMEOUT_MS@0"}},
		{"USD GET _PRIVATE TRAILING_ shop_x Shop_X %sSHOP_X A_1", []string{"A_1@50"}},
		{"", nil},
	} {
		var got []string
		EnvWords([]byte(c.text), func(name string, start int) { got = append(got, fmt.Sprintf("%s@%d", name, start)) })
		if !slices.Equal(got, c.want) {
			t.Errorf("EnvWords(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}
