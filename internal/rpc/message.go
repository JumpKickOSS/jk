package rpc

import (
	"bytes"
	"encoding/json"
)

// Version is the "jsonrpc" member every message carries.
const Version = "2.0"

// CancelMethod is the notification a Conn sends when a call's context ends before its response.
const CancelMethod = "$/cancel"

// CancelParams are the params of CancelMethod.
type CancelParams struct {
	ID json.RawMessage `json:"id"`
}

// wireMsg is any JSON-RPC message, decoded. ID is empty when absent (a notification) and "null"
// when present as null (an error response to an unreadable request).
type wireMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

type msgKind int

const (
	kindInvalid msgKind = iota
	kindRequest
	kindNotification
	kindResponse
)

func (m *wireMsg) kind() msgKind {
	if m.JSONRPC != Version {
		return kindInvalid
	}
	hasID := len(m.ID) > 0
	switch {
	case m.Method != "" && m.Result == nil && m.Error == nil:
		if hasID {
			if !validID(m.ID) {
				return kindInvalid
			}
			return kindRequest
		}
		return kindNotification
	case m.Method == "" && hasID && (m.Result != nil) != (m.Error != nil):
		return kindResponse
	}
	return kindInvalid
}

// validID: a request id is a string or a number (JSON-RPC 2.0 discourages null and fractions;
// null is refused here so it can mean "unknown" on error responses).
func validID(id json.RawMessage) bool {
	if len(id) == 0 {
		return false
	}
	switch id[0] {
	case '"':
		return true
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return true
	}
	return false
}

// idKey is the map key of an id: its compact JSON text.
func idKey(id json.RawMessage) string {
	if bytes.IndexAny(id, " \t\r\n") < 0 {
		return string(id)
	}
	var b bytes.Buffer
	if err := json.Compact(&b, id); err != nil {
		return string(id)
	}
	return b.String()
}

type outRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type outNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type outResult struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type outError struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   *Error          `json:"error"`
}

var nullID = json.RawMessage("null")
