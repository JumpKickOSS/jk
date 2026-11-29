// Package sse writes Server-Sent Events and fans one daemon-wide stream out to many readers.
//
// Two pieces, both standard library only:
//
//   - [Writer] frames events on an [http.ResponseWriter]: the headers that keep proxies from
//     buffering, `id:`/`event:`/`data:` frames, comment heartbeats, and a deadline on every write
//     so a client that stops reading ends its stream instead of holding a goroutine forever.
//   - [Hub] is the broadcast side of the dashboard stream: [Hub.Publish] never blocks, each
//     subscriber has a bounded queue that sheds low-priority frames first, and the last frames are
//     kept in a ring so a reconnect that names `Last-Event-ID` is replayed exactly what it missed.
//
// A job's own stream does not need the hub: the daemon keeps every event of a job, so its reader
// pulls by sequence number and a slow reader only falls behind (see package httpapi).
package sse

import (
	"bytes"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// DefaultWriteLimit is how long one write may wait on a client that stopped reading.
const DefaultWriteLimit = 30 * time.Second

// Writer writes one event stream. It is not safe for concurrent use: one goroutine (the
// handler's) writes.
type Writer struct {
	w     http.ResponseWriter
	rc    *http.ResponseController
	limit time.Duration
	buf   bytes.Buffer
}

// Start sends the stream's headers and status 200, and returns its writer. writeLimit bounds
// each later write (0 means [DefaultWriteLimit]).
func Start(w http.ResponseWriter, writeLimit time.Duration) (*Writer, error) {
	if writeLimit <= 0 {
		writeLimit = DefaultWriteLimit
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	// no-transform keeps compressing proxies from holding frames back; X-Accel-Buffering is nginx's.
	h.Set("Cache-Control", "no-store, no-transform")
	h.Set("X-Accel-Buffering", "no")
	h.Del("Content-Length")
	s := &Writer{w: w, rc: http.NewResponseController(w), limit: writeLimit}
	s.deadline()
	w.WriteHeader(http.StatusOK)
	return s, s.flush()
}

// Event writes one frame. id may be empty (the frame then leaves the reader's last event id as
// it was); eventType empty means the default `message`. data is written as one `data:` line per
// line it holds.
func (s *Writer) Event(id, eventType string, data []byte) error {
	s.buf.Reset()
	AppendFrame(&s.buf, id, eventType, data)
	return s.write(s.buf.Bytes())
}

// Comment writes a comment line, which no EventSource handler sees: a heartbeat.
func (s *Writer) Comment(text string) error {
	s.buf.Reset()
	s.buf.WriteString(": ")
	s.buf.WriteString(oneLine(text))
	s.buf.WriteString("\n\n")
	return s.write(s.buf.Bytes())
}

// Retry tells the reader how long to wait before reconnecting.
func (s *Writer) Retry(d time.Duration) error {
	return s.write([]byte("retry: " + strconv.FormatInt(d.Milliseconds(), 10) + "\n\n"))
}

func (s *Writer) write(p []byte) error {
	s.deadline()
	if _, err := s.w.Write(p); err != nil {
		return err
	}
	return s.flush()
}

// deadline arms the per-write deadline. A writer that cannot take one (a test recorder) is fine.
func (s *Writer) deadline() {
	_ = s.rc.SetWriteDeadline(time.Now().Add(s.limit))
}

func (s *Writer) flush() error {
	if err := s.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// AppendFrame appends one SSE frame to b. CR and LF never reach the id or the event name (they
// would end the field early); data is split on line breaks into `data:` lines.
func AppendFrame(b *bytes.Buffer, id, eventType string, data []byte) {
	if id != "" {
		b.WriteString("id: ")
		b.WriteString(oneLine(id))
		b.WriteByte('\n')
	}
	if eventType != "" {
		b.WriteString("event: ")
		b.WriteString(oneLine(eventType))
		b.WriteByte('\n')
	}
	for {
		i := bytes.IndexAny(data, "\r\n")
		if i < 0 {
			b.WriteString("data: ")
			b.Write(data)
			b.WriteByte('\n')
			break
		}
		b.WriteString("data: ")
		b.Write(data[:i])
		b.WriteByte('\n')
		if data[i] == '\r' && i+1 < len(data) && data[i+1] == '\n' {
			i++
		}
		data = data[i+1:]
	}
	b.WriteByte('\n')
}

func oneLine(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

// LastEventID is the id a reconnecting reader names: the `Last-Event-ID` header EventSource sends
// on its own, else the `lastEventId` query parameter a page sets when it re-creates a stream.
// ok is false when neither is present or the value is not a non-negative integer.
func LastEventID(r *http.Request) (id int64, ok bool) {
	raw := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("lastEventId"))
	}
	if raw == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
