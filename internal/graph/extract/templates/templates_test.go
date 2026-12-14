package templates

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// mentions is f's mentions as "text@line:col ctx [scheme]", sorted.
func mentions(t *testing.T, p, src string) []string {
	t.Helper()
	var r graph.Registry
	if err := Register(&r); err != nil {
		t.Fatal(err)
	}
	xs := r.For(p)
	if len(xs) != 1 {
		t.Fatalf("%s: %d extractors", p, len(xs))
	}
	f, err := xs[0].Extract(p, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range f.Mentions {
		s := fmt.Sprintf("%s@%d:%d %s", m.Text, m.Span.Start.Line, m.Span.Start.Col, m.Context)
		if m.Scheme != "" {
			s += " [" + m.Scheme + "]"
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func TestTemplateMentions(t *testing.T) {
	cases := []struct {
		name, path, src string
		want            []string
	}{
		{"el property with accessors", "templates/statement.html", `<p th:text="${account.owner}">owner</p>`,
			[]string{"getOwner@1:23 template account", "isOwner@1:23 template account", "owner@1:23 template account"}},
		{"el chain", "a.html", `${a.b.c}`,
			[]string{"b@1:5 template a", "c@1:7 template b", "getB@1:5 template a", "getC@1:7 template b", "isB@1:5 template a", "isC@1:7 template b"}},
		{"el call mentions the method alone", "a.jsp", `${list.size()}`, []string{"size@1:8 template list"}},
		{"el safe navigation and index", "a.html", `${o?.items[0].name}`,
			[]string{"getItems@1:6 template o", "getName@1:15 template items", "isItems@1:6 template o", "isName@1:15 template items", "items@1:6 template o", "name@1:15 template items"}},
		{"selection under th:object", "a.html", "<form th:object=\"${account}\">\n<input th:field=\"*{owner}\"/>",
			[]string{"getOwner@2:20 template account", "isOwner@2:20 template account", "owner@2:20 template account"}},
		{"message keys and links are no paths", "a.html", `<p th:text="#{owner.label}">x</p><a th:href="@{/x}">y</a>`, nil},
		{"a lone value names nothing", "a.html", `<p th:each="o : ${owners}">${o}</p>`, nil},
		{"utility objects and literals are skipped", "a.html", `${#strings.capitalize('a.b')} ${x eq 'y.z'}`, nil},
		{"css is no selection", "a.html", `<style>div *{color: red}</style>`, nil},
		{"go action from the dot", "report/templates/statement.tmpl", "Statement for {{.Account}}\n{{range .Entries}}  {{.Cents}}\n{{end}}Closing balance: {{.Total}}",
			[]string{"Account@1:18 template [go]", "Cents@2:24 template [go]", "Entries@2:10 template [go]", "Total@3:28 template [go]"}},
		{"go chain and variable", "a.gohtml", `{{ .Order.Total }} {{$o.Lines}} {{ printf "%d .X" .N }}`,
			[]string{"Lines@1:25 template o [go]", "N@1:52 template [go]", "Order@1:5 template [go]", "Total@1:11 template Order [go]"}},
		{"mustache path past its value", "a.mustache", `{{ account.owner }} {{#each items}}{{name}}{{/each}}`,
			[]string{"owner@1:12 template account"}},
		{"go keywords and functions are no paths", "a.tmpl", `{{if and .A (not .B)}}{{len .C}}{{end}}`,
			[]string{"A@1:11 template [go]", "B@1:19 template [go]", "C@1:30 template [go]"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := mentions(t, c.path, c.src)
			if !slices.Equal(got, c.want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
			}
		})
	}
}

func TestTemplateFilesRead(t *testing.T) {
	var r graph.Registry
	if err := Register(&r); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{
		"a/b.html": true, "B.HTM": true, "x.tmpl": true, "x.gotmpl": true, "x.jsp": true, "x.ftl": true,
		"x.go": false, "x.java": false, "x.yaml": false, "x.md": false, "chart/templates/_helpers.tpl": false,
	} {
		if got := len(r.For(p)) == 1; got != want {
			t.Errorf("%s: read %v, want %v", p, got, want)
		}
	}
}

func TestMentionsAreCapped(t *testing.T) {
	src := strings.Repeat("{{.A}}", maxMentions+10)
	if got := len(mentions(t, "a.tmpl", src)); got != maxMentions {
		t.Fatalf("%d mentions, want %d", got, maxMentions)
	}
}
