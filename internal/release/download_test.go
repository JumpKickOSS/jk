package release

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A download takes as long as its bytes keep coming, however slowly; one that brings nothing is
// given up, and says so; its first step names the URL and the size the server gives, its last has
// every byte.
func TestDownload(t *testing.T) {
	defer func(d time.Duration) { stalledAfter = d }(stalledAfter)
	stalledAfter = 1500 * time.Millisecond // a busy machine holds a piece back for hundreds of milliseconds
	body := bytes.Repeat([]byte("x"), 3<<20)
	var stall atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		for n := range 6 { // 6 pieces, 350 ms apart: longer than stalledAfter in all
			_, _ = w.Write(body[n*len(body)/6 : (n+1)*len(body)/6])
			w.(http.Flusher).Flush()
			if stall.Load() && n == 2 {
				<-r.Context().Done()
				return
			}
			time.Sleep(350 * time.Millisecond)
		}
	}))
	defer srv.Close()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var steps []Step
	get := func(file string) error {
		steps = nil
		return download{url: srv.URL + "/1.0.0/jk.tar.gz", root: root, file: file, progress: func(s Step) { steps = append(steps, s) }}.fetch(context.Background())
	}
	if err := get("slow"); err != nil {
		t.Fatalf("a slow download: %v", err)
	}
	if got, _ := root.ReadFile("slow"); !bytes.Equal(got, body) {
		t.Errorf("%d bytes", len(got))
	}
	if len(steps) < 2 || steps[0].From != srv.URL+"/1.0.0/jk.tar.gz" || steps[0].Total != int64(len(body)) || steps[0].Phase != "download" ||
		steps[len(steps)-1].Done != int64(len(body)) {
		t.Errorf("steps %+v", steps)
	}
	stall.Store(true)
	if err := get("stalled"); err == nil || !strings.Contains(err.Error(), "stopped at 1.6 MB of 3.1 MB (the site sent nothing for 1.5s); the next attempt resumes it") {
		t.Errorf("a stalled download: %v", err)
	}
	if fi, err := root.Stat("stalled"); err != nil || fi.Size() != int64(len(body)/2) {
		t.Errorf("what it brought was not kept: %v %v", fi, err)
	}
}

// An update whose archive's download is cut goes on from where it stopped; bytes that are not the
// release's are asked for again, whole; and nothing of either is left once it is placed.
func TestInstallResumesItsDownload(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	site := fakeRelease(t, priv, "1.0.0")
	archive := ArchiveName("1.0.0", runtime.GOOS, runtime.GOARCH)
	whole, err := os.ReadFile(filepath.Join(site, "1.0.0", archive))
	if err != nil {
		t.Fatal(err)
	}
	var cut atomic.Bool
	var ranges []string
	files := http.FileServer(http.Dir(site))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/"+archive) {
			ranges = append(ranges, r.Header.Get("Range"))
			if cut.Load() {
				w.Header().Set("Content-Length", strconv.Itoa(len(whole)))
				_, _ = w.Write(whole[:len(whole)/2])
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			}
		}
		files.ServeHTTP(w, r)
	}))
	defer srv.Close()
	half := strconv.Itoa(len(whole) / 2)
	for _, tc := range []struct {
		name  string
		left  []byte // what an earlier attempt left; nil: a cut one leaves it
		want  string // the Range headers asked with, joined by " then "
		other bool   // a download of another version was left as well
	}{
		{"cut half-way", nil, " then bytes=" + half + "-", false},
		{"complete but not placed", whole, "bytes=" + strconv.Itoa(len(whole)) + "-", false},
		{"another site's bytes", bytes.Repeat([]byte("z"), len(whole)/2), "bytes=" + half + "-" + " then ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			versions := filepath.Join(home, "versions")
			if err := os.MkdirAll(versions, 0o755); err != nil {
				t.Fatal(err)
			}
			ranges = nil
			c := Config{Base: srv.URL, Home: own(t, home), Keys: Keys{pub}, Version: "1.0.0"}
			file := filepath.Join(versions, "."+archive+downloadSuffix)
			if tc.left == nil {
				cut.Store(true)
				_, err := Install(t.Context(), c)
				cut.Store(false)
				if err == nil || !strings.Contains(err.Error(), "the next attempt resumes it") {
					t.Fatalf("the cut download: %v", err)
				}
			} else if err := os.WriteFile(file, tc.left, 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.other {
				if err := os.WriteFile(filepath.Join(versions, ".jk-0.9.0.tar.gz"+downloadSuffix), []byte("y"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Install(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(ranges, " then "); got != tc.want {
				t.Errorf("asked for %q, want %q", got, tc.want)
			}
			if left, _ := filepath.Glob(filepath.Join(versions, ".*"+downloadSuffix)); len(left) > 0 {
				t.Errorf("left %v", left)
			}
		})
	}
}
