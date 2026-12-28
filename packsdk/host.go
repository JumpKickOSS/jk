// Package packsdk writes a jk language pack in Go: a pack host (the pack contract) and workers
// (the worker contract), speaking protocol/README.md over the channel jkd gives it or any pipe. It does the framing
// (newline-delimited JSON-RPC 2.0), $/cancel (a handler's context ends), the contract version
// (protocol.ContractVersion in both handshakes, a peer of another version refused), the
// omit-don't-null rule (the protocol types already omit), the optional-methods list and the
// worker's in-flight count and memory reports. A pack fills in typed handlers:
//
//	func main() {
//		packsdk.RunHost(packsdk.Host{
//			Describe:   describe,   // the descriptor: depth, step kinds, workers, …
//			ReadMember: readMember, // a member's name, dependencies, toolchain requests
//			Plan:       plan,       // actions; never runs anything
//		})
//	}
//
//	func main() { packsdk.RunWorker(packsdk.Worker{Execute: execute}) }
//
// docs/writing-a-pack.md walks through a whole pack; internal/pack/packtest checks one against
// the contracts as jkd drives them. The Go pack and the test packs are written with it.
package packsdk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// Code is a JSON-RPC error code (protocol README, Errors).
type Code = rpc.Code

// The error codes a pack answers with.
const (
	CodeInvalidParams = rpc.CodeInvalidParams
	CodeRequestFailed = rpc.CodeRequestFailed
	CodeUnsupported   = rpc.CodeUnsupported
)

// Errorf is an error answered with code (a plain error is answered request-failed).
func Errorf(code Code, format string, args ...any) error { return rpc.Errorf(code, format, args...) }

// Progress reports on a long request that passed a token (pack/event); its methods do nothing
// for a request without one.
type Progress struct {
	conn  *rpc.Conn
	token string
}

func (p *Progress) send(ctx context.Context, ev protocol.PackEventParams) {
	if p == nil || p.token == "" {
		return
	}
	ev.Token = p.token
	_ = p.conn.Notify(ctx, "pack/event", ev)
}

// Label says what the request is doing now.
func (p *Progress) Label(ctx context.Context, text string) {
	p.send(ctx, protocol.PackEventParams{Type: "label", Text: text})
}

// Step says how far it is.
func (p *Progress) Step(ctx context.Context, done, total int64) {
	p.send(ctx, protocol.PackEventParams{Type: "progress", Done: &done, Total: total})
}

// Diagnostic reports a problem as it is found.
func (p *Progress) Diagnostic(ctx context.Context, d protocol.Diagnostic) {
	p.send(ctx, protocol.PackEventParams{Type: "diagnostic", Diagnostic: &d})
}

// Early says, on a deps/resolve that asked for them (ResolveParams.Early), that member's early
// resolution is kept: pkgs, fetched and verified, are what its early actions read.
func (p *Progress) Early(ctx context.Context, member string, pkgs []protocol.ResolvedPackage) {
	p.send(ctx, protocol.PackEventParams{Type: protocol.PackEventEarly, Member: member, Packages: pkgs})
}

// Host is a pack host's handlers. Describe, ReadMember and Plan are required; a nil optional
// handler is not served (jkd is answered method-not-found) and left out of the descriptor's
// methods. Handlers may run concurrently.
type Host struct {
	Describe   func(context.Context, protocol.DescribeParams) (protocol.Descriptor, error)
	ReadMember func(context.Context, protocol.MemberReadParams) (protocol.MemberReadResult, error)
	Plan       func(context.Context, *Progress, protocol.PlanParams) (protocol.PlanResult, error)

	Resolve  func(context.Context, *Progress, protocol.ResolveParams) (protocol.ResolveResult, error)
	Collect  func(context.Context, protocol.CollectParams) (protocol.CollectResult, error)
	Extract  func(context.Context, *Progress, protocol.ExtractParams) (protocol.ExtractResult, error)
	Discover func(context.Context, protocol.DiscoverParams) (protocol.DiscoverResult, error)
	Inspect  func(context.Context, protocol.InspectParams) (protocol.InspectResult, error)
	Select   func(context.Context, protocol.SelectParams) (protocol.SelectResult, error)
	Catalog  func(context.Context, protocol.CatalogParams) (protocol.CatalogResult, error)
	// Members answers workspace/members: the members a native workspace file names.
	Members func(context.Context, protocol.WorkspaceMembersParams) (protocol.WorkspaceMembersResult, error)
	// Tool answers tool/resolve: a tool by the spec the user wrote, resolved to a program.
	Tool func(context.Context, protocol.ToolResolveParams) (protocol.ToolResolveResult, error)
	// Hold takes workspace/hold: work about a workspace began or ended. It is served in the order
	// it came among the requests, so it must not block.
	Hold func(protocol.WorkspaceHoldParams)
	// Shutdown runs when jkd sends pack/shutdown, before it is answered.
	Shutdown func(context.Context) error
}

// CheckContract refuses a peer contract version other than protocol.ContractVersion, or none.
func CheckContract(v string) error {
	switch v {
	case protocol.ContractVersion:
		return nil
	case "":
		return fmt.Errorf("jkd names no contract version; this pack speaks %s", protocol.ContractVersion)
	}
	return fmt.Errorf("jkd speaks contract %s; this pack speaks %s", v, protocol.ContractVersion)
}

// handler is h's request router; done is closed once pack/shutdown has been answered.
func (h Host) handler(done chan<- struct{}) (*rpc.Mux, error) {
	if h.Describe == nil || h.ReadMember == nil || h.Plan == nil {
		return nil, errors.New("packsdk: a host needs Describe, ReadMember and Plan")
	}
	m := rpc.NewMux()
	var methods []string
	opt := func(name string, set bool, hd rpc.Handler) {
		if set {
			m.Register(name, hd)
			methods = append(methods, name)
		}
	}
	progress := func(req *rpc.Request, token string) *Progress { return &Progress{conn: req.Conn(), token: token} }
	opt("toolchain/discover", h.Discover != nil, rpc.Typed(h.Discover))
	opt("toolchain/inspect", h.Inspect != nil, rpc.Typed(h.Inspect))
	opt("toolchain/select", h.Select != nil, rpc.Typed(h.Select))
	opt("toolchain/catalog", h.Catalog != nil, rpc.Typed(h.Catalog))
	opt("deps/resolve", h.Resolve != nil, rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
		var p protocol.ResolveParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return h.Resolve(ctx, progress(req, p.Token), p)
	}))
	opt("test/collect", h.Collect != nil, rpc.Typed(h.Collect))
	opt("workspace/members", h.Members != nil, rpc.Typed(h.Members))
	opt("tool/resolve", h.Tool != nil, rpc.Typed(h.Tool))
	opt(protocol.MethodWorkspaceHold, h.Hold != nil, rpc.Notification(func(_ context.Context, p protocol.WorkspaceHoldParams) { h.Hold(p) }))
	opt("graph/extract", h.Extract != nil, rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
		var p protocol.ExtractParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return h.Extract(ctx, progress(req, p.Token), p)
	}))
	m.Register("pack/describe", rpc.Typed(func(ctx context.Context, p protocol.DescribeParams) (protocol.Descriptor, error) {
		if err := CheckContract(p.Contract); err != nil {
			return protocol.Descriptor{}, rpc.Errorf(rpc.CodeVersionSkew, "%v", err)
		}
		d, err := h.Describe(ctx, p)
		if err != nil {
			return d, err
		}
		if d.Contract == "" {
			d.Contract = protocol.ContractVersion
		}
		if d.Methods == nil {
			d.Methods = methods
		}
		return d, nil
	}))
	m.Register("member/read", rpc.Typed(h.ReadMember))
	m.Register("plan/actions", rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
		var p protocol.PlanParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return h.Plan(ctx, progress(req, p.Token), p)
	}))
	var once sync.Once
	m.Register("pack/shutdown", rpc.Typed(func(ctx context.Context, _ protocol.PackShutdownParams) (protocol.PackShutdownResult, error) {
		if h.Shutdown != nil {
			if err := h.Shutdown(ctx); err != nil {
				return protocol.PackShutdownResult{}, err
			}
		}
		once.Do(func() { close(done) })
		return protocol.PackShutdownResult{}, nil
	}))
	return m, nil
}

// ServeHost speaks the pack contract on rwc until jkd closes it, ctx ends, or pack/shutdown has
// been answered.
func ServeHost(ctx context.Context, rwc io.ReadWriteCloser, h Host) error {
	done := make(chan struct{})
	m, err := h.handler(done)
	if err != nil {
		return err
	}
	return serve(ctx, rwc, m, done)
}

func serve(ctx context.Context, rwc io.ReadWriteCloser, h rpc.Handler, done <-chan struct{}) error {
	conn := rpc.NewConn(rwc, rwc, rpc.Options{Handler: h, Closer: rwc})
	select {
	case <-conn.Done():
	case <-ctx.Done():
		_ = conn.Close()
	case <-done:
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = conn.Shutdown(sctx)
		cancel()
	}
	conn.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

// Channel is the connection jkd gave this process, a pack host or a worker: the two files its
// environment names (protocol.ChannelInEnv, protocol.ChannelOutEnv), taken out of the environment, so
// no process it starts is handed them. Standard output and error are the process's log.
func Channel() (io.ReadWriteCloser, error) {
	in, err := openChannel(protocol.ChannelInEnv, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	out, err := openChannel(protocol.ChannelOutEnv, os.O_WRONLY)
	if err != nil {
		in.Close()
		return nil, err
	}
	return channel{in, out}, nil
}

type channel struct{ in, out *os.File }

func (c channel) Read(p []byte) (int, error)  { return c.in.Read(p) }
func (c channel) Write(p []byte) (int, error) { return c.out.Write(p) }
func (c channel) Close() error                { return errors.Join(c.in.Close(), c.out.Close()) }

func openChannel(env string, flag int) (*os.File, error) {
	name := os.Getenv(env)
	if name == "" {
		return nil, fmt.Errorf("%s is not set: jkd starts this program and names its channel there", env)
	}
	_ = os.Unsetenv(env)
	f, err := openChannelFile(name, flag)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", env, err)
	}
	return f, nil
}

// serveChannel runs serve on the process's channel and exits.
func serveChannel(serve func(io.ReadWriteCloser) error) {
	c, err := Channel()
	if err == nil {
		err = serve(c)
	}
	exit(err)
}

// RunHost serves h on the process's channel and exits: 0 after a clean end, 1 with the error on stderr.
func RunHost(h Host) {
	serveChannel(func(c io.ReadWriteCloser) error { return ServeHost(context.Background(), c, h) })
}

func exit(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "pack:", err)
		os.Exit(1)
	}
	os.Exit(0)
}
