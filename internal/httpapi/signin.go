package httpapi

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// signInTTL is how long a sign-in code can be used: a browser that has to start first, or a person
// who copies the address, and no longer.
const signInTTL = 2 * time.Minute

// maxSignInCodes is how many unused codes are held; the oldest goes first.
const maxSignInCodes = 32

// signInCodes are the codes that each sign one page in, once. `jk web` puts one in the address it
// prints and gives a browser, where a process list, a terminal's scrollback or an agent's transcript
// keeps it: by then it is spent or too old, which the bearer token never is. A code is as long as
// the token, so guessing at the open route finds none.
type signInCodes struct {
	mu   sync.Mutex
	held []signInCode // oldest first
	now  func() time.Time
}

type signInCode struct {
	code  string
	until time.Time
}

func (c *signInCodes) mint() (string, error) {
	code, err := NewToken()
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = append(c.held, signInCode{code, c.now().Add(signInTTL)})
	if len(c.held) > maxSignInCodes {
		c.held = c.held[len(c.held)-maxSignInCodes:]
	}
	return code, nil
}

// spend reports whether code signs a page in; it does so once.
func (c *signInCodes) spend(code string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, h := range c.held {
		if equalSecret(h.code, code) {
			c.held = append(c.held[:i:i], c.held[i+1:]...)
			return c.now().Before(h.until)
		}
	}
	return false
}

// newSignInCode answers POST /api/signin/codes: a code, to whoever has the token.
func (s *Server) newSignInCode(w http.ResponseWriter, r *http.Request) {
	code, err := s.codes.mint()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot mint a sign-in code", CodeInternal, nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"code": code})
}

// signIn answers POST /api/signin, open to a page that has no token yet: the token for a code.
func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	body, ok := s.readObject(w, r)
	if !ok {
		return
	}
	var code string
	_ = json.Unmarshal(body["code"], &code)
	if !s.codes.spend(code) {
		writeError(w, http.StatusUnauthorized, "this sign-in address was used already or is too old: run jk web again", CodeAuth, nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"token": string(s.token)})
}
