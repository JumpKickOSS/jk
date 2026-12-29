// Package httpcache is a remote tier for the action cache (action.Backend) over the reference
// engine's remote cache protocol, version 0: JSON over HTTPS under <base>/v0/, the action records
// as their shared text and the blobs they name, small blobs inline (base64) and large ones through
// the signed URLs the service hands out.
//
//	GET  /v0/capabilities          protocol_versions, scope.write, status, limits
//	GET  /v0/key-seed              {version: 1, seed_id, seed (base64)}; 404: none issued
//	POST /v0/records/lookup        {keys, platform, follow, accept} -> {found: [{key, record}]}
//	PUT  /v0/records/<key>         {record}
//	POST /v0/blobs/missing         {digests: [{hash, size}]} -> {missing: [{hash}]}
//	POST /v0/blobs/batch-read      {digests} -> {blobs: [{hash, data}]}
//	POST /v0/blobs/download-urls   {blobs} -> {requests: [{hash, url, headers}]}; then GET each
//	POST /v0/blobs/batch-upload    {blobs: [{hash, size, data}]}
//	POST /v0/blobs/upload-urls     {blobs} -> {requests}; PUT each; POST /v0/blobs/commit {blobs}
//
// Every request carries JK-Protocol: 0. Errors are problem JSON with a code: conflict (the first
// record stays) is success; blobs_missing asks for the blobs again; forbidden, read_only,
// unauthenticated and unsupported_protocol refuse writes for the rest of the daemon's life;
// unavailable, rate_limited, 429 and 5xx are worth a retry later; the rest skip the one item.
//
// A read that fails takes the tier down for a while (Config.Backoff), so a build never waits on
// a store it cannot reach twice, nor long on one that answers slowly (bound.go); a miss is never an
// error. The credential goes only to the
// service's own origin, never to a signed URL.
package httpcache

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/webreq"
)

// Defaults of the service's limits when its capabilities name none, as the reference engine's.
const (
	defaultBatchEntries = 1000
	defaultBatchBytes   = 4 << 20
	defaultDirectMin    = 1 << 20
	protocolHeader      = "JK-Protocol"
)

// Config is one remote tier.
type Config struct {
	// URL is the service's base (https://cache.example/jk; http only to a loopback host).
	URL string
	// Write lets this client upload (the service may still refuse).
	Write bool
	// Authorization is the header value sent to the service's origin ("" none).
	Authorization string
	// Client is the HTTP client; by default one that keeps the credential to the service's origin
	// (webreq.Redirect). The bounds on time are this package's, not the client's.
	Client *http.Client
	// Proxies are the proxy variables every request goes by, the uploads behind a build among
	// them (netproxy.Of the asker's environment; nil: the request's context says). Not used with Client.
	Proxies map[string]string
	// Stall is how long a transfer may move no byte (10 s by default), and Lookup how long a
	// lookup may take (5 s by default).
	Stall, Lookup time.Duration
	// Backoff is how long the tier stays down after a read fails; default one minute.
	Backoff time.Duration
	// Version is jk's version, sent as User-Agent.
	Version string
	// Log receives one line per tier event (down, writes refused); nil discards.
	Log func(string)
}

// Backend is the remote tier.
type Backend struct {
	cfg  Config
	base *url.URL

	mu       sync.Mutex
	caps     *capabilities
	capsAt   time.Time
	downTill time.Time
	waits    [slowWindow]time.Duration // what the last lookups waited, a ring
	nwaits   int

	writesOff atomic.Bool
}

var _ action.Backend = (*Backend)(nil)

// New checks cfg's URL: https, or http to a loopback host; no login in it.
func New(cfg Config) (*Backend, error) {
	u, err := url.Parse(strings.TrimRight(cfg.URL, "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("remote cache: %s is not a URL", webreq.Redact(cfg.URL))
	}
	if u.User != nil {
		return nil, fmt.Errorf("remote cache: %s carries a login; store the credential instead", webreq.Redact(cfg.URL))
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !webreq.Loopback(u.Hostname()) {
			return nil, fmt.Errorf("remote cache: %s is plain http to a host that is not this machine; use https", webreq.Redact(cfg.URL))
		}
	default:
		return nil, fmt.Errorf("remote cache: %s: the scheme must be https", webreq.Redact(cfg.URL))
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Transport: netproxy.Bound(cfg.Proxies), CheckRedirect: webreq.Redirect}
	}
	if cfg.Stall <= 0 {
		cfg.Stall = defaultStall
	}
	if cfg.Lookup <= 0 {
		cfg.Lookup = defaultLookup
	}
	if cfg.Backoff <= 0 {
		cfg.Backoff = time.Minute
	}
	if cfg.Log == nil {
		cfg.Log = func(string) {}
	}
	return &Backend{cfg: cfg, base: u}, nil
}

// Name is the service's host.
func (b *Backend) Name() string { return b.base.Host }

// Writable reports whether this client uploads: configured to, and not refused.
func (b *Backend) Writable() bool { return b.cfg.Write && !b.writesOff.Load() }

type capabilities struct {
	Versions []int `json:"protocol_versions"`
	Scope    struct {
		Write bool `json:"write"`
	} `json:"scope"`
	Status string `json:"status"`
	Limits struct {
		BatchEntries int   `json:"batch_entries"`
		BatchBytes   int64 `json:"batch_bytes"`
		DirectMin    int64 `json:"direct_transfer_min_bytes"`
	} `json:"limits"`
}

// problem is an RFC 9457 answer with the protocol's code.
type problem struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
	// Missing lists the blobs a record put found absent (blobs_missing).
	Missing []hashRef `json:"missing"`
}

func (p *problem) Error() string {
	if p.Detail != "" {
		return fmt.Sprintf("%s (%d): %s", p.Code, p.Status, p.Detail)
	}
	return fmt.Sprintf("%s (%d)", p.Code, p.Status)
}

type hashRef struct {
	Hash string `json:"hash"`
	Size int64  `json:"size,omitempty"`
}

type signed struct {
	Hash    string            `json:"hash"`
	URL     string            `json:"url"`
	Method  string            `json:"method,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// errDown is a read the tier refused because a recent one failed.
var errDown = errors.New("remote cache: down after a failure; retrying later")

func (b *Backend) down() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return time.Now().Before(b.downTill)
}

// readErr is a read's failure: it takes the tier down, unless the caller's own end (a job
// cancelled) is what stopped the read.
func (b *Backend) readErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return b.fail(err)
}

func (b *Backend) fail(err error) error {
	b.mu.Lock()
	first := !time.Now().Before(b.downTill)
	b.downTill = time.Now().Add(b.cfg.Backoff)
	b.mu.Unlock()
	if first {
		b.cfg.Log(fmt.Sprintf("remote cache %s unreachable, off for %s: %v", b.Name(), b.cfg.Backoff, err))
	}
	return err
}

// call sends one request to the service. A 2xx answer's body is decoded into out (when not nil).
func (b *Backend) call(ctx context.Context, method, path string, in, out any) error {
	w := b.watched(ctx)
	defer w.end()
	var sent []byte
	if in != nil {
		var err error
		if sent, err = json.Marshal(in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(w.ctx, method, b.base.String()+"/v0/"+path, nil)
	if err != nil {
		return err
	}
	if in != nil {
		req.ContentLength = int64(len(sent))
		req.GetBody = func() (io.ReadCloser, error) { return w.sending(bytes.NewReader(sent), int64(len(sent))), nil }
		req.Body, _ = req.GetBody()
	}
	req.Header.Set(protocolHeader, "0")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "jk/"+b.cfg.Version)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.cfg.Authorization != "" {
		req.Header.Set("Authorization", b.cfg.Authorization)
	}
	resp, err := b.cfg.Client.Do(req)
	if err != nil {
		return webreq.Cause(w.why(err))
	}
	defer resp.Body.Close()
	w.moved(0)
	data, err := io.ReadAll(io.LimitReader(&receiving{w, resp.Body}, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		p := &problem{Status: resp.StatusCode}
		_ = json.Unmarshal(data, p)
		if p.Code == "" {
			p.Code = http.StatusText(resp.StatusCode)
		}
		return p
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// ask is call for a question a build waits on: it ends at the lookup bound.
func (b *Backend) ask(ctx context.Context, method, path string, in, out any) error {
	bounded, cancel := context.WithTimeout(ctx, b.cfg.Lookup)
	defer cancel()
	err := b.call(bounded, method, path, in, out)
	if err != nil && ctx.Err() == nil && bounded.Err() != nil {
		return fmt.Errorf("no answer to %s within %s", path, b.cfg.Lookup)
	}
	return err
}

// capabilitiesOf asks the service what it allows, at most every ten minutes.
func (b *Backend) capabilitiesOf(ctx context.Context) (*capabilities, error) {
	b.mu.Lock()
	if b.caps != nil && time.Since(b.capsAt) < 10*time.Minute {
		c := b.caps
		b.mu.Unlock()
		return c, nil
	}
	b.mu.Unlock()
	var c capabilities
	if err := b.ask(ctx, http.MethodGet, "capabilities", nil, &c); err != nil {
		return nil, err
	}
	ok := len(c.Versions) == 0
	for _, v := range c.Versions {
		ok = ok || v == 0
	}
	if !ok {
		return nil, fmt.Errorf("remote cache %s speaks protocol %v, not 0", b.Name(), c.Versions)
	}
	if c.Status == "disabled" {
		return nil, fmt.Errorf("remote cache %s is disabled", b.Name())
	}
	if c.Limits.BatchEntries <= 0 {
		c.Limits.BatchEntries = defaultBatchEntries
	}
	if c.Limits.BatchBytes <= 0 {
		c.Limits.BatchBytes = defaultBatchBytes
	}
	if c.Limits.DirectMin <= 0 {
		c.Limits.DirectMin = defaultDirectMin
	}
	b.mu.Lock()
	b.caps, b.capsAt = &c, time.Now()
	b.mu.Unlock()
	return &c, nil
}

// KeySeed asks for the seed the service issues this client (action.KeySeeder): none when it
// answers 404, action.ErrSeedRefused when it refuses the client. The seed is never logged; an answer that is not one is an error that names no byte
// of it.
func (b *Backend) KeySeed(ctx context.Context) (string, []byte, error) {
	var ans struct {
		Version int    `json:"version"`
		ID      string `json:"seed_id"`
		Seed    string `json:"seed"`
	}
	if err := b.call(ctx, http.MethodGet, "key-seed", nil, &ans); err != nil {
		var p *problem
		if errors.As(err, &p) && p.Status == http.StatusNotFound {
			return "", nil, nil
		}
		if p != nil && (p.Status == http.StatusUnauthorized || p.Status == http.StatusForbidden) {
			return "", nil, fmt.Errorf("%w: %v", action.ErrSeedRefused, err)
		}
		return "", nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(ans.Seed)
	if ans.Version != 1 || err != nil || len(seed) < 32 || len(ans.ID) > 64 {
		return "", nil, errors.New("remote cache: the key seed is not version 1 with at least 32 bytes of base64")
	}
	return ans.ID, seed, nil
}

var _ action.KeySeeder = (*Backend)(nil)

// Records looks the keys up, a batch per call.
func (b *Backend) Records(ctx context.Context, l action.Lookup) (map[action.Key][]byte, error) {
	if b.down() {
		return nil, errDown
	}
	caps, err := b.capabilitiesOf(ctx)
	if err != nil {
		return nil, b.readErr(ctx, err)
	}
	out := map[action.Key][]byte{}
	for start := 0; start < len(l.Keys); start += caps.Limits.BatchEntries {
		keys := l.Keys[start:min(len(l.Keys), start+caps.Limits.BatchEntries)]
		body := map[string]any{"keys": hexKeys(keys), "platform": l.Platform, "follow": 0}
		var accept []map[string]any
		for _, k := range keys {
			if a, ok := l.Accept[k]; ok {
				for _, t := range a.Toolchains {
					e := map[string]any{"keys": []string{k.String()}, "toolchain": t.String()}
					if a.Match != "" {
						e["match"] = a.Match
					}
					accept = append(accept, e)
				}
			}
		}
		if len(accept) > 0 {
			body["accept"] = accept
		}
		var ans struct {
			Found []struct {
				Key    string `json:"key"`
				Record string `json:"record"`
			} `json:"found"`
		}
		t0 := time.Now()
		if err := b.ask(ctx, http.MethodPost, "records/lookup", body, &ans); err != nil {
			return nil, b.readErr(ctx, err)
		}
		b.waited(time.Since(t0))
		for _, f := range ans.Found {
			k, err := action.ParseKey(f.Key)
			if err == nil && f.Record != "" {
				out[k] = []byte(f.Record)
			}
		}
	}
	return out, nil
}

func hexKeys(ks []action.Key) []string {
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = k.String()
	}
	return out
}

func refs(blobs map[cas.Digest]int64) []hashRef {
	out := make([]hashRef, 0, len(blobs))
	for d, n := range blobs {
		out = append(out, hashRef{Hash: d.String(), Size: n})
	}
	return out
}

// Missing asks which blobs the service lacks.
func (b *Backend) Missing(ctx context.Context, blobs map[cas.Digest]int64) ([]cas.Digest, error) {
	caps, err := b.capabilitiesOf(ctx)
	if err != nil {
		return nil, err
	}
	all := refs(blobs)
	var out []cas.Digest
	for start := 0; start < len(all); start += caps.Limits.BatchEntries {
		var ans struct {
			Missing []hashRef `json:"missing"`
		}
		if err := b.call(ctx, http.MethodPost, "blobs/missing", map[string]any{"digests": all[start:min(len(all), start+caps.Limits.BatchEntries)]}, &ans); err != nil {
			return nil, err
		}
		for _, m := range ans.Missing {
			if d, err := cas.ParseDigest(m.Hash); err == nil {
				out = append(out, d)
			}
		}
	}
	return out, nil
}

// Fetch reads blobs: the small ones inline in batches, the large ones from signed URLs.
func (b *Backend) Fetch(ctx context.Context, blobs map[cas.Digest]int64, sink action.BlobSink) error {
	if b.down() {
		return errDown
	}
	caps, err := b.capabilitiesOf(ctx)
	if err != nil {
		return b.readErr(ctx, err)
	}
	var small, large []hashRef
	for _, r := range refs(blobs) {
		if r.Size < caps.Limits.DirectMin {
			small = append(small, r)
		} else {
			large = append(large, r)
		}
	}
	for _, batch := range batches(small, caps) {
		var ans struct {
			Blobs []struct {
				Hash string `json:"hash"`
				Data string `json:"data"`
			} `json:"blobs"`
		}
		if err := b.call(ctx, http.MethodPost, "blobs/batch-read", map[string]any{"digests": batch}, &ans); err != nil {
			return b.readErr(ctx, err)
		}
		want := map[string]bool{}
		for _, r := range batch {
			want[r.Hash] = true
		}
		for _, x := range ans.Blobs {
			if !want[x.Hash] {
				continue
			}
			d, err := cas.ParseDigest(x.Hash)
			if err != nil {
				continue
			}
			data, err := base64.StdEncoding.DecodeString(x.Data)
			if err != nil {
				return fmt.Errorf("remote cache: blob %s is not base64", x.Hash)
			}
			if err := sink(d, bytes.NewReader(data)); err != nil {
				return err
			}
			delete(want, x.Hash)
		}
		for h := range want {
			return fmt.Errorf("remote cache: blob %s: %w", h, cas.ErrNotFound)
		}
	}
	for start := 0; start < len(large); start += caps.Limits.BatchEntries {
		chunk := large[start:min(len(large), start+caps.Limits.BatchEntries)]
		var ans struct {
			Requests []signed `json:"requests"`
		}
		if err := b.call(ctx, http.MethodPost, "blobs/download-urls", map[string]any{"blobs": chunk}, &ans); err != nil {
			return b.readErr(ctx, err)
		}
		want := map[string]bool{}
		for _, r := range chunk {
			want[r.Hash] = true
		}
		for _, s := range ans.Requests {
			if !want[s.Hash] {
				continue
			}
			d, err := cas.ParseDigest(s.Hash)
			if err != nil {
				continue
			}
			if err := b.direct(ctx, http.MethodGet, s, nil, 0, func(r io.Reader) error { return sink(d, r) }); err != nil {
				if errors.As(err, new(*stallError)) {
					return b.readErr(ctx, err)
				}
				return err
			}
			delete(want, s.Hash)
		}
		for h := range want {
			return fmt.Errorf("remote cache: blob %s: %w", h, cas.ErrNotFound)
		}
	}
	return nil
}

// batches cuts refs to the service's entry and byte limits.
func batches(rs []hashRef, caps *capabilities) [][]hashRef {
	var out [][]hashRef
	var cur []hashRef
	var bytes int64
	for _, r := range rs {
		if len(cur) > 0 && (len(cur) >= caps.Limits.BatchEntries || bytes+r.Size > caps.Limits.BatchBytes) {
			out = append(out, cur)
			cur, bytes = nil, 0
		}
		cur = append(cur, r)
		bytes += r.Size
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// direct sends a signed request: no credential, the headers it was signed with, and body's size
// when it has one (an object store takes no upload of unknown length). A signed URL is as good as
// a login, so it is used over https alone (http to this machine), and its query is in no message.
func (b *Backend) direct(ctx context.Context, method string, s signed, body io.ReadSeeker, size int64, read func(io.Reader) error) error {
	u, err := url.Parse(s.URL)
	if err != nil || (u.Scheme != "https" && (u.Scheme != "http" || !webreq.Loopback(u.Hostname()))) || u.Host == "" {
		return fmt.Errorf("remote cache: the service handed out an address jk does not use (https only): %s", webreq.Redact(s.URL))
	}
	w := b.watched(ctx)
	defer w.end()
	if s.Method != "" {
		method = s.Method
	}
	req, err := http.NewRequestWithContext(w.ctx, method, s.URL, nil)
	if err != nil {
		return webreq.Cause(err)
	}
	if body != nil && size > 0 {
		req.ContentLength, req.Body = size, w.sending(body, size)
	}
	for k, v := range s.Headers {
		switch strings.ToLower(k) {
		case "host", "content-length", "connection", "authorization":
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := b.cfg.Client.Do(req)
	if err != nil {
		return fmt.Errorf("remote cache: blob %s: %w", s.Hash, webreq.Cause(w.why(err)))
	}
	defer resp.Body.Close()
	w.moved(0)
	if resp.StatusCode/100 != 2 {
		if resp.StatusCode == 429 || resp.StatusCode/100 == 5 {
			return fmt.Errorf("remote cache: the store answered %d: %w", resp.StatusCode, action.ErrUnavailable)
		}
		return fmt.Errorf("remote cache: the store answered %d for blob %s", resp.StatusCode, s.Hash)
	}
	if read != nil {
		return read(&receiving{w, resp.Body})
	}
	return nil
}

// PutBlobs uploads files: small ones inline in batches, large ones to signed URLs, committed.
func (b *Backend) PutBlobs(ctx context.Context, blobs map[cas.Digest]string) error {
	if !b.Writable() {
		return action.ErrWritesRefused
	}
	caps, err := b.capabilitiesOf(ctx)
	if err != nil {
		return b.writeErr(err)
	}
	if !caps.Scope.Write {
		return b.noWriteScope()
	}
	sizes := map[cas.Digest]int64{}
	for d, p := range blobs {
		fi, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("remote cache: blob %s: %w", d, err)
		}
		sizes[d] = fi.Size()
	}
	var small, large []hashRef
	for _, r := range refs(sizes) {
		if r.Size < caps.Limits.DirectMin {
			small = append(small, r)
		} else {
			large = append(large, r)
		}
	}
	for _, batch := range batches(small, caps) {
		type entry struct {
			Hash string `json:"hash"`
			Size int64  `json:"size"`
			Data string `json:"data"`
		}
		var entries []entry
		for _, r := range batch {
			d, _ := cas.ParseDigest(r.Hash)
			data, err := os.ReadFile(blobs[d])
			if err != nil {
				return err
			}
			entries = append(entries, entry{r.Hash, r.Size, base64.StdEncoding.EncodeToString(data)})
		}
		if err := b.call(ctx, http.MethodPost, "blobs/batch-upload", map[string]any{"blobs": entries}, nil); err != nil {
			return b.writeErr(err)
		}
	}
	for start := 0; start < len(large); start += caps.Limits.BatchEntries {
		chunk := large[start:min(len(large), start+caps.Limits.BatchEntries)]
		var ans struct {
			Requests []signed `json:"requests"`
		}
		if err := b.call(ctx, http.MethodPost, "blobs/upload-urls", map[string]any{"blobs": chunk}, &ans); err != nil {
			return b.writeErr(err)
		}
		for _, s := range ans.Requests {
			d, err := cas.ParseDigest(s.Hash)
			if err != nil || blobs[d] == "" {
				continue
			}
			f, err := os.Open(blobs[d])
			if err != nil {
				return err
			}
			err = b.direct(ctx, http.MethodPut, s, f, sizes[d], nil)
			f.Close()
			if err != nil {
				return err
			}
		}
		var committed struct {
			Absent []hashRef `json:"absent"`
		}
		if err := b.call(ctx, http.MethodPost, "blobs/commit", map[string]any{"blobs": chunk}, &committed); err != nil {
			return b.writeErr(err)
		}
		if len(committed.Absent) > 0 {
			return fmt.Errorf("remote cache: the service did not find %d uploaded blobs, first %s", len(committed.Absent), committed.Absent[0].Hash)
		}
	}
	return nil
}

// PutRecord stores a record's shared text under key.
func (b *Backend) PutRecord(ctx context.Context, key action.Key, text []byte) error {
	if !b.Writable() {
		return action.ErrWritesRefused
	}
	if caps, err := b.capabilitiesOf(ctx); err != nil {
		return b.writeErr(err)
	} else if !caps.Scope.Write {
		return b.noWriteScope()
	}
	err := b.call(ctx, http.MethodPut, "records/"+key.String(), map[string]any{"record": string(text)}, nil)
	var p *problem
	if errors.As(err, &p) {
		switch p.Code {
		case "conflict":
			return nil // the first record stays
		case "blobs_missing":
			e := &action.BlobsMissingError{}
			for _, m := range p.Missing {
				if d, err := cas.ParseDigest(m.Hash); err == nil {
					e.Missing = append(e.Missing, d)
				}
			}
			return e
		}
	}
	return b.writeErr(err)
}

// noWriteScope stops uploads for good when the service gives this client no write scope, said
// once, at the first upload tried: a machine that never uploads says nothing of it.
func (b *Backend) noWriteScope() error {
	if !b.writesOff.Swap(true) {
		b.cfg.Log("remote cache " + b.Name() + " takes no writes from this client: no more uploads")
	}
	return action.ErrWritesRefused
}

// writeErr classifies a write's failure: refusals stop writes for good, overload is worth a
// retry, the rest skip the one item.
func (b *Backend) writeErr(err error) error {
	if err == nil {
		return nil
	}
	var p *problem
	if !errors.As(err, &p) {
		return fmt.Errorf("%w: %v", action.ErrUnavailable, err)
	}
	switch {
	case p.Code == "forbidden" || p.Code == "read_only" || p.Code == "unauthenticated" || p.Code == "unsupported_protocol" ||
		p.Status == http.StatusUnauthorized || p.Status == http.StatusForbidden:
		if !b.writesOff.Swap(true) {
			b.cfg.Log("remote cache " + b.Name() + " refused a write (" + p.Code + "): no more uploads")
		}
		return fmt.Errorf("%w: %v", action.ErrWritesRefused, err)
	case p.Code == "unavailable" || p.Code == "rate_limited" || p.Status == 429 || p.Status/100 == 5:
		return fmt.Errorf("%w: %v", action.ErrUnavailable, err)
	}
	return fmt.Errorf("%w: %v", action.ErrSkipped, err)
}
