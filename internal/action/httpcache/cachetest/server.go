// Package cachetest is an in-memory remote cache service speaking protocol 0, for tests: records
// by key, blobs by digest, small blobs inline and large ones through signed URLs on a second
// origin (the object store), and a bearer token it can require.
package cachetest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// Server is the service and its store.
type Server struct {
	// URL is the service's base.
	URL string
	// Token, when set, must arrive as "Bearer <Token>".
	Token string
	// ReadOnly answers writes read_only.
	ReadOnly bool
	// DirectMin is the size from which blobs go through signed URLs (default 1 MiB).
	DirectMin int64
	// Seed is the key seed the service issues (GET key-seed); nil answers 404.
	Seed   []byte
	SeedID string

	api, store *httptest.Server
	mu         sync.Mutex
	records    map[string]string
	blobs      map[string][]byte
	staged     map[string][]byte
	// Calls counts requests by path ("records/lookup", "PUT records", "store GET", …).
	Calls map[string]int
}

// New starts a server; Close stops it.
func New() *Server {
	s := &Server{records: map[string]string{}, blobs: map[string][]byte{}, staged: map[string][]byte{}, Calls: map[string]int{}, DirectMin: 1 << 20}
	s.store = httptest.NewServer(http.HandlerFunc(s.serveStore))
	s.api = httptest.NewServer(http.HandlerFunc(s.serveAPI))
	s.URL = s.api.URL + "/cache"
	return s
}

// Close stops both origins.
func (s *Server) Close() { s.api.Close(); s.store.Close() }

// Records is how many records the service holds.
func (s *Server) Records() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.records) }

// Blobs is how many blobs it holds.
func (s *Server) Blobs() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.blobs) }

// RecordKeys are the keys the service holds records under.
func (s *Server) RecordKeys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.records))
	for k := range s.records {
		out = append(out, k)
	}
	return out
}

// Record is the record text held under key ("" none).
func (s *Server) Record(key string) string { s.mu.Lock(); defer s.mu.Unlock(); return s.records[key] }

// SetRecord replaces the record under key, as a store that was tampered with would serve it.
func (s *Server) SetRecord(key, text string) { s.mu.Lock(); defer s.mu.Unlock(); s.records[key] = text }

// BlobHashes are the digests of the blobs the service holds.
func (s *Server) BlobHashes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.blobs))
	for h := range s.blobs {
		out = append(out, h)
	}
	return out
}

// Blob is the blob the service holds under hash.
func (s *Server) Blob(hash string) []byte { s.mu.Lock(); defer s.mu.Unlock(); return s.blobs[hash] }

// SetBlob replaces the bytes held under hash, which then no longer match it.
func (s *Server) SetBlob(hash string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[hash] = data
}

// Count is the calls made to name.
func (s *Server) Count(name string) int { s.mu.Lock(); defer s.mu.Unlock(); return s.Calls[name] }

type ref struct {
	Hash string `json:"hash"`
	Size int64  `json:"size,omitempty"`
	Data string `json:"data,omitempty"`
}

func problem(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "code": code})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	path, ok := strings.CutPrefix(r.URL.Path, "/cache/v0/")
	if !ok || r.Header.Get("JK-Protocol") != "0" {
		problem(w, http.StatusBadRequest, "unsupported_protocol")
		return
	}
	if s.Token != "" && r.Header.Get("Authorization") != "Bearer "+s.Token {
		problem(w, http.StatusUnauthorized, "unauthenticated")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	name := path
	if r.Method == http.MethodPut {
		name = "PUT records"
	}
	s.Calls[name]++
	var body struct {
		Keys    []string `json:"keys"`
		Digests []ref    `json:"digests"`
		Blobs   []ref    `json:"blobs"`
		Record  string   `json:"record"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	write := r.Method == http.MethodPut || strings.Contains(path, "upload") || path == "blobs/commit"
	if write && s.ReadOnly {
		problem(w, http.StatusForbidden, "read_only")
		return
	}
	switch {
	case path == "capabilities":
		reply(w, map[string]any{"protocol_versions": []int{0}, "scope": map[string]any{"write": !s.ReadOnly}, "status": "ok",
			"limits": map[string]any{"batch_entries": 100, "batch_bytes": 4 << 20, "direct_transfer_min_bytes": s.DirectMin}})
	case path == "key-seed":
		if s.Seed == nil {
			problem(w, http.StatusNotFound, "not_found")
			return
		}
		reply(w, map[string]any{"version": 1, "seed_id": s.SeedID, "seed": base64.StdEncoding.EncodeToString(s.Seed)})
	case path == "records/lookup":
		var found []map[string]string
		for _, k := range body.Keys {
			if rec, ok := s.records[k]; ok {
				found = append(found, map[string]string{"key": k, "record": rec})
			}
		}
		reply(w, map[string]any{"found": found})
	case strings.HasPrefix(path, "records/") && r.Method == http.MethodPut:
		key := strings.TrimPrefix(path, "records/")
		if _, ok := s.records[key]; ok {
			problem(w, http.StatusConflict, "conflict")
			return
		}
		s.records[key] = body.Record
		w.WriteHeader(http.StatusNoContent)
	case path == "blobs/missing":
		var missing []ref
		for _, d := range body.Digests {
			if _, ok := s.blobs[d.Hash]; !ok {
				missing = append(missing, ref{Hash: d.Hash})
			}
		}
		reply(w, map[string]any{"missing": missing})
	case path == "blobs/batch-read":
		var out []ref
		for _, d := range body.Digests {
			if b, ok := s.blobs[d.Hash]; ok {
				out = append(out, ref{Hash: d.Hash, Data: base64.StdEncoding.EncodeToString(b)})
			}
		}
		reply(w, map[string]any{"blobs": out})
	case path == "blobs/batch-upload":
		for _, b := range body.Blobs {
			data, err := base64.StdEncoding.DecodeString(b.Data)
			if err != nil || !matches(b.Hash, data) {
				problem(w, http.StatusBadRequest, "digest_mismatch")
				return
			}
			s.blobs[b.Hash] = data
		}
		w.WriteHeader(http.StatusNoContent)
	case path == "blobs/download-urls" || path == "blobs/upload-urls":
		var reqs []map[string]any
		for _, b := range body.Blobs {
			if path == "blobs/download-urls" {
				if _, ok := s.blobs[b.Hash]; !ok {
					continue
				}
			}
			reqs = append(reqs, map[string]any{"hash": b.Hash, "url": s.store.URL + "/o/" + b.Hash + "?sig=x", "headers": map[string]string{"X-Signed": "1"}})
		}
		reply(w, map[string]any{"requests": reqs})
	case path == "blobs/commit":
		var absent []ref
		for _, b := range body.Blobs {
			if data, ok := s.staged[b.Hash]; ok && matches(b.Hash, data) {
				s.blobs[b.Hash] = data
				delete(s.staged, b.Hash)
			} else if _, ok := s.blobs[b.Hash]; !ok {
				absent = append(absent, ref{Hash: b.Hash})
			}
		}
		reply(w, map[string]any{"absent": absent})
	default:
		problem(w, http.StatusNotFound, "not_found")
	}
}

// serveStore is the object store behind the signed URLs: it must never see the service's
// credential.
func (s *Server) serveStore(w http.ResponseWriter, r *http.Request) {
	hash := strings.TrimPrefix(r.URL.Path, "/o/")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Calls["store "+r.Method]++
	if r.Header.Get("Authorization") != "" || r.Header.Get("X-Signed") != "1" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodGet:
		b, ok := s.blobs[hash]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(b)
	case http.MethodPut:
		data, _ := io.ReadAll(r.Body)
		s.staged[hash] = data
		w.WriteHeader(http.StatusOK)
	}
}

func matches(hash string, data []byte) bool {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == hash
}
