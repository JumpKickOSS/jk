// Package front is what jkd serves beside its socket: the HTTP API and the web dashboard
// (internal/httpapi, web/), and the MCP server (internal/mcp, internal/mcp/tools) mounted at /mcp
// behind the same token gate. It adapts the daemon's in-process API (internal/daemon), the build
// pipeline's services (journal, toolchains, projects) and the graph service to the backend
// interfaces those packages define, and it publishes every job event and the dashboard's own
// frames to the dashboard stream.
//
// # Where things are
//
//	<home>/daemon/jkd.http-token   the bearer token: 32 random bytes, base64url, owner-only (0600 on
//	                               POSIX; a protected DACL granting the user alone on Windows),
//	                               stable across restarts; delete it and restart to rotate
//	<home>/daemon/jkd.http-port    the port last bound, tried first on the next start so a
//	                               bookmarked dashboard URL keeps working
//
// On Windows the daemon an elevated jk uses has its own, jkd-elevated.http-token (minted for its
// life, readable by elevated processes only) and jkd-elevated.http-port (transport.Paths). With a
// fixed http-port the second of the two to start finds it taken and serves no HTTP.
//
// daemon/status reports both endpoints: http {url, tokenPath} (the dashboard; a browser signs in
// with the token in the URL fragment, `<url>#t=<token>`) and mcp {url, tokenPath} (`<url>mcp`).
// `jk mcp` reads them to relay its stdio to /mcp.
//
// # Configuration
//
// The [daemon] table of <home>/config.toml:
//
//	[daemon]
//	http = false        # serve no HTTP (and so no dashboard and no MCP over HTTP)
//	http-port = 7777    # bind this port (default: the last port, else any free one)
//	http-host = "127.0.0.1"   # loopback names only; anything else is refused
//
// jkd's --no-http and --http-addr host:port override the file; JK_HTTP=0 and JK_HTTP_ADDR do the
// same through the environment.
package front

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/callform"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/anchors"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/httpapi"
	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/ownwrite"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/pipeline"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/web"
)

// Settings are what the front serves and where.
type Settings struct {
	// Disabled serves nothing beside the socket.
	Disabled bool
	// Addr is host:port; "" is 127.0.0.1 and the last port bound, else any free port.
	Addr string
	// Agent is how the agent channel (MCP, the HTTP API) is held: the [agent] table.
	Agent AgentPolicy
	// Graph is how the code graphs of the workspaces are held in memory.
	Graph GraphSettings
}

// GraphSettings are the [daemon] table's graph-memory, graph-ttl and graph-max-loaded, each
// overridden by its variable (JK_GRAPH_MEMORY, JK_GRAPH_TTL, JK_GRAPH_MAX_LOADED).
type GraphSettings struct {
	// MemoryBytes, when set, is the budget the loaded graphs hold together; else MemoryShare of the
	// daemon's soft memory limit (0: graphsvc.DefaultMemoryShare). MemoryOff: no budget.
	MemoryBytes int64
	MemoryShare float64
	MemoryOff   bool
	// TTL is how long an unused graph stays loaded: 0 is graphsvc's default, negative forever.
	TTL time.Duration
	// MaxLoaded caps the graphs loaded at once when MaxSet; 0 then keeps none loaded between
	// requests (graphsvc.PerRequest). Unset: no cap.
	MaxLoaded int
	MaxSet    bool
}

// ServiceConfig is the graph service's budget, cap and TTL, the share taken of limit (the
// daemon's soft memory limit; 0 unknown: no budget unless a size is set).
func (g GraphSettings) ServiceConfig(limit int64) (budget int64, maxLoaded int, ttl time.Duration) {
	switch {
	case g.MemoryOff:
	case g.MemoryBytes > 0:
		budget = g.MemoryBytes
	case limit > 0:
		share := g.MemoryShare
		if share <= 0 {
			share = graphsvc.DefaultMemoryShare
		}
		budget = int64(float64(limit) * share)
	}
	if g.MaxSet {
		maxLoaded = g.MaxLoaded
		if maxLoaded == 0 {
			maxLoaded = graphsvc.PerRequest
		}
	}
	return budget, maxLoaded, g.TTL
}

// Graph settings' variables, which override [daemon] graph-memory, graph-ttl and graph-max-loaded.
const (
	GraphMemoryEnv    = "JK_GRAPH_MEMORY"
	GraphTTLEnv       = "JK_GRAPH_TTL"
	GraphMaxLoadedEnv = "JK_GRAPH_MAX_LOADED"
)

// setGraphMemory reads a graph-memory value: a size (proc.ParseMemorySize), a share of the
// daemon's memory limit ("40%"), or off.
func (g *GraphSettings) setGraphMemory(v string) error {
	v = strings.TrimSpace(strings.ToLower(v))
	switch v {
	case "off", "none", "0":
		*g = GraphSettings{MemoryOff: true, TTL: g.TTL, MaxLoaded: g.MaxLoaded, MaxSet: g.MaxSet}
		return nil
	}
	if p, ok := strings.CutSuffix(v, "%"); ok {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || f <= 0 || f > 100 {
			return fmt.Errorf("%q: a share is a percentage above 0 and at most 100", v)
		}
		g.MemoryOff, g.MemoryBytes, g.MemoryShare = false, 0, f/100
		return nil
	}
	n, err := proc.ParseMemorySize(v)
	if err != nil {
		return fmt.Errorf("%q: %v, a share such as 50%%, or off", v, err)
	}
	g.MemoryOff, g.MemoryBytes, g.MemoryShare = false, n, 0
	return nil
}

// setGraphTTL reads a graph-ttl value: a duration ("2m", "90s"), or off (never unloaded for
// being unused).
func (g *GraphSettings) setGraphTTL(v string) error {
	v = strings.TrimSpace(strings.ToLower(v))
	switch v {
	case "off", "never", "0":
		g.TTL = -1
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return fmt.Errorf("%q: want a duration such as 2m, or off", v)
	}
	g.TTL = d
	return nil
}

// setGraphMaxLoaded reads a graph-max-loaded value: a count, 0 for none kept between requests.
func (g *GraphSettings) setGraphMaxLoaded(v string) error {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return fmt.Errorf("%q: want a count (0: none kept loaded between requests)", v)
	}
	g.MaxLoaded, g.MaxSet = n, true
	return nil
}

// AgentPolicy is the [agent] table of <home>/config.toml, the operator's settings: a project's
// jk.toml cannot loosen them, and an agent reaches the home only through the operator's own tools.
type AgentPolicy struct {
	// Unconfined lets MCP's path arguments name any directory (confine = false).
	Unconfined bool
	// Roots are directories beyond a session's workspace that every MCP session may name (roots).
	Roots []string
	// Unconfirmed starts outward jobs from MCP and POST /api/jobs without a person's decision
	// (confirm-outward = false).
	Unconfirmed bool
	// JobVerbs is what POST /api/jobs starts (http-verbs); nil is httpapi.DefaultJobVerbs.
	JobVerbs []string
	// Import lets MCP's import tool run (import = true): it evaluates the project's own build.
	// Off by default: the tool tells the agent to ask the person to run jk import.
	Import bool
	// CheckLimit is how long a refactoring's tests (rename's and signature's check) may run
	// inside its call (check-limit, a duration; 0: refactor.DefaultTestDeadline): an agent's
	// client that waits longer for a tool's answer may raise it.
	CheckLimit time.Duration
}

// outwardVerbs are the job kinds whose effects reach beyond this machine's build outputs: an
// upload (publish, unless a dry run), an install into a repository other builds read, removing
// one from there, an image (pushed when the project names a registry).
var outwardVerbs = []string{"publish", "install", "uninstall", "image"}

// outward reports whether a job of verb, publish dry run or not, needs a person's decision when
// the agent channel starts it.
func (a AgentPolicy) outward(verb string, dryRun bool) bool {
	if a.Unconfirmed || !slices.Contains(outwardVerbs, verb) {
		return false
	}
	return verb != "publish" || !dryRun
}

// ReadSettings reads the [daemon] table of <home>/config.toml, then JK_HTTP / JK_HTTP_ADDR. A
// file that does not parse is reported and ignored.
func ReadSettings(home string, getenv func(string) string) (Settings, error) {
	var s Settings
	var problem error
	if b, err := os.ReadFile(filepath.Join(home, "config.toml")); err == nil {
		var doc struct {
			Daemon struct {
				HTTP           *bool  `toml:"http"`
				HTTPPort       int    `toml:"http-port"`
				HTTPHost       string `toml:"http-host"`
				GraphMemory    any    `toml:"graph-memory"`
				GraphTTL       any    `toml:"graph-ttl"`
				GraphMaxLoaded any    `toml:"graph-max-loaded"`
			} `toml:"daemon"`
			Agent struct {
				Confine        *bool    `toml:"confine"`
				Roots          []string `toml:"roots"`
				ConfirmOutward *bool    `toml:"confirm-outward"`
				HTTPVerbs      []string `toml:"http-verbs"`
				Import         *bool    `toml:"import"`
				CheckLimit     string   `toml:"check-limit"`
			} `toml:"agent"`
		}
		if err := toml.Unmarshal(b, &doc); err != nil {
			problem = fmt.Errorf("config.toml: %v", err)
		} else {
			a := doc.Agent
			s.Agent.Unconfined = a.Confine != nil && !*a.Confine
			s.Agent.Unconfirmed = a.ConfirmOutward != nil && !*a.ConfirmOutward
			s.Agent.JobVerbs = a.HTTPVerbs
			s.Agent.Import = a.Import != nil && *a.Import
			if a.CheckLimit != "" {
				if d, err := time.ParseDuration(strings.TrimSpace(a.CheckLimit)); err != nil || d <= 0 {
					problem = errors.Join(problem, fmt.Errorf("config.toml: [agent] check-limit = %q: want a duration such as 90s; ignored", a.CheckLimit))
				} else {
					s.Agent.CheckLimit = d
				}
			}
			for _, r := range a.Roots {
				abs, err := mcp.ResolveUserDir(r)
				if err != nil {
					problem = errors.Join(problem, fmt.Errorf("config.toml: [agent] roots: %q: %v", r, err))
					continue
				}
				s.Agent.Roots = append(s.Agent.Roots, abs)
			}
			if doc.Daemon.HTTP != nil && !*doc.Daemon.HTTP {
				s.Disabled = true
			}
			if doc.Daemon.HTTPPort > 0 || doc.Daemon.HTTPHost != "" {
				port := ""
				if doc.Daemon.HTTPPort > 0 {
					port = strconv.Itoa(doc.Daemon.HTTPPort)
				}
				s.Addr = net.JoinHostPort(doc.Daemon.HTTPHost, port)
			}
			for _, k := range []struct {
				key string
				v   any
				set func(string) error
			}{{"graph-memory", doc.Daemon.GraphMemory, s.Graph.setGraphMemory}, {"graph-ttl", doc.Daemon.GraphTTL, s.Graph.setGraphTTL},
				{"graph-max-loaded", doc.Daemon.GraphMaxLoaded, s.Graph.setGraphMaxLoaded}} {
				if k.v == nil {
					continue
				}
				if err := k.set(fmt.Sprint(k.v)); err != nil {
					problem = errors.Join(problem, fmt.Errorf("config.toml: [daemon] %s = %v: %v; ignored", k.key, k.v, err))
				}
			}
		}
	}
	if getenv != nil {
		switch strings.ToLower(strings.TrimSpace(getenv("JK_HTTP"))) {
		case "0", "false", "no", "off":
			s.Disabled = true
		case "1", "true", "yes", "on":
			s.Disabled = false
		}
		if a := strings.TrimSpace(getenv("JK_HTTP_ADDR")); a != "" {
			s.Addr = a
		}
		for _, k := range []struct {
			name string
			set  func(string) error
		}{{GraphMemoryEnv, s.Graph.setGraphMemory}, {GraphTTLEnv, s.Graph.setGraphTTL}, {GraphMaxLoadedEnv, s.Graph.setGraphMaxLoaded}} {
			if v := strings.TrimSpace(getenv(k.name)); v != "" {
				if err := k.set(v); err != nil {
					problem = errors.Join(problem, fmt.Errorf("%s=%s: %v; ignored", k.name, v, err))
				}
			}
		}
	}
	return s, problem
}

// Config configures a Front.
type Config struct {
	Home     string
	Daemon   *daemon.Daemon
	Settings Settings
	Logger   *slog.Logger

	// Services the backends read; any may be nil (its routes and tools answer "not available").
	Pipeline Pipeline
	// GraphSource, when set, starts the code graph service (internal/graphsvc) over it: graph
	// questions on the socket (graph/*), the MCP graph tools, and the anchors a passing build
	// names (internal/anchors). Its state lives under StateDir/graph and StateDir/anchors;
	// GraphStore, when set, holds its fragment blobs.
	GraphSource graphsvc.Source
	GraphStore  *cas.Store
	// GraphParse is the graph service's parse helper command (graphsvc.Config.ParseCommand).
	GraphParse []string
	// GraphExtractors registers the host's further graph extractors (graphsvc.Config.Extractors).
	GraphExtractors func(*graph.Registry) error
	StateDir        string
	// StatusEvery is how often a dashboard that is watching gets a status frame (default 2s).
	StatusEvery time.Duration
	// MemoryLimit is the daemon's soft memory limit, of which Settings.Graph's share is the graphs'
	// memory budget (0: unknown).
	MemoryLimit int64
}

// Front is the running HTTP surface and MCP server.
type Front struct {
	cfg   Config
	log   *slog.Logger
	srv   *httpapi.Server
	mcp   *mcp.Server
	jobs  *jobTracker
	queue *tools.DecisionQueue

	graphs *graphs
	push   *anchorPush
	agents *agentsService
	// formTold holds the form notices of jobs MCP calls started until a tool's answer carries them.
	formTold formNotices
	apps     *apps // the run tool's apps, stopped with the front

	url            string // the dashboard URL, "" when not serving
	tokenPath      string
	ephemeralToken bool   // elevated Windows daemon: remove tokenPath on Close
	err            string // why it is not serving

	stop     chan struct{}
	stopOnce sync.Once
	done     sync.WaitGroup
}

var _ daemon.Front = (*Front)(nil)

// Start starts the front: it mints or reads the token, binds the listener and serves. A failure to
// bind is not fatal: the front reports it in daemon/status and serves nothing.
func Start(cfg Config) (*Front, error) {
	if cfg.Daemon == nil {
		return nil, errors.New("front: no daemon")
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if cfg.StatusEvery <= 0 {
		cfg.StatusEvery = 2 * time.Second
	}
	f := &Front{cfg: cfg, log: log, jobs: newJobTracker(), stop: make(chan struct{})}
	if cfg.GraphSource != nil {
		as := anchors.NewService(cfg.StateDir)
		var key string
		if transport.Paths(cfg.Home).Elevated {
			key = graphsvc.ElevatedKey
		}
		budget, maxLoaded, ttl := cfg.Settings.Graph.ServiceConfig(cfg.MemoryLimit)
		log.Info("graph memory", "budgetMiB", budget>>20, "maxLoaded", maxLoaded, "ttl", ttl)
		svc := graphsvc.New(graphsvc.Config{StateDir: cfg.StateDir, StateKey: key, Store: cfg.GraphStore, StoreSwept: cfg.GraphStore != nil, Logger: log, OnRefresh: as.OnRefresh,
			ParseCommand: cfg.GraphParse, Extractors: cfg.GraphExtractors, MemoryBudget: budget, MaxLoaded: maxLoaded, IdleUnload: ttl},
			cfg.GraphSource)
		f.graphs = &graphs{svc: svc, stale: func(ctx context.Context, root, file string) string {
			return as.ForFile(root, file, callform.Of(ctx))
		}}
		if rp, ok := cfg.Pipeline.(interface{ AddCacheUser(pipeline.CacheUser) }); ok {
			// The cache's retention pass deletes the graphs no longer graph-active (unused for 14
			// days, or their root gone) and then what only they named; over the cache limit, the
			// least recently used graphs go in the graph tier's turn.
			rp.AddCacheUser(pipeline.CacheUser{Name: pipeline.TierGraph,
				Expire: func(ctx context.Context) int64 {
					rep, err := svc.Expire(ctx)
					if err != nil || rep.Unused+rep.Gone == 0 {
						return 0
					}
					freed := rep.Bytes
					if sw, err := svc.Sweep(ctx); err == nil {
						freed += sw.Bytes
					}
					return freed
				},
				Evict: svc.EvictLRU})
		}
		f.push = newAnchorPush(as, svc)
		if cfg.Pipeline != nil {
			if j := cfg.Pipeline.Journal(); j != nil {
				// A run's results file is whole when it settles: the anchors section is the
				// journal's to write (resultsTail), never appended after.
				j.SetResultsTail(f.push.resultsTail)
			}
		}
		if sk, ok := cfg.Pipeline.(interface{ StageKinds(string) []string }); ok && cfg.Pipeline != nil {
			m := &mcpBackends{f: f}
			f.graphs.tests = newTestCompiles(m, m, func() []string { return sk.StageKinds("test") }, log)
			f.graphs.fresh = newFreshener(m, m, func() []string { return sk.StageKinds("test") }, log)
			f.graphs.tests.envOf, f.graphs.fresh.envOf = f.graphs.svc.Env, f.graphs.svc.Env
		}
		cfg.Daemon.SetGraph(f.graphs.reader())
	}
	f.queue = tools.NewDecisionQueue(tools.DecisionOptions{
		Link: func(id string) string { return f.url + "#/decisions/" + id },
	})
	// One tool set for MCP and for the agents' texts, so AGENTS.md and the skill name what /mcp
	// serves.
	f.agents = &agentsService{f: f}
	set := tools.New(f.mcpBackends())
	f.agents.set = set
	cfg.Daemon.SetAgents(f.agents)
	// Every project file jk writes for agents is noted as jk's own right before it lands (and the
	// note dropped when the write fails after all): a watch of the tree
	// (jk watch, jk dev) is not woken by it, while a person's edit of the same file still wakes it.
	if home := cfg.Home; home != "" {
		agents.SetBeforeWrite(func(path string, data []byte) (func(), error) {
			return func() { ownwrite.Drop(home, path) }, ownwrite.Note(home, path, data)
		})
	}
	if rw, ok := cfg.Pipeline.(interface{ SetRewire(pipeline.Rewire) }); ok && cfg.Pipeline != nil {
		rw.SetRewire(f.agents.rewire)
	}
	go f.agents.homeForm()
	cfg.Daemon.Observe(f.observe)
	if cfg.Settings.Disabled {
		f.err = "disabled ([daemon] http = false, --no-http or JK_HTTP=0)"
		return f, nil
	}
	paths := transport.Paths(cfg.Home)
	f.tokenPath = paths.HTTPToken
	token, ephemeral, err := LoadHTTPToken(paths.HTTPToken)
	if err != nil {
		f.err = err.Error()
		return f, nil
	}
	f.ephemeralToken = ephemeral
	ln, err := f.listen(paths)
	if err != nil {
		f.err = err.Error()
		log.Warn("http not served", "err", err)
		return f, nil
	}
	d := cfg.Daemon
	b := &httpBackends{f: f}
	srv, err := httpapi.New(httpapi.Options{
		Token: token, Version: d.Version(), StartedAt: time.UnixMilli(d.Started()),
		Identity: map[string]any{"id": d.Identity().ID, "label": d.Identity().Label, "version": d.Version()},
		JobVerbs: cfg.Settings.Agent.JobVerbs, Confine: f.confineHTTP, PackPaths: f.packPathsHTTP,
		Status: b, Jobs: b, Projects: b, Ide: httpIde(f), History: b, Config: b, Toolchains: b, Decisions: b, Snapshotter: b,
		Web:      web.Static(),
		Activity: d.Touch,
		Logf:     func(format string, args ...any) { log.Warn(fmt.Sprintf(format, args...), "surface", "http") },
	})
	if err != nil {
		ln.Close()
		f.err = err.Error()
		return f, nil
	}
	f.srv = srv
	ms, err := mcp.NewServer(mcp.Options{Name: "jkd", Version: d.Version(), Catalog: set, Confine: mcp.Confinement{
		Off: cfg.Settings.Agent.Unconfined, Roots: cfg.Settings.Agent.Roots,
		// Addressed to the person, never a recipe for the agent: a steered agent with a shell
		// that read how to lift its guard could follow it (SECURITY.md documents the switches).
		Hint: "Whether an agent may reach more is the decision of the person running jk: ask the person you work for; do not change jk's configuration to get around this",
	}, OnWorkspace: f.activateGraph, Postscript: f.formTold.postscript})
	if err != nil {
		ln.Close()
		f.err = err.Error()
		return f, nil
	}
	f.mcp = ms
	srv.Mount("/mcp", ms)
	f.done.Add(2)
	go func() {
		defer f.done.Done()
		if err := srv.Serve(ln); err != nil && !errors.Is(err, net.ErrClosed) && err.Error() != "http: Server closed" {
			log.Warn("http serve", "err", err)
		}
	}()
	go func() {
		defer f.done.Done()
		f.statusLoop()
	}()
	log.Info("http serving", "url", f.url)
	return f, nil
}

// confineHTTP is the HTTP routes' path check (httpapi.Options.Confine): path must lie in a
// workspace this daemon serves (one the pipeline opened or the journal keeps runs of) or in
// `[agent] roots`, by the test MCP's arguments pass (mcp.Confinement.Allows); `[agent] confine =
// false` lifts it. A request cannot add a workspace: only the operator's jk, or an agent's session
// inside its own, opens one.
func (f *Front) confineHTTP(path string) error {
	a := f.cfg.Settings.Agent
	cf := mcp.Confinement{Off: a.Unconfined, Roots: a.Roots}
	var served []string
	if ws, ok := f.cfg.Pipeline.(interface{ Workspaces() []string }); ok {
		served = ws.Workspaces()
	}
	if cf.Allows(served, path) {
		return nil
	}
	if err := cf.RemoteRefusal(served, path); err != nil {
		return &httpapi.Error{Code: httpapi.CodeAuth, Message: err.Error()}
	}
	msg := "refused: " + path + " is outside the workspaces this jk serves (those built or opened with jk on this machine"
	if len(a.Roots) > 0 {
		msg += ", and " + strings.Join(a.Roots, ", ")
	}
	return &httpapi.Error{Code: httpapi.CodeAuth, Message: msg + "); open it with the jk CLI first"}
}

// packPathsHTTP is the HTTP jobs' rule for build.packs (httpapi.Options.PackPaths): the packs'
// own declarations decide which keys an HTTP caller may send and which are paths
// (pack.ConfinedRequestPaths, the one rule for every confined channel); `[agent] confine = false`
// lifts it with the rest of the confinement.
func (f *Front) packPathsHTTP(sections any, at string) ([]httpapi.NamedPath, error) {
	if f.cfg.Settings.Agent.Unconfined {
		return nil, nil
	}
	decls := func(string) ([]protocol.RequestKeyDecl, bool) { return nil, false }
	if p, ok := f.cfg.Pipeline.(interface {
		RequestKeys(string) ([]protocol.RequestKeyDecl, bool)
	}); ok {
		decls = p.RequestKeys
	}
	paths, err := pack.ConfinedRequestPaths(sections, at, decls)
	if err != nil {
		return nil, &httpapi.Error{Code: httpapi.CodeInvalidParams, Message: err.Error()}
	}
	out := make([]httpapi.NamedPath, len(paths))
	for i, p := range paths {
		out[i] = httpapi.NamedPath{Name: p.Name, Value: p.Value}
	}
	return out, nil
}

// listen binds the configured address, else 127.0.0.1 on the port last bound, else any port.
func (f *Front) listen(paths transport.DaemonPaths) (net.Listener, error) {
	portFile := paths.HTTPPort
	addr := f.cfg.Settings.Addr
	var ln net.Listener
	var err error
	if addr != "" {
		if _, _, serr := net.SplitHostPort(addr); serr != nil {
			addr = net.JoinHostPort(addr, "0")
		}
		ln, err = httpapi.Listen(addr, false)
		if err != nil {
			return nil, err
		}
	} else {
		if b, rerr := os.ReadFile(portFile); rerr == nil {
			if p, perr := strconv.Atoi(strings.TrimSpace(string(b))); perr == nil && p > 0 && p < 65536 {
				ln, _ = httpapi.Listen("127.0.0.1:"+strconv.Itoa(p), false)
			}
		}
		if ln == nil {
			if ln, err = httpapi.Listen("127.0.0.1:0", false); err != nil {
				return nil, err
			}
		}
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = os.WriteFile(portFile, []byte(strconv.Itoa(port)+"\n"), 0o600)
	host, _, _ := net.SplitHostPort(ln.Addr().String())
	f.url = "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/"
	return ln, nil
}

// Status adds the endpoints to daemon/status.
func (f *Front) Status(r *protocol.StatusResult) {
	if f.graphs != nil {
		for _, w := range f.graphs.svc.Work() {
			b := protocol.BackgroundWork{Kind: "graph-pass", Dir: w.Root, Member: w.Member, State: "queued", Unasked: w.Background}
			switch {
			case w.Refreshing:
				b.Kind, b.State = "graph-refresh", "running"
			case w.Running:
				b.State, b.Since = "running", w.Started.UnixMilli()
			}
			if w.Waiting {
				b.State, b.Since = "waiting", 0
			}
			r.Background = append(r.Background, b)
		}
		r.Graphs = graphsMemory(f.graphs.svc.Memory())
	}
	if f.url == "" {
		why := f.err
		if why == "" {
			why = "not served"
		}
		r.HTTP = &protocol.Endpoint{Error: why}
		r.MCP = &protocol.Endpoint{Error: why}
		return
	}
	r.HTTP = &protocol.Endpoint{URL: f.url, TokenPath: f.tokenPath}
	r.MCP = &protocol.Endpoint{URL: f.url + "mcp", TokenPath: f.tokenPath}
}

// graphsMemory is the graphs' memory in wire form.
func graphsMemory(m graphsvc.Memory) *protocol.GraphsMemory {
	g := &protocol.GraphsMemory{BudgetBytes: m.Budget, HeldBytes: m.Held, MaxLoaded: m.MaxLoaded, TTLMs: m.TTL.Milliseconds()}
	for _, x := range m.Graphs {
		g.Loaded = append(g.Loaded, protocol.GraphMemory{Dir: x.Root, HeapBytes: x.Heap, MappedBytes: x.Mapped, UsedAt: ms(x.Used),
			Loads: x.Loads, Working: x.Working, Waiting: x.Waiting})
	}
	return g
}

// Holds names what the front keeps that an idle daemon should not stop under: a request or
// event stream being served (a dashboard, an agent's parked call), a graph in memory or being
// built. Graphs unload by themselves once nobody asks (graphsvc.Config.IdleUnload).
func (f *Front) Holds() []string {
	var held []string
	if f.srv != nil {
		if n := f.srv.InFlight(); n > 0 {
			held = append(held, fmt.Sprintf("%d HTTP request(s) open", n))
		}
	}
	if f.graphs != nil {
		if n := f.graphs.svc.InMemory(); n > 0 {
			held = append(held, fmt.Sprintf("%d graph(s) in memory", n))
		}
	}
	return held
}

// URL is the dashboard's URL ("" when not serving).
func (f *Front) URL() string { return f.url }

// Close stops serving: event streams end, requests in flight get until ctx ends.
func (f *Front) Close(ctx context.Context) error {
	f.stopOnce.Do(func() { close(f.stop) })
	var err error
	if f.mcp != nil {
		f.mcp.Close()
	}
	if f.srv != nil {
		err = f.srv.Shutdown(ctx)
		if err != nil {
			_ = f.srv.Close()
		}
	}
	f.done.Wait()
	if f.apps != nil {
		f.apps.stopAll()
	}
	if f.graphs != nil {
		_ = f.graphs.svc.Close()
	}
	if f.ephemeralToken && f.tokenPath != "" {
		_ = os.Remove(f.tokenPath)
	}
	return err
}

// LoadHTTPToken is the bearer token of the daemon's HTTP surface (REST, event streams, MCP, and
// jkd's pprof when asked for) at path. A daemon that runs elevated on Windows never takes a token
// on disk, which the user's unelevated processes may have written or read: it mints one for its
// own life, labeled High NO_READ_UP like its transport token (transport.WriteDaemonSecret), the
// same on every call, and ephemeral is true: the front removes it on Close. Its path is its own
// (transport.Paths), so the unelevated daemon of the same home keeps its stable token.
func LoadHTTPToken(path string) (token string, ephemeral bool, err error) {
	if osfile.IsElevated() {
		elevatedToken.Lock()
		defer elevatedToken.Unlock()
		if tok, ok := elevatedToken.byPath[path]; ok {
			return tok, true, nil
		}
		tok, err := httpapi.NewToken()
		if err != nil {
			return "", false, err
		}
		if err := transport.WriteDaemonSecret(path, []byte(tok+"\n")); err != nil {
			return "", false, fmt.Errorf("httpapi: persist token: %w", err)
		}
		elevatedToken.byPath[path] = tok
		return tok, true, nil
	}
	tok, err := httpapi.LoadOrMintToken(path, transport.WriteOwnerOnly)
	return tok, false, err
}

// elevatedToken is the token an elevated daemon minted for each path this process.
var elevatedToken = struct {
	sync.Mutex
	byPath map[string]string
}{byPath: map[string]string{}}

// observe hears every job event (under the job's lock: it must not block): the dashboard stream
// gets it, and the job tracker folds it into the progress an MCP call reports.
func (f *Front) observe(j *daemon.Job, eventType string, raw json.RawMessage) {
	f.jobs.fold(j.ID, j.Verb, eventType, raw)
	f.heardForm(j, eventType, raw)
	if f.graphs != nil && j.Dir != "" && slices.Contains(buildVerbs, j.Verb) {
		// A background exact pass yields to the workspace's builds (graphsvc yield.go).
		switch eventType {
		case "job-started":
			f.graphs.svc.JobStarted(j.Dir)
		case "job-finished":
			f.graphs.svc.JobFinished(j.Dir, settledOK(raw))
		}
	}
	if f.push != nil && j.Dir != "" && slices.Contains(buildVerbs, j.Verb) {
		switch eventType {
		case "job-started":
			f.push.jobStarted(j.Dir)
		case "job-finished":
			f.push.jobEnded(j.Dir)
		}
	}
	if eventType == "job-finished" && f.push != nil && slices.Contains(buildVerbs, j.Verb) && settledOK(raw) {
		go f.afterJob(j.ID, j.Request.Env)
	}
	if eventType == "job-finished" && f.agents != nil && slices.Contains(buildVerbs, j.Verb) && j.Dir != "" {
		go f.agents.refresh(j.ID, j.Dir, j.Request.Env)
	}
	if f.srv != nil {
		f.srv.Publish(eventType, raw)
	}
}

// statusLoop publishes a status frame while a dashboard watches.
func (f *Front) statusLoop() {
	t := time.NewTicker(f.cfg.StatusEvery)
	defer t.Stop()
	for {
		select {
		case <-f.stop:
			return
		case <-t.C:
			if f.srv != nil && f.srv.Watching() {
				if b, err := json.Marshal(f.cfg.Daemon.Status()); err == nil {
					f.srv.Publish("status", b)
				}
			}
		}
	}
}
