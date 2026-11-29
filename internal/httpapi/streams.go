package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"jumpkick.build/jk/internal/httpapi/sse"
)

// jobBatch is how many events one read of a job's log takes.
const jobBatch = 256

// jobStream is GET /api/jobs/{id}/events: the job's events as SSE, `id:` = seq and `event:` = type,
// from the seq after `Last-Event-ID` (or `?lastEventId=`; or from `?fromSeq=`, as job/attach), to
// its last. The stream ends after the job's last event; a reconnect that has everything is a 204,
// which EventSource takes as "stop". The job's events are read from the daemon's log, so a slow
// reader falls behind without ever holding the job up.
func (s *Server) jobStream(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "an event stream is not read with HEAD", CodeMethodNotFound, nil)
		return
	}
	if s.opt.Jobs == nil {
		unsupported(w)
		return
	}
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	after := int64(0)
	if v, ok := sse.LastEventID(r); ok {
		after = v
	} else if v := r.URL.Query().Get("fromSeq"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "fromSeq is a positive integer", CodeInvalidParams, nil)
			return
		}
		after = n - 1
	}
	info, err := s.opt.Jobs.Job(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if info.Settled && after >= info.LastSeq {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	out, err := sse.Start(w, s.opt.WriteTimeout)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		select {
		case <-s.closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	for {
		wait, stop := context.WithTimeout(ctx, s.opt.Heartbeat)
		events, done, err := s.opt.Jobs.JobEvents(wait, id, after, jobBatch)
		stop()
		for _, e := range events {
			if e.Seq <= after {
				continue // a reader never sees an event twice
			}
			if out.Event(strconv.FormatInt(e.Seq, 10), e.Type, e.Data) != nil {
				return
			}
			after = e.Seq
		}
		if err == nil && done {
			return // the job's last event is out; a reconnect gets a 204
		}
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return // the client left or the server is closing
		case errors.Is(err, context.DeadlineExceeded):
			if out.Comment("heartbeat") != nil {
				return
			}
		default:
			s.opt.Logf("httpapi: job %d events: %v", id, err)
			return
		}
	}
}

// dashboardStream is GET /api/events: every job's events and the dashboard's own frames, from
// [Server.Publish]. `id:` is the daemon-wide frame id. A reconnect naming an id the replay ring
// still holds gets every frame after it; any other connect gets the [Snapshotter]'s frames first.
// The first frame is `presence` `{stream, every}`, repeated every PresenceEvery; the page answers
// with POST /api/events/{stream}. A reader that falls behind loses sheddable frames (progress,
// output, vitals) first, and is cut off rather than lose a structural one; it then reconnects and
// is replayed from the ring.
func (s *Server) dashboardStream(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "an event stream is not read with HEAD", CodeMethodNotFound, nil)
		return
	}
	afterID, hasAfter := sse.LastEventID(r)
	sub, replayed := s.hub.Subscribe(afterID, hasAfter)
	defer s.hub.Unsubscribe(sub)
	stream := newStreamID()
	s.mu.Lock()
	s.tabs[stream] = sub
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.tabs, stream)
		s.mu.Unlock()
		if s.opt.Presence != nil {
			s.opt.Presence.StreamClosed(stream)
		}
	}()

	out, err := sse.Start(w, s.opt.WriteTimeout)
	if err != nil {
		return
	}
	if s.opt.Presence != nil {
		s.opt.Presence.StreamOpened(stream)
	}
	presence, _ := json.Marshal(map[string]any{"stream": stream, "every": s.opt.PresenceEvery.Milliseconds()})
	if out.Event("", "presence", presence) != nil {
		return
	}
	if !replayed && s.opt.Snapshotter != nil {
		frames, err := s.opt.Snapshotter.Snapshot(r.Context())
		if err != nil {
			s.opt.Logf("httpapi: dashboard snapshot: %v", err)
		}
		for _, e := range frames {
			if out.Event("", e.Type, e.Data) != nil {
				return
			}
		}
	}

	heartbeat := time.NewTicker(s.opt.Heartbeat)
	defer heartbeat.Stop()
	ping := time.NewTicker(s.opt.PresenceEvery)
	defer ping.Stop()
	var batch []sse.Frame
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.closing:
			return
		case <-ping.C:
			if out.Event("", "presence", presence) != nil {
				return
			}
		case <-heartbeat.C:
			if out.Comment("heartbeat") != nil {
				return
			}
		case <-sub.Ready():
			var ended, cut bool
			batch, ended, cut = sub.Take(batch[:0])
			for _, f := range batch {
				id := ""
				if f.ID != 0 {
					id = strconv.FormatInt(f.ID, 10)
				}
				if out.Event(id, f.Type, f.Data) != nil {
					return
				}
			}
			if cut {
				// Ask for a prompt reconnect; the page resumes from its last id.
				_ = out.Retry(250 * time.Millisecond)
			}
			if ended {
				return
			}
			heartbeat.Reset(s.opt.Heartbeat)
		}
	}
}

// presence is POST /api/events/{stream}: the tab on that stream says how it stands. 404 once the
// stream has ended (the page's next connect names a new one).
func (s *Server) presence(w http.ResponseWriter, r *http.Request) {
	stream, ok := segment(w, r, "stream")
	if !ok {
		return
	}
	body, ok := s.readObject(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	_, open := s.tabs[stream]
	s.mu.Unlock()
	if !open {
		writeError(w, http.StatusNotFound, "no such stream: "+stream, CodeUnknownJob, nil)
		return
	}
	if s.opt.Presence != nil {
		raw, _ := json.Marshal(body)
		s.opt.Presence.StreamReport(stream, raw)
	}
	writeRaw(w, http.StatusOK, []byte("{}"))
}

func newStreamID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
