package secrets

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestLine(t *testing.T) {
	s := New("hunter-22", `p"ss\wo<r>d&'x`, "naïve-pass", "123456789", "nemesis", "tiny")
	for _, c := range []struct{ name, in, want string }{
		{"plain", "login hunter-22 failed", "login *** failed"},
		{"none", `{"a":"b"}`, `{"a":"b"}`},
		{"too short", "tiny", "tiny"},
		{"twice", "hunter-22hunter-22 hunter-22", "*** ***"},
		{"JSON", `{"Action":"output","Output":"is hunter-22\n"}` + "\n", `{"Action":"output","Output":"is ***\n"}` + "\n"},
		{"JSON as go writes it", `{"Output":"[p\"ss\\wo\u003cr\u003ed\u0026'x]"}`, `{"Output":"[***]"}`},
		{"JSON as others do", `{"Output":"[p\"ss\\wo<r>d&'x]"}`, `{"Output":"[***]"}`},
		{"JSON's other escapes", `{"o":"na\u00EFve-pass"}`, `{"o":"***"}`},
		{"a JSON key", `{"hunter-22":1}`, `{"***":1}`},
		{"a JSON number is no text", `{"ms":123456789,"o":"123456789"}`, `{"ms":123456789,"o":"***"}`},
		{"an escape is no letter", `{"o":"\nemesis"}`, `{"o":"\nemesis"}`},
		{"a piece of JSON", `ut":"[p\"ss\\wo\u003cr\u003ed\u0026'x hunter-22`, `ut":"[*** ***`},
		{"XML", `<failure message="p&quot;ss\wo&lt;r&gt;d&amp;&apos;x">hunter-22</failure>`, `<failure message="***">***</failure>`},
		{"XML's numbers", `<f m="p&#34;ss\wo&#x3C;r&gt;d&amp;&#39;x"/>`, `<f m="***"/>`},
		{"XML as it is", `<![CDATA[p"ss\wo<r>d&'x]]>`, `<![CDATA[***]]>`},
	} {
		if got := string(s.Line([]byte(c.in))); got != c.want {
			t.Errorf("%s: %s\n got %s\nwant %s", c.name, c.in, got, c.want)
		}
		if strings.HasPrefix(c.in, "{") && !json.Valid(s.Line([]byte(c.in))) {
			t.Errorf("%s: no JSON any more", c.name)
		}
	}
	if got := string((*Set)(nil).Line([]byte("hunter-22"))); got != "hunter-22" {
		t.Errorf("the nil set masks: %s", got)
	}
}

func TestWriter(t *testing.T) {
	var out bytes.Buffer
	s := New("hunter-22")
	w := s.Writer(&out)
	const text = "{\"msg\":\"hunter-22\"}\nplain hunter-22\n"
	if n, err := w.Write([]byte(text)); n != len(text) || err != nil {
		t.Fatal(n, err)
	}
	if got := out.String(); got != "{\"msg\":\"***\"}\nplain ***\n" {
		t.Error(got)
	}
}

func TestPart(t *testing.T) {
	all := New()
	a, b := all.Part(), all.Part()
	a.Add([]string{"first-secret"}, []string{"A"})
	b.Add([]string{"second-secret"}, nil)
	if got := all.String("first-secret second-secret"); got != "*** ***" {
		t.Errorf("the whole masks %q", got)
	}
	if got := a.String("first-secret second-secret"); got != "*** second-secret" {
		t.Errorf("a part masks %q", got)
	}
	var none *Set
	none.Part().Add([]string{"third-secret"}, nil)
}

func TestMasked(t *testing.T) {
	type result struct {
		Name  string
		Lines []string
	}
	got, err := Masked(New("hunter-22"), result{"n", []string{"a hunter-22"}})
	if err != nil || got.Name != "n" || got.Lines[0] != "a ***" {
		t.Errorf("%+v %v", got, err)
	}
}
