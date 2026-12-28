package rpc

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Code is a JSON-RPC error code.
type Code int64

// The JSON-RPC 2.0 standard codes.
const (
	CodeParseError     Code = -32700 // the line is not JSON
	CodeInvalidRequest Code = -32600 // JSON, but not a JSON-RPC message
	CodeMethodNotFound Code = -32601
	CodeInvalidParams  Code = -32602
	CodeInternalError  Code = -32603
)

// CodeRequestCancelled answers a request whose handler stopped because the caller cancelled it
// ("$/cancel"). The number is LSP's.
const CodeRequestCancelled Code = -32800

// The jk range, inside JSON-RPC's implementation-defined server-error band (-32000 to -32099).
// Each replaces one of the previous wire's string error codes, named in the comment.
const (
	CodeRequestFailed  Code = -32000 // the request was understood and failed ("request-failed")
	CodeVersionSkew    Code = -32001 // client and daemon versions differ ("version-skew")
	CodeShuttingDown   Code = -32002 // draining; refused, start a successor and resend ("shutting-down")
	CodeDeadline       Code = -32003 // cancelled at a wall deadline ("deadline")
	CodeQueueWait      Code = -32004 // waited the queue bound for memory and gave up ("queue-wait")
	CodeMemoryBudget   Code = -32005 // the estimate exceeds the whole memory budget ("engine-heap")
	CodeDisk           Code = -32006 // under the free-space floor ("disk")
	CodeAlreadyRunning Code = -32007 // the same job is already running ("already-running")
	CodeAuth           Code = -32008 // authentication failed ("auth")
	CodeUnknownJob     Code = -32009 // no such job
	CodeUnsupported    Code = -32010 // the peer lacks the capability the request needs
)

// CodeName returns the stable symbolic name of a code ("parse-error", "version-skew", …), or ""
// for a code this package does not define.
func CodeName(c Code) string { return codeNames[c] }

var codeNames = map[Code]string{
	CodeParseError:       "parse-error",
	CodeInvalidRequest:   "invalid-request",
	CodeMethodNotFound:   "method-not-found",
	CodeInvalidParams:    "invalid-params",
	CodeInternalError:    "internal-error",
	CodeRequestCancelled: "request-cancelled",
	CodeRequestFailed:    "request-failed",
	CodeVersionSkew:      "version-skew",
	CodeShuttingDown:     "shutting-down",
	CodeDeadline:         "deadline",
	CodeQueueWait:        "queue-wait",
	CodeMemoryBudget:     "memory-budget",
	CodeDisk:             "disk",
	CodeAlreadyRunning:   "already-running",
	CodeAuth:             "auth",
	CodeUnknownJob:       "unknown-job",
	CodeUnsupported:      "unsupported",
}

// Codes returns every code this package defines, for schema and documentation checks.
func Codes() []Code {
	out := make([]Code, 0, len(codeNames))
	for c := range codeNames {
		out = append(out, c)
	}
	return out
}

// Error is a JSON-RPC error object. It is both what a handler returns to answer with an error and
// what Call returns when the peer answered with one.
type Error struct {
	Code    Code            `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error is the message alone where the request was understood and failed: those are the handler's own
// words for a person. Any other code is a fault between the two ends, and is named.
func (e *Error) Error() string {
	if e.Code == CodeRequestFailed && e.Message != "" {
		return e.Message
	}
	if name := CodeName(e.Code); name != "" {
		return fmt.Sprintf("rpc error %d (%s): %s", e.Code, name, e.Message)
	}
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// Errorf returns an *Error with the code and a formatted message.
func Errorf(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// WithData returns a copy of e carrying data, marshalled as JSON. A value that cannot be
// marshalled is dropped.
func (e *Error) WithData(data any) *Error {
	out := *e
	if b, err := json.Marshal(data); err == nil {
		out.Data = b
	}
	return &out
}

// IsCode reports whether err is, or wraps, an *Error with the code.
func IsCode(err error, code Code) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// ErrClosed is wrapped by every error a Conn returns once it is closed, by either side.
var ErrClosed = errors.New("rpc: connection closed")
