package quarantine

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	root := t.TempDir()
	day := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct{ member, container string }{{"orders", "com.acme.OrdersTest"}, {"", "com.acme.CartTest"}, {"orders", "com.acme.OrdersTest"}} {
		if _, err := Add(root, c.member, c.container, "failed, then passed on a re-run", day); err != nil {
			t.Fatal(err)
		}
	}
	q, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Entries) != 2 || q.Entries[0].Container != "com.acme.CartTest" || q.Entries[1].Since != "2026-11-22" {
		t.Fatalf("entries %+v", q.Entries)
	}
	b, _ := os.ReadFile(Path(root))
	if !strings.Contains(string(b), "since = 2026-11-22\n") || !strings.Contains(string(b), `container = "com.acme.OrdersTest"`) || !strings.HasPrefix(string(b), "# Test containers") {
		t.Fatalf("file:\n%s", b)
	}
	if !q.Holds("orders", "com.acme.OrdersTest") || q.Holds("billing", "com.acme.OrdersTest") || !q.Holds("billing", "com.acme.CartTest") {
		t.Fatal("holds")
	}
}

func TestTrackAndRelease(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	_, _ = Add(root, "a", "com.acme.OrdersTest", "", now)
	_, _ = Add(root, "b", "com.acme.OrdersTest", "", now)
	_, _ = Add(root, "b", "org.other.OrdersTest", "", now)
	if _, err := Track(root, "OrdersTest", "88", "", nil); err == nil || !strings.Contains(err.Error(), "several") {
		t.Fatalf("ambiguous short name: %v", err)
	}
	got, err := Track(root, "com.acme.OrdersTest", "PROJ-88", "https://example.test/88", nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("track: %v %v", got, err)
	}
	q, _ := Read(root)
	e, _ := q.Find("a", "com.acme.OrdersTest")
	if e.Issue != "PROJ-88" || e.IssueURL != "https://example.test/88" {
		t.Fatalf("issue %q %q", e.Issue, e.IssueURL)
	}
	if got, _ := Track(root, "Nothing", "1", "", nil); len(got) != 0 {
		t.Fatal("tracked nothing")
	}
	rel, err := Release(root, "com.acme.OrdersTest", nil)
	if err != nil || len(rel) != 2 {
		t.Fatalf("release %v %v", rel, err)
	}
	rel, _ = Release(root, "OrdersTest", nil)
	if len(rel) != 1 {
		t.Fatalf("short name after the other is gone: %v", rel)
	}
	if _, err := os.Stat(Path(root)); !os.IsNotExist(err) {
		t.Fatal("an empty quarantine deletes its file")
	}
}

func TestParseRefusals(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"[[test]]\nmember = \"a\"\n", "no container"},
		{"[[test]]\ncontainer = \"X\"\nname = \"X\"\n", "unknown key"},
		{"[[test]\n", File},
	} {
		if _, err := Parse([]byte(c.text)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.text, err, c.want)
		}
	}
}

func TestIssueOf(t *testing.T) {
	for _, c := range []struct {
		given   []string
		id, url string
		err     bool
	}{
		{[]string{"88"}, "88", "", false},
		{[]string{"https://x.test/88"}, "", "https://x.test/88", false},
		{[]string{"88", "https://x.test/88"}, "88", "https://x.test/88", false},
		{[]string{"88", "x.test/88"}, "", "", true},
		{nil, "", "", true},
	} {
		id, url, err := IssueOf(c.given)
		if (err != nil) != c.err || id != c.id || url != c.url {
			t.Errorf("%v: %q %q %v", c.given, id, url, err)
		}
	}
}

func TestNames(t *testing.T) {
	for _, c := range []struct {
		name, container string
		want            bool
	}{
		{"com.acme.OrdersTest", "com.acme.OrdersTest", true},
		{"OrdersTest", "com.acme.OrdersTest", true},
		{"rdersTest", "com.acme.OrdersTest", false},
		{"orders_test", "./internal/orders_test", true},
	} {
		if got := Names(c.name, c.container); got != c.want {
			t.Errorf("Names(%q, %q) = %v", c.name, c.container, got)
		}
	}
}

func TestPolicyOf(t *testing.T) {
	for _, c := range []struct {
		v    any
		want Policy
		err  bool
	}{
		{nil, DefaultPolicy, false},
		{true, DefaultPolicy, false},
		{false, Policy{0, 20}, false},
		{map[string]any{"flakes": int64(3), "runs": int64(10)}, Policy{3, 10}, false},
		{map[string]any{"flakes": int64(30), "runs": int64(10)}, DefaultPolicy, false},
		{map[string]any{"often": int64(3)}, DefaultPolicy, true},
		{"yes", DefaultPolicy, true},
	} {
		got, err := PolicyOf(c.v)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("%v: %+v %v", c.v, got, err)
		}
	}
}

func TestQuoteRoundTrips(t *testing.T) {
	odd := "a \"quoted\" \\ back\tslash\nnewline \x01 é"
	q := Quarantine{Entries: []Entry{{Container: odd, Reason: odd}}}
	got, err := Parse([]byte(q.Render()))
	if err != nil || len(got.Entries) != 1 || got.Entries[0].Container != odd || got.Entries[0].Reason != odd {
		t.Fatalf("%+v %v\n%s", got, err, q.Render())
	}
}

// Results name a container with the secrets in it masked: an entry is found by that name too.
func TestAnEntryIsNamedAsResultsShowIt(t *testing.T) {
	root := t.TempDir()
	shown := func(name string) string { return strings.ReplaceAll(name, "petshop", "***") }
	if _, err := Add(root, "app", "com.petshop.FlakyTest", "by hand", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"com.***.FlakyTest", "com.petshop.FlakyTest", "FlakyTest"} {
		if got, err := Track(root, name, "PROJ-1", "", shown); err != nil || len(got) != 1 || got[0].Container != "com.petshop.FlakyTest" {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	if got, err := Release(root, "com.***.FlakyTest", shown); err != nil || len(got) != 1 {
		t.Errorf("released %+v %v", got, err)
	}
}
