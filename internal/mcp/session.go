package mcp

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Session is one MCP client connection: the Mcp-Session-Id minted at
// initialize, the short tag shown for it, the client's name, the revision it
// negotiated, the elicitation modes it declared, and the project dir it is
// bound to. Label ("claude-code 3f9a") is what a run records as its session,
// so a supervisor can tell two agents on one project apart.
//
// The bind is per session: two agents on one daemon never clobber each
// other's default dir. It is set by the bind tool, or by the first call that
// carries dir while the session is unbound. A pinned session was opened for
// one project (stdio `jk mcp`, or the Jk-Project header): its tools take no
// dir.
type Session struct {
	id       string
	tag      string
	client   string
	project  string
	revision Revision
	modes    ElicitModes
	created  time.Time
	// envDigest is the identity of the environment the session was opened with ("" for none,
	// env.go); fixed for its life.
	envDigest string

	mu       sync.Mutex
	env      map[string]string // its values; nil for none, or while envLost
	envLost  bool              // reloaded from the session log: the values are not known yet
	dir      string
	root     string // the workspace: the pin, else the first bind
	lastSeen time.Time
	calls    int
	told     bool // the workspace was announced (Options.OnWorkspace)
	closed   bool
	reqSeq   int64
	pending  map[string]chan json.RawMessage // requests sent to the client, by id
	onChange func()

	// marks is what the session's answers handed out, by key (Mark): a tool's own memory of
	// what this client holds.
	marks map[string]bool

	// scope holds the session's calls in flight, for cancellation.
	scope *scope
}

// Mark records that an answer of this session handed out keys (a file's sha, say), so a later
// answer can give only what the client holds.
func (s *Session) Mark(keys ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.marks == nil {
		s.marks = map[string]bool{}
	}
	for _, k := range keys {
		s.marks[k] = true
	}
}

// Marked reports whether an answer of this session handed out key (Mark).
func (s *Session) Marked(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.marks[key]
}

// ID is the Mcp-Session-Id.
func (s *Session) ID() string { return s.id }

// Tag is the short name Label shows: the first hex digits of the id.
func (s *Session) Tag() string { return s.tag }

// Client is the clientInfo.name initialize declared, or "".
func (s *Session) Client() string { return s.client }

// Revision is the revision initialize negotiated.
func (s *Session) Revision() Revision { return s.revision }

// Modes is the elicitation modes the client declared.
func (s *Session) Modes() ElicitModes { return s.modes }

// Pinned reports whether the session was opened for one project.
func (s *Session) Pinned() bool { return s.project != "" }

// Project is the project the session was opened for, or "" when it is not pinned.
func (s *Session) Project() string { return s.project }

// Label is "<client> <tag>", or the bare tag when the client named itself
// nothing.
func (s *Session) Label() string {
	if s.client == "" {
		return s.tag
	}
	return s.client + " " + s.tag
}

// Dir is the bound project dir, or "".
func (s *Session) Dir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dir
}

// Root is the session's workspace: the project it was pinned to, else the first dir it bound,
// else "". Unbinding keeps it.
func (s *Session) Root() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.root
}

// Bind binds the session to dir ("" unbinds). The first dir bound is the session's workspace.
func (s *Session) Bind(dir string) {
	s.mu.Lock()
	changed := s.dir != dir
	s.dir = dir
	if s.root == "" {
		s.root = dir
	}
	f := s.onChange
	s.mu.Unlock()
	if changed && f != nil {
		f()
	}
}

func (s *Session) seen(now time.Time) {
	s.mu.Lock()
	if now.After(s.lastSeen) {
		s.lastSeen = now
	}
	s.mu.Unlock()
}

// announce reports whether the session's workspace is yet to be announced, and marks it told.
func (s *Session) announce() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.told {
		return false
	}
	s.told = true
	return true
}

func (s *Session) callStarted() {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
}

func (s *Session) callEnded() {
	s.mu.Lock()
	s.calls--
	s.mu.Unlock()
}

// idle: nothing being served and quiet for quiet.
func (s *Session) idle(now time.Time, quiet time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls == 0 && now.Sub(s.lastSeen) >= quiet
}

// expect is a fresh id for a request the server sends this client, and the
// channel its response will arrive on.
func (s *Session) expect() (string, chan json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", nil, errors.New("the session ended")
	}
	s.reqSeq++
	id := fmt.Sprintf("jk-%s-%d", s.id, s.reqSeq)
	ch := make(chan json.RawMessage, 1)
	if s.pending == nil {
		s.pending = map[string]chan json.RawMessage{}
	}
	s.pending[id] = ch
	return id, ch, nil
}

// forget stops waiting for id; a response that arrives later is dropped.
func (s *Session) forget(id string) {
	s.mu.Lock()
	delete(s.pending, id)
	s.mu.Unlock()
}

// answer completes the request a client response answers; false when it
// answers nothing pending.
func (s *Session) answer(m *message, raw json.RawMessage) bool {
	var id string
	if json.Unmarshal(m.ID, &id) != nil {
		id = string(m.ID)
	}
	s.mu.Lock()
	ch, ok := s.pending[id]
	delete(s.pending, id)
	s.mu.Unlock()
	if ok {
		ch <- raw
	}
	return ok
}

// close fails every request still waiting on the client and cancels the
// session's calls in flight.
func (s *Session) close() {
	s.failPending()
	s.scope.cancelAll()
}

// failPending fails every request still waiting on the client, now and
// from now on: no answer can reach a session that is gone.
func (s *Session) failPending() {
	s.mu.Lock()
	s.closed = true
	pending := s.pending
	s.pending = nil
	s.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

// StoredSession is a session as a [SessionStore] keeps it, so a session
// outlives the daemon that opened it.
type StoredSession struct {
	ID       string      `json:"id"`
	Tag      string      `json:"tag"`
	Client   string      `json:"client,omitempty"`
	Project  string      `json:"project,omitempty"`
	Dir      string      `json:"dir,omitempty"`
	Root     string      `json:"root,omitempty"`
	Revision Revision    `json:"revision"`
	Modes    ElicitModes `json:"elicitation"`
	Created  int64       `json:"createdAt"`
	LastSeen int64       `json:"lastSeenAt"`
	// EnvDigest is the identity of the session's environment (env.go): never its values.
	EnvDigest string `json:"envDigest,omitempty"`
	// Version is the server version that stored it. A session another version
	// stored is not answered: its client listed that version's tools, so the
	// 404 sends it to initialize again.
	Version string `json:"version"`
}

func (s *Session) stored(version string) StoredSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StoredSession{ID: s.id, Tag: s.tag, Client: s.client, Project: s.project, Dir: s.dir, Root: s.root,
		Revision: s.revision, Modes: s.modes, Created: s.created.UnixMilli(), LastSeen: s.lastSeen.UnixMilli(),
		EnvDigest: s.envDigest, Version: version}
}

func sessionOf(st StoredSession) *Session {
	rev, ok := ParseRevision(string(st.Revision))
	if !ok {
		rev = HTTPDefault
	}
	tag := st.Tag
	if tag == "" {
		tag = st.ID
	}
	root := st.Root
	if root == "" {
		root = st.Project
	}
	if root == "" {
		root = st.Dir
	}
	return &Session{id: st.ID, tag: tag, client: st.Client, project: st.Project, dir: st.Dir, root: root, revision: rev,
		modes: st.Modes, created: time.UnixMilli(st.Created), lastSeen: time.UnixMilli(st.LastSeen), scope: newScope(),
		envDigest: st.EnvDigest, envLost: st.EnvDigest != ""}
}

// SessionStore keeps sessions beyond the server's table (the daemon's session
// log). Optional: without one a session that makes room for another is ended,
// not set aside, and its client's next request is answered 404, which sends it
// to initialize again (the `jk mcp` relay does so by itself).
type SessionStore interface {
	// Save keeps the session as it now stands.
	Save(StoredSession)
	// Load is the stored session id.
	Load(id string) (StoredSession, bool)
	// Delete forgets it: the client ended it, or it expired.
	Delete(id string)
	// Holds reports whether id is stored, so a new session must not take it.
	Holds(id string) bool
}

// SessionCounts is how close the session table is to its bound.
type SessionCounts struct {
	Max    int `json:"max"`
	Loaded int `json:"loaded"`
	Active int `json:"active"`
}

// errFull refuses a new session: every loaded session is active.
type errFull struct {
	max        int
	retryAfter time.Duration
}

func (e *errFull) Error() string {
	return fmt.Sprintf("jkd is at its MCP session limit: each of its %d sessions has a call running or was used in the last %d s; close an agent, or try again in a moment", e.max, int(quietFor/time.Second))
}

const (
	idHexDigits  = 32
	tagHexDigits = 4
	// quietFor is how long a session with nothing being served must be quiet
	// before it may be unloaded.
	quietFor = 30 * time.Second
)

// sessions is the loaded sessions, keyed by id: the one owner of each, from
// open to its DELETE, its expiry or its making room for another.
//
// Lock order: sessions.mu, then a Session's mu (or its scope's); never the
// other way round.
type sessions struct {
	mu      sync.Mutex
	live    map[string]*Session
	order   []string // least recently used first
	max     int
	expiry  time.Duration
	store   SessionStore
	version string
	now     func() time.Time
}

func (t *sessions) touch(id string) {
	for i, x := range t.order {
		if x == id {
			t.order = append(t.order[:i], t.order[i+1:]...)
			break
		}
	}
	t.order = append(t.order, id)
}

func (t *sessions) drop(id string) {
	delete(t.live, id)
	for i, x := range t.order {
		if x == id {
			t.order = append(t.order[:i], t.order[i+1:]...)
			break
		}
	}
}

// open mints a session for a client that sent initialize.
func (t *sessions) open(client, project string, rev Revision, modes ElicitModes, env map[string]string) (*Session, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if !t.makeRoom(now) {
		return nil, &errFull{max: t.max, retryAfter: t.retryAfter(now)}
	}
	for range 8 {
		b := make([]byte, idHexDigits/2)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		id := hex.EncodeToString(b)
		if _, taken := t.live[id]; taken || t.store != nil && t.store.Holds(id) {
			continue
		}
		s := &Session{id: id, client: strings.TrimSpace(client), project: project, dir: project, root: project, revision: rev,
			modes: modes, created: now, lastSeen: now, scope: newScope(), env: env, envDigest: envDigest(env)}
		for digits := tagHexDigits; digits <= idHexDigits; digits++ {
			s.tag = id[:digits]
			if !t.labelTaken(s.Label()) {
				break
			}
		}
		t.live[id] = s
		t.touch(id)
		t.persist(s)
		return s, nil
	}
	return nil, errors.New("could not mint an MCP session id no session holds")
}

func (t *sessions) labelTaken(label string) bool {
	for _, s := range t.live {
		if s.Label() == label {
			return true
		}
	}
	return false
}

// persist stores s now and whenever its bind changes.
func (t *sessions) persist(s *Session) {
	if t.store == nil {
		return
	}
	store, version := t.store, t.version
	s.mu.Lock()
	s.onChange = func() { store.Save(s.stored(version)) }
	s.mu.Unlock()
	store.Save(s.stored(version))
}

// find is the session behind id: a loaded one, else a stored one (loaded
// now), else nil. An expired session is ended and not found.
func (t *sessions) find(id string) *Session {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	s := t.live[id]
	if s == nil && t.store != nil {
		st, ok := t.store.Load(id)
		if !ok || st.Version != t.version {
			return nil
		}
		s = sessionOf(st)
		t.makeRoom(now) // a returning session is never refused
		t.live[id] = s
		t.persist(s)
	}
	if s == nil {
		return nil
	}
	if t.expiry > 0 && s.idle(now, t.expiry) {
		t.endLocked(id)
		return nil
	}
	s.seen(now)
	t.touch(id)
	return s
}

// close ends a session: DELETE /mcp, or its client is gone.
func (t *sessions) close(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.endLocked(strings.TrimSpace(id))
}

func (t *sessions) endLocked(id string) bool {
	s := t.live[id]
	stored := t.store != nil && t.store.Holds(id)
	if s == nil && !stored {
		return false
	}
	if s != nil {
		t.drop(id)
		s.close()
	}
	if t.store != nil {
		t.store.Delete(id)
	}
	return true
}

// makeRoom makes the table fit one more session; false when it is still full.
// Expired sessions end first: a client that went without a word never asks for
// its session again, so nothing else would find them. Then the least recently
// used quiet ones go: set aside in the store when there is one, else ended.
func (t *sessions) makeRoom(now time.Time) bool {
	if len(t.live) >= t.max && t.expiry > 0 {
		for _, id := range slices.Clone(t.order) {
			if t.live[id].idle(now, t.expiry) {
				t.endLocked(id)
			}
		}
	}
	for len(t.live) >= t.max {
		victim := ""
		for _, id := range t.order {
			if t.live[id].idle(now, quietFor) {
				victim = id
				break
			}
		}
		if victim == "" {
			return false
		}
		if t.store == nil {
			t.endLocked(victim)
			continue
		}
		s := t.live[victim]
		t.store.Save(s.stored(t.version))
		t.drop(victim)
	}
	return true
}

func (t *sessions) retryAfter(now time.Time) time.Duration {
	soonest := quietFor
	for _, s := range t.live {
		s.mu.Lock()
		if s.calls == 0 {
			soonest = min(soonest, s.lastSeen.Add(quietFor).Sub(now))
		}
		s.mu.Unlock()
	}
	return max(time.Second, soonest)
}

func (t *sessions) counts() SessionCounts {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	c := SessionCounts{Max: t.max, Loaded: len(t.live)}
	for _, s := range t.live {
		if !s.idle(now, quietFor) {
			c.Active++
		}
	}
	return c
}

func (t *sessions) closeAll() {
	t.mu.Lock()
	all := t.live
	t.live = map[string]*Session{}
	t.order = nil
	t.mu.Unlock()
	for _, s := range all {
		s.close()
	}
}
