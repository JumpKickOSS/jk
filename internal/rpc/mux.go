package rpc

import (
	"context"
	"sync"
)

// Mux routes requests and notifications by method. Requests for an unregistered method are
// answered CodeMethodNotFound; notifications for one are dropped, as JSON-RPC requires.
type Mux struct {
	mu       sync.RWMutex
	handlers map[string]Handler
	fallback Handler
}

// NewMux returns an empty Mux.
func NewMux() *Mux { return &Mux{handlers: map[string]Handler{}} }

// Register registers h for method, replacing any earlier one.
func (m *Mux) Register(method string, h Handler) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.handlers[method] = h
}

// RegisterFunc registers f for method.
func (m *Mux) RegisterFunc(method string, f func(ctx context.Context, req *Request) (any, error)) {
	m.Register(method, HandlerFunc(f))
}

// Fallback serves every method with no handler of its own.
func (m *Mux) Fallback(h Handler) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fallback = h
}

// Handle implements Handler.
func (m *Mux) Handle(ctx context.Context, req *Request) (any, error) {
	m.mu.RLock()
	h, ok := m.handlers[req.Method]
	if !ok {
		h = m.fallback
	}
	m.mu.RUnlock()
	if h == nil {
		if req.IsNotification() {
			return nil, nil
		}
		return nil, Errorf(CodeMethodNotFound, "method not found: %s", req.Method)
	}
	return h.Handle(ctx, req)
}

// Typed adapts a function over decoded params to a Handler: the params are unmarshalled into P
// (a failure answers CodeInvalidParams) and the result R is the response.
func Typed[P, R any](f func(ctx context.Context, params P) (R, error)) Handler {
	return HandlerFunc(func(ctx context.Context, req *Request) (any, error) {
		var p P
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return f(ctx, p)
	})
}

// Notification adapts a function over decoded params to a notification Handler. Params that do
// not decode are dropped (a notification has nowhere to send an error).
func Notification[P any](f func(ctx context.Context, params P)) Handler {
	return HandlerFunc(func(ctx context.Context, req *Request) (any, error) {
		var p P
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		f(ctx, p)
		return nil, nil
	})
}

// CallResult calls method and decodes the result as R.
func CallResult[R any](ctx context.Context, c *Conn, method string, params any) (R, error) {
	var r R
	err := c.Call(ctx, method, params, &r)
	return r, err
}
