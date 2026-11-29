package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Elicitation is one question for the human behind a client: the params of
// an elicitation/create a tool sends with [Call.Elicit].
type Elicitation struct {
	// Message is what the host shows the human.
	Message string
	// Schema is form mode's requestedSchema: a flat object whose properties
	// are strings, numbers, booleans or enums. Never for a secret: those go
	// through a URL.
	Schema Schema
	// URL selects URL mode: the host asks the human before opening it, and the
	// interaction happens there. ElicitationID names it for a later
	// notifications/elicitation/complete.
	URL           string
	ElicitationID string
}

// IsURL reports whether the question is URL mode.
func (q Elicitation) IsURL() bool { return q.URL != "" }

// Params is the request's params under r: the mode field rides only on a
// session that negotiated 2025-11-25.
func (q Elicitation) Params(r Revision) Object {
	if q.IsURL() {
		return Obj("mode", "url", "elicitationId", q.ElicitationID, "url", q.URL, "message", q.Message)
	}
	o := Object{}
	if r.URLElicitation() {
		o = o.With("mode", "form")
	}
	return o.With("message", q.Message).With("requestedSchema", q.Schema)
}

// ElicitOutcome is how an elicitation ended.
type ElicitOutcome int

// Accepted, Declined and Cancelled are the human's three answers; the rest
// say the question never got one.
const (
	ElicitAccepted ElicitOutcome = iota + 1
	ElicitDeclined
	ElicitCancelled
	// ElicitUnsupported: nothing was sent; Reason says why.
	ElicitUnsupported
	// ElicitTimedOut: the timeout passed; the client was told to withdraw it.
	ElicitTimedOut
	// ElicitClosed: what it asked was settled elsewhere first; withdrawn.
	ElicitClosed
	// ElicitFailed: the client answered with an error or an unknown action, or
	// the way to it broke.
	ElicitFailed
)

// ElicitResult is the outcome of [Call.Elicit].
type ElicitResult struct {
	Outcome ElicitOutcome
	// Content is an accepted form's fields (empty for URL mode).
	Content map[string]any
	// Reason explains Unsupported and Failed.
	Reason string
}

// Elicit asks the human behind the call's client and waits up to timeout
// for the answer. It sends elicitation/create only when the session declared
// the mode and the call has a way back; otherwise it answers Unsupported and
// sends nothing. A wait that runs out, a closes channel that closes first, or
// a ctx that ends withdraws the question with notifications/cancelled. Pick
// timeout under the client's own tool-call timeout: the call stays
// outstanding while it waits.
func (c *Call) Elicit(ctx context.Context, q Elicitation, timeout time.Duration, closes <-chan struct{}) ElicitResult {
	s := c.session
	if s == nil {
		return ElicitResult{Outcome: ElicitUnsupported, Reason: "the call rode on no session"}
	}
	declared, mode := s.modes.Form, "form"
	if q.IsURL() {
		declared, mode = s.modes.URL, "url"
	}
	if !declared {
		return ElicitResult{Outcome: ElicitUnsupported,
			Reason: fmt.Sprintf("the client declared no %s elicitation under %s", mode, s.revision)}
	}
	if c.out == nil {
		return ElicitResult{Outcome: ElicitUnsupported, Reason: "the transport carries no request to the client"}
	}
	id, answer, err := s.expect()
	if err != nil {
		return ElicitResult{Outcome: ElicitFailed, Reason: err.Error()}
	}
	if err := c.out.send(requestBytes(id, "elicitation/create", q.Params(s.revision))); err != nil {
		s.forget(id)
		return ElicitResult{Outcome: ElicitFailed, Reason: "could not reach the client: " + err.Error()}
	}
	timer := time.NewTimer(max(time.Millisecond, timeout))
	defer timer.Stop()
	select {
	case raw, ok := <-answer:
		if !ok {
			return ElicitResult{Outcome: ElicitFailed, Reason: "the session ended"}
		}
		return elicitResultOf(raw)
	case <-closes:
		c.withdraw(id, "answered elsewhere")
		return ElicitResult{Outcome: ElicitClosed}
	case <-timer.C:
		c.withdraw(id, "timed out")
		return ElicitResult{Outcome: ElicitTimedOut}
	case <-ctx.Done():
		c.withdraw(id, "the call was cancelled")
		return ElicitResult{Outcome: ElicitFailed, Reason: "the call ended while waiting for the client"}
	}
}

// withdraw tells the client the server no longer wants an answer to id.
func (c *Call) withdraw(id, reason string) {
	c.session.forget(id)
	_ = c.out.send(notificationBytes("notifications/cancelled", Obj("requestId", id, "reason", reason)))
}

func elicitResultOf(raw json.RawMessage) ElicitResult {
	var resp struct {
		Result *struct {
			Action  string         `json:"action"`
			Content map[string]any `json:"content"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return ElicitResult{Outcome: ElicitFailed, Reason: "client answered " + err.Error()}
	}
	if resp.Error != nil {
		return ElicitResult{Outcome: ElicitFailed, Reason: fmt.Sprintf("client answered %d: %s", resp.Error.Code, resp.Error.Message)}
	}
	if resp.Result == nil {
		return ElicitResult{Outcome: ElicitFailed, Reason: "client answered no result"}
	}
	switch resp.Result.Action {
	case "accept":
		content := map[string]any{}
		for k, v := range resp.Result.Content {
			if v != nil {
				content[k] = v
			}
		}
		return ElicitResult{Outcome: ElicitAccepted, Content: content}
	case "decline":
		return ElicitResult{Outcome: ElicitDeclined}
	case "cancel":
		return ElicitResult{Outcome: ElicitCancelled}
	}
	return ElicitResult{Outcome: ElicitFailed, Reason: "client answered action " + resp.Result.Action}
}

// ElicitationComplete tells the client the URL interaction id named is over.
func (c *Call) ElicitationComplete(id string) {
	c.Notify("notifications/elicitation/complete", Obj("elicitationId", id))
}

// URLElicitationRequired is the -32042 error for a call that needs the user
// to open a link before it can go on, when the call has no way to ask.
func URLElicitationRequired(message string, q Elicitation) *Error {
	return &Error{Code: CodeURLElicitationRequired, Message: message,
		Data: Obj("elicitations", []Object{q.Params(Latest)})}
}
