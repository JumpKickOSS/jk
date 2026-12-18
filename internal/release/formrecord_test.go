package release

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Which release reaches a project's form: one that writes it or a newer one (upgrade only).
func TestIndexReaches(t *testing.T) {
	ix := &Index{
		Forms:    []FormLine{{Form: 1, Newest: "1.0.0"}, {Form: 2, Newest: "2.0.0"}},
		Releases: []Release{{Version: "2.0.0", Form: 2, ReadsSince: 1}, {Version: "2.1.0", Form: 3, ReadsSince: 3}},
	}
	for _, tc := range []struct {
		v    string
		form int
		want bool
	}{
		{"2.0.0", 2, true},
		{"2.0.0", 1, true},
		{"2.0.0", 3, false},
		{"2.1.0", 2, true}, // it reads no form 2, and brings the project forward
		{"2.1.0", 3, true},
		{"1.0.0", 1, true}, // a form's newest, with no release line
		{"1.0.0", 2, false},
		{"9.9.9", 1, false}, // not a release the index names
	} {
		if got := ix.Reaches(tc.v, tc.form); got != tc.want {
			t.Errorf("Reaches(%s, %d) = %v, want %v", tc.v, tc.form, got, tc.want)
		}
	}
	if (*Index)(nil).Reaches("2.0.0", 2) {
		t.Error("no index vouches for a release")
	}
}

// StageForForm: a release of the form staged and proved; then, with nothing staged, the last check
// answers for FormCheckEvery without a request; a refused release that reaches the form is
// answered before any request; and a release of an older form is not taken.
func TestStageForForm(t *testing.T) {
	priv := testReleaseKey // the home trusts it (installed): its kept index verifies
	pub := priv.Public().(ed25519.PublicKey)
	site := fakeRelease(t, priv, "1.0.0", "1.0.1")
	ix := &Index{Issued: time.Now().Add(-time.Minute).Truncate(time.Second), Forms: []FormLine{{Form: 1, Newest: "1.0.0"}, {Form: 2, Newest: "1.0.1"}},
		Releases: []Release{{Version: "1.0.0", Form: 1, ReadsSince: 1}, {Version: "1.0.1", Form: 2, ReadsSince: 1}}}
	b := ix.Bytes()
	for name, data := range map[string][]byte{IndexFile: b, IndexSigFile: Sign(priv, b)} {
		if err := os.WriteFile(filepath.Join(site, filepath.FromSlash(name)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var asked atomic.Int32
	files := http.FileServer(http.Dir(site))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked.Add(1); files.ServeHTTP(w, r) }))
	defer srv.Close()
	home := t.TempDir()
	installed(t, home, "1.0.0")
	u := &Updater{Config: Config{Home: own(t, home), Base: srv.URL, Keys: Keys{pub}}, Running: "1.0.0",
		PreFlight: func(context.Context, string, string) error { return nil }}
	now := time.Now()
	ctx := context.Background()

	// Form 3: no release writes it. One check, then the record answers.
	st, err := StageForForm(ctx, u, 3, now)
	if err != nil || st.Staged != "" || st.Refused != nil || st.Checked.IsZero() || asked.Load() == 0 {
		t.Fatalf("form 3: %+v, %v (asked %d)", st, err, asked.Load())
	}
	n := asked.Load()
	if st, err := StageForForm(ctx, u, 3, now.Add(FormCheckEvery/2)); err != nil || st.Staged != "" || st.Checked.IsZero() || asked.Load() != n {
		t.Fatalf("form 3 again within %s asked the site (%d requests): %+v, %v", FormCheckEvery, asked.Load()-n, st, err)
	}
	// 1.0.1 was staged by that check (it is newer), and writes form 2: taken as it is, no request.
	if Staged(home) != "1.0.1" {
		t.Fatalf("staged %q", Staged(home))
	}
	if st, err := StageForForm(ctx, u, 2, now.Add(time.Minute)); err != nil || st.Staged != "1.0.1" || asked.Load() != n {
		t.Fatalf("form 2: %+v, %v (%d requests)", st, err, asked.Load()-n)
	}
	// Refused here: answered from the record, before any request, whenever the last check was.
	if err := DropStaged(own(t, home)); err != nil {
		t.Fatal(err)
	}
	if err := Refuse(own(t, home), "1.0.1", "jk --version failed", now); err != nil {
		t.Fatal(err)
	}
	st, err = StageForForm(ctx, u, 2, now.Add(time.Hour))
	if err != nil || st.Refused == nil || st.Refused.Version != "1.0.1" || st.Refused.Why != "jk --version failed" || asked.Load() != n {
		t.Fatalf("a refused release: %+v, %v (%d requests)", st, err, asked.Load()-n)
	}
	msg := RefusedRelease("jk-lock.toml", 2, "1.0.0", *st.Refused, now.Add(time.Hour))
	if !strings.Contains(msg, "jk 1.0.1, which writes it, is refused on this machine since 1 h ago (jk --version failed): jk self update 1.0.1") {
		t.Errorf("RefusedRelease: %s", msg)
	}
}

// The one reading of the off switch: the switch first (the environment over the home's
// config.toml), then CI; a refusal's remedy follows the cause.
func TestUpdatesOff(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		env        map[string]string
		why        string
		ci         bool
	}{
		{"on", "", nil, "", false},
		{"env off", "", map[string]string{"JK_AUTO_UPDATE": "0"}, "auto-update is off (JK_AUTO_UPDATE)", false},
		{"config off", "[config]\nauto-update = false\n", nil, "auto-update is off (", false},
		{"env over config", "[config]\nauto-update = false\n", map[string]string{"JK_AUTO_UPDATE": "1"}, "", false},
		{"CI", "", map[string]string{"CI": "true"}, "CI=true", true},
		{"the switch before CI", "", map[string]string{"CI": "true", "JK_AUTO_UPDATE": "0"}, "auto-update is off", false},
		{"CI=false", "", map[string]string{"CI": "false"}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.file), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			why, ci := UpdatesOff(home, func(k string) (string, bool) { v, ok := tc.env[k]; return v, ok })
			if ci != tc.ci || (tc.why == "") != (why == "") || !strings.Contains(why, tc.why) {
				t.Fatalf("UpdatesOff = %q, ci %v; want %q, ci %v", why, ci, tc.why, tc.ci)
			}
			if why == "" {
				return
			}
			remedy := FrozenRefusal("jk-lock.toml", 0, why, "1.0.0") + NewerFrozen("jk-lock.toml", 9, "1.0.0", why)
			if onCI := strings.Contains(remedy, "with its installer") && strings.Contains(remedy, "developer's machine"); onCI != ci {
				t.Errorf("the remedies do not follow the cause (%q):\n%s", why, remedy)
			}
			if strings.Contains(remedy, "turn updates on") == ci {
				t.Errorf("turning updates on is a remedy only off CI (%q):\n%s", why, remedy)
			}
		})
	}
}
