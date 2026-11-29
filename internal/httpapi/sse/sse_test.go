package sse

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAppendFrame(t *testing.T) {
	cases := []struct {
		id, typ, data, want string
	}{
		{"1", "job-started", `{"a":1}`, "id: 1\nevent: job-started\ndata: {\"a\":1}\n\n"},
		{"", "", "x", "data: x\n\n"},
		{"", "e", "", "event: e\ndata: \n\n"},
		{"", "e", "a\nb\r\nc\rd", "event: e\ndata: a\ndata: b\ndata: c\ndata: d\n\n"},
		{"1\n2", "bad\r\ntype", "x", "id: 1 2\nevent: bad  type\ndata: x\n\n"},
	}
	for _, c := range cases {
		var b bytes.Buffer
		AppendFrame(&b, c.id, c.typ, []byte(c.data))
		if b.String() != c.want {
			t.Errorf("AppendFrame(%q,%q,%q) = %q, want %q", c.id, c.typ, c.data, b.String(), c.want)
		}
	}
}

func TestWriter(t *testing.T) {
	rec := httptest.NewRecorder()
	w, err := Start(rec, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Event("7", "x", []byte("{}"))
	_ = w.Comment("heartbeat\nsneaky")
	_ = w.Retry(1500 * time.Millisecond)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/event-stream; charset=utf-8" ||
		rec.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	want := "id: 7\nevent: x\ndata: {}\n\n: heartbeat sneaky\n\nretry: 1500\n\n"
	if rec.Body.String() != want {
		t.Fatalf("%q", rec.Body.String())
	}
}

func TestLastEventID(t *testing.T) {
	cases := []struct {
		header, query string
		id            int64
		ok            bool
	}{
		{"", "", 0, false},
		{"12", "", 12, true},
		{" 12 ", "", 12, true},
		{"", "9", 9, true},
		{"3", "9", 3, true},
		{"-1", "", 0, false},
		{"x", "", 0, false},
		{"0", "", 0, true},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/api/events?lastEventId="+c.query, nil)
		if c.header != "" {
			r.Header.Set("Last-Event-ID", c.header)
		}
		id, ok := LastEventID(r)
		if id != c.id || ok != c.ok {
			t.Errorf("header %q query %q: %d %v", c.header, c.query, id, ok)
		}
	}
	_ = http.MethodGet
}

func ids(fs []Frame) string {
	var parts []string
	for _, f := range fs {
		parts = append(parts, fmt.Sprintf("%d:%s", f.ID, f.Type))
	}
	return strings.Join(parts, " ")
}

func TestHubReplay(t *testing.T) {
	h := NewHub(HubOptions{FirstID: 100, RingFrames: 3})
	for _, typ := range []string{"a", "b", "c", "d"} {
		h.Publish(typ, []byte(typ))
	}
	if h.LastID() != 103 {
		t.Fatalf("last id %d", h.LastID())
	}
	cases := []struct {
		after    int64
		has      bool
		replayed bool
		want     string
	}{
		{0, false, false, ""},
		{101, true, true, "102:c 103:d"},
		{100, true, true, "101:b 102:c 103:d"}, // just before the oldest kept
		{103, true, true, ""},                  // caught up
		{99, true, false, ""},                  // older than the ring
		{104, true, false, ""},                 // from the future (another process)
	}
	for _, c := range cases {
		s, replayed := h.Subscribe(c.after, c.has)
		got, ended, _ := s.Take(nil)
		if replayed != c.replayed || ids(got) != c.want || ended {
			t.Errorf("after %d: replayed %v frames %q ended %v", c.after, replayed, ids(got), ended)
		}
		h.Unsubscribe(s)
	}
}

func TestHubRingByteBound(t *testing.T) {
	h := NewHub(HubOptions{RingBytes: 10})
	for i := 0; i < 5; i++ {
		h.Publish("x", []byte("abcd"))
	}
	s, replayed := h.Subscribe(h.LastID()-4, true)
	got, _, _ := s.Take(nil)
	if replayed || len(got) != 0 {
		t.Fatalf("a position the byte bound dropped replays: %v %d", replayed, len(got))
	}
	s2, replayed := h.Subscribe(h.LastID()-2, true)
	got, _, _ = s2.Take(nil)
	if !replayed || len(got) != 2 {
		t.Fatalf("kept frames: %v %d", replayed, len(got))
	}
}

func TestHubShedsBeforeCutting(t *testing.T) {
	h := NewHub(HubOptions{QueueFrames: 4})
	s, _ := h.Subscribe(0, false)
	// A queue full of sheddable progress: newer progress evicts the oldest, structure evicts progress.
	for i := 0; i < 4; i++ {
		h.Publish("progress", nil)
	}
	h.Publish("step-finished", nil)
	h.Publish("progress", nil)
	got, ended, cut := s.Take(nil)
	if ended || cut || len(got) != 4 || s.Dropped() != 2 {
		t.Fatalf("frames %q ended %v cut %v dropped %d", ids(got), ended, cut, s.Dropped())
	}
	if got[len(got)-1].Type != "progress" || got[len(got)-2].Type != "step-finished" {
		t.Fatalf("the freshest sample and the structure survive: %q", ids(got))
	}
	// A queue of structure only: one more structural frame cuts the reader off.
	s2, _ := h.Subscribe(0, false)
	for i := 0; i < 4; i++ {
		h.Publish("step-started", nil)
	}
	h.Publish("progress", nil) // sheddable and nothing to evict: dropped, not cut
	if _, ended, _ := s2.Take(nil); ended {
		t.Fatal("cut over a sheddable frame")
	}
	for i := 0; i < 5; i++ {
		h.Publish("step-started", nil)
	}
	if _, ended, cut := s2.Take(nil); !ended || !cut {
		t.Fatalf("a reader that cannot keep structure is cut: ended %v cut %v", ended, cut)
	}
	// Deliver is never shed and reaches one reader.
	s3, _ := h.Subscribe(0, false)
	s3.Deliver(Frame{Type: "presence"})
	if got, _, _ := s3.Take(nil); len(got) != 1 || got[0].ID != 0 {
		t.Fatalf("delivered %q", ids(got))
	}
}

func TestHubConcurrentPublishAndClose(t *testing.T) {
	h := NewHub(HubOptions{QueueFrames: 8})
	var wg sync.WaitGroup
	subs := make([]*Sub, 4)
	for i := range subs {
		subs[i], _ = h.Subscribe(0, false)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				h.Publish("output", []byte("x"))
			}
		}()
	}
	for _, s := range subs {
		wg.Add(1)
		go func(s *Sub) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				s.Take(nil)
			}
		}(s)
	}
	wg.Wait()
	h.Close()
	for _, s := range subs {
		select {
		case <-s.Ready():
		default:
		}
		if _, ended, _ := s.Take(nil); !ended {
			t.Fatal("Close leaves a subscription open")
		}
	}
	if h.Publish("x", nil) != 0 || h.Subscribers() != 0 {
		t.Fatal("publish after close")
	}
	s, _ := h.Subscribe(0, false)
	if _, ended, _ := s.Take(nil); !ended {
		t.Fatal("subscribe after close")
	}
}
