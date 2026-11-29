package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
)

// JSON-RPC and MCP error codes this server answers with.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
	// CodeRequestFailed is a request the transport or the server refuses as it
	// stands: a pinned client with no session, a full session table.
	CodeRequestFailed = -32000
	// CodeUnknownSession answers a request on an Mcp-Session-Id this server
	// does not know: the client sends initialize again.
	CodeUnknownSession = -32001
	// CodeURLElicitationRequired is a call that needs the user to open a link
	// before it can go on (MCP 2025-11-25); error.data carries the elicitations.
	CodeURLElicitationRequired = -32042
)

// Error is a JSON-RPC error. A tool that returns one with [CodeInvalidParams]
// gets a result flagged isError that the model reads and corrects, not a
// protocol error; any other code is answered as a protocol error.
type Error struct {
	Code    int
	Message string
	Data    any
}

func (e *Error) Error() string { return e.Message }

// Errorf is an [Error] with a formatted message.
func Errorf(code int, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// InvalidParams is an argument a tool refuses: the model reads the message
// and corrects the call.
func InvalidParams(format string, args ...any) *Error {
	return Errorf(CodeInvalidParams, format, args...)
}

// message is one JSON-RPC message as read: a request, a notification or a
// response. ID is the id's raw bytes, echoed exactly (a number above 2^53
// stays whole); nil when the member is absent, "null" when it is null.
type message struct {
	ID     json.RawMessage
	Method string
	// HasMethod is false when the method member is absent or not a string.
	HasMethod bool
	Params    map[string]any
	Result    json.RawMessage
	Error     json.RawMessage
}

// isResponse: no method, a non-null id, and a result or an error.
func (m *message) isResponse() bool {
	return !m.HasMethod && m.ID != nil && !bytes.Equal(m.ID, []byte("null")) && (m.Result != nil || m.Error != nil)
}

// isNotification: no id member at all.
func (m *message) isNotification() bool { return m.ID == nil }

// parseMessage reads one JSON object as a message.
func parseMessage(raw json.RawMessage) (*message, error) {
	var wire struct {
		ID     json.RawMessage `json:"id"`
		Method json.RawMessage `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, err
	}
	m := &message{ID: wire.ID, Result: wire.Result, Error: wire.Error}
	if len(wire.Method) > 0 {
		var s string
		if json.Unmarshal(wire.Method, &s) == nil && s != "" {
			m.Method, m.HasMethod = s, true
		}
	}
	m.Params = decodeObject(wire.Params)
	return m, nil
}

// decodeObject is raw as a map with numbers kept as json.Number; anything
// but an object is an empty map.
func decodeObject(raw json.RawMessage) map[string]any {
	if len(raw) == 0 || raw[0] != '{' {
		return map[string]any{}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if dec.Decode(&out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}

// classify is what a body holds: one object, an array, or neither.
func classify(body []byte) (single json.RawMessage, batch []json.RawMessage, err *Error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, nil, Errorf(CodeParseError, "parse error: empty body")
	}
	if !json.Valid(body) {
		var v any
		e := json.Unmarshal(body, &v)
		return nil, nil, Errorf(CodeParseError, "parse error: %v", e)
	}
	switch body[0] {
	case '{':
		return body, nil, nil
	case '[':
		var items []json.RawMessage
		if e := json.Unmarshal(body, &items); e != nil {
			return nil, nil, Errorf(CodeParseError, "parse error: %v", e)
		}
		if items == nil {
			items = []json.RawMessage{}
		}
		return nil, items, nil
	}
	return nil, nil, Errorf(CodeInvalidRequest, "invalid request: expected object or array")
}

var nullID = json.RawMessage("null")

// resultBytes is a response carrying result.
func resultBytes(id json.RawMessage, result any) []byte {
	if id == nil {
		id = nullID
	}
	r, err := Marshal(result)
	if err != nil {
		return errorBytes(id, &Error{Code: CodeInternal, Message: "internal error: " + err.Error()})
	}
	return MustMarshal(Obj("jsonrpc", "2.0", "id", id, "result", json.RawMessage(r)))
}

// errorBytes is a response carrying e.
func errorBytes(id json.RawMessage, e *Error) []byte {
	if id == nil {
		id = nullID
	}
	errObj := Obj("code", e.Code, "message", e.Message)
	if e.Data != nil {
		errObj = errObj.With("data", e.Data)
	}
	return MustMarshal(Obj("jsonrpc", "2.0", "id", id, "error", errObj))
}

// notificationBytes is a notification of method with params.
func notificationBytes(method string, params any) []byte {
	o := Obj("jsonrpc", "2.0", "method", method)
	if params != nil {
		o = o.With("params", params)
	}
	return MustMarshal(o)
}

// requestBytes is a request the server sends the client.
func requestBytes(id string, method string, params any) []byte {
	return MustMarshal(Obj("jsonrpc", "2.0", "id", id, "method", method, "params", params))
}

// idKey is a request id as a map key: 5 and 5.0 are one id, and a string is
// never a number.
func idKey(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return "s:" + s
		}
	}
	if f, err := strconv.ParseFloat(string(raw), 64); err == nil && f == float64(int64(f)) {
		return "n:" + strconv.FormatInt(int64(f), 10)
	}
	return "n:" + string(raw)
}

// tokenKey is a progress token (a string or a number) as a map key.
func tokenKey(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return "s:" + t
	case json.Number:
		return idKey(json.RawMessage(t))
	case float64:
		return idKey(json.RawMessage(strconv.FormatFloat(t, 'g', -1, 64)))
	}
	return fmt.Sprint(v)
}
