// Package pgwasm is PostgreSQL's own parser (libpg_query, built to WebAssembly by build.sh) run
// in-process on wazero: no cgo, the same tree as the native library.
//
// The module is embedded xz-compressed and checked against its committed SHA-256 when first
// used; nothing is decompressed or compiled before the first parse, so a process that never
// parses SQL pays only the embedded bytes. Compiled code is kept in a directory (wazero's
// compilation cache) when one is given: the first process compiles in under a second, later
// ones load in a third of that.
//
// Statements are parsed one at a time (the caller splits): a WebAssembly memory only grows, so
// an instance that parsed a large statement is closed rather than reused, and every instance,
// and then the compiled module, is closed after a while without a parse.
package pgwasm

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/ulikunitz/xz"
)

//go:embed pg_query.wasm.xz
var moduleXZ []byte

//go:embed pg_query.wasm.sha256
var moduleSum string

// Name is how answers name this parser.
const Name = "libpg_query 18.1 (wasm)"

// ModuleSum is the SHA-256 (hex) of the embedded module: it changes when the parser does.
func ModuleSum() string { return strings.Fields(moduleSum)[0] }

// Limits on one instance.
const (
	// memoryPages bounds an instance's memory (64 KiB pages): 1 GiB, the module's own maximum.
	memoryPages = 16384
	// DefaultRetire: an instance whose memory grew past this is closed after its call, not reused.
	DefaultRetire = 64 << 20
	// DefaultIdle is how long a parser keeps instances and compiled code without a parse.
	DefaultIdle = 2 * time.Minute
)

// A SyntaxError is PostgreSQL's parser rejecting a statement.
type SyntaxError struct {
	Message string
	// Offset is the byte offset in the statement the parser stopped at, -1 when it gave none.
	Offset int
}

func (e *SyntaxError) Error() string {
	if e.Offset >= 0 {
		return fmt.Sprintf("%s (at byte %d)", e.Message, e.Offset)
	}
	return e.Message
}

// Statement is one statement libpg_query's splitter found: a byte range of the input.
type Statement struct{ Offset, Len int }

// Config configures a Parser.
type Config struct {
	// CacheDir holds wazero's compiled code across processes; "" compiles in every process.
	CacheDir string
	// Idle closes instances and the compiled module after this long without a call: 0 is
	// DefaultIdle, negative never.
	Idle time.Duration
	// Instances bounds the instances alive at once (concurrent parses): 0 is GOMAXPROCS, at most 8.
	Instances int
	// Retire closes an instance after a call that left its memory larger than this many bytes
	// (a WebAssembly memory never shrinks): 0 is DefaultRetire.
	Retire int
}

// A Parser runs the module. It is safe for concurrent use; the zero value is not usable.
type Parser struct {
	cfg  Config
	slot chan struct{} // one token per instance that may exist

	mu       sync.Mutex
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	cache    wazero.CompilationCache
	idle     []*instance
	busy     int
	last     time.Time
	timer    *time.Timer
	stats    Stats
}

// Stats are a parser's counters.
type Stats struct {
	Compiles, Instances, Retired, Parses int
	// Compile is how long the last module compile (or cache load) took.
	Compile time.Duration
}

type instance struct {
	mod                       api.Module
	alloc, free, parse, split api.Function
}

// New is a parser; nothing is compiled until the first call.
func New(cfg Config) *Parser {
	if cfg.Instances <= 0 {
		cfg.Instances = min(runtime.GOMAXPROCS(0), 8)
	}
	if cfg.Idle == 0 {
		cfg.Idle = DefaultIdle
	}
	if cfg.Retire <= 0 {
		cfg.Retire = DefaultRetire
	}
	return &Parser{cfg: cfg, slot: make(chan struct{}, cfg.Instances)}
}

// Stats is a snapshot of the counters.
func (p *Parser) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

// Loaded reports whether the compiled module is in memory.
func (p *Parser) Loaded() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rt != nil
}

// Parse is PostgreSQL's parse tree of sql as libpg_query's JSON ({"version":…,"stmts":[…]}),
// or a *SyntaxError.
func (p *Parser) Parse(ctx context.Context, sql string) ([]byte, error) {
	status, value, body, err := p.call(ctx, sql, func(in *instance) api.Function { return in.parse })
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, syntaxError(sql, value, body)
	}
	return body, nil
}

// Split is libpg_query's statement split of sql (with its parser: every statement must parse),
// or a *SyntaxError.
func (p *Parser) Split(ctx context.Context, sql string) ([]Statement, error) {
	status, value, body, err := p.call(ctx, sql, func(in *instance) api.Function { return in.split })
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, syntaxError(sql, value, body)
	}
	if int(value)*8 != len(body) {
		return nil, fmt.Errorf("pgwasm: split answered %d statements in %d bytes", value, len(body))
	}
	out := make([]Statement, value)
	for i := range out {
		out[i] = Statement{Offset: int(binary.LittleEndian.Uint32(body[8*i:])), Len: int(binary.LittleEndian.Uint32(body[8*i+4:]))}
	}
	return out, nil
}

// Close closes every instance and the compiled module; the parser compiles again if called.
func (p *Parser) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unloadLocked(context.Background())
}

// syntaxError converts libpg_query's 1-based character cursor into a byte offset.
func syntaxError(sql string, cursor uint32, msg []byte) error {
	off := -1
	if cursor > 0 {
		off = len(sql)
		n := int(cursor) - 1
		for i := range sql {
			if n == 0 {
				off = i
				break
			}
			n--
		}
	}
	return &SyntaxError{Message: string(msg), Offset: off}
}

func (p *Parser) call(ctx context.Context, sql string, fn func(*instance) api.Function) (status, value uint32, body []byte, err error) {
	if strings.IndexByte(sql, 0) >= 0 {
		return 0, 0, nil, errors.New("pgwasm: a statement holds a NUL byte")
	}
	if !utf8.ValidString(sql) {
		sql = strings.ToValidUTF8(sql, "�")
	}
	select {
	case p.slot <- struct{}{}:
	case <-ctx.Done():
		return 0, 0, nil, ctx.Err()
	}
	defer func() { <-p.slot }()
	in, err := p.take(ctx)
	if err != nil {
		return 0, 0, nil, err
	}
	keep := false
	defer func() { p.give(in, keep) }()
	status, value, body, err = in.run(ctx, fn(in), sql)
	if err == nil {
		keep = int(in.mod.Memory().Size()) <= p.cfg.Retire
	}
	return status, value, body, err
}

func (in *instance) run(ctx context.Context, fn api.Function, sql string) (status, value uint32, body []byte, err error) {
	n := uint64(len(sql) + 1)
	res, err := in.alloc.Call(ctx, n)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("pgwasm: alloc: %w", err)
	}
	ptr := uint32(res[0])
	if ptr == 0 {
		return 0, 0, nil, errors.New("pgwasm: out of memory for the input")
	}
	mem := in.mod.Memory()
	buf := make([]byte, n)
	copy(buf, sql)
	if !mem.Write(ptr, buf) {
		return 0, 0, nil, errors.New("pgwasm: input outside memory")
	}
	res, err = fn.Call(ctx, uint64(ptr))
	if _, ferr := in.free.Call(ctx, uint64(ptr)); err == nil && ferr != nil {
		err = ferr
	}
	if err != nil {
		return 0, 0, nil, fmt.Errorf("pgwasm: %w", err)
	}
	out := uint32(res[0])
	if out == 0 {
		return 0, 0, nil, errors.New("pgwasm: out of memory for the answer")
	}
	defer in.free.Call(ctx, uint64(out))
	head, ok := mem.Read(out, 12)
	if !ok {
		return 0, 0, nil, errors.New("pgwasm: answer outside memory")
	}
	status = binary.LittleEndian.Uint32(head)
	value = binary.LittleEndian.Uint32(head[4:])
	size := binary.LittleEndian.Uint32(head[8:])
	data, ok := mem.Read(out+12, size)
	if !ok {
		return 0, 0, nil, errors.New("pgwasm: answer outside memory")
	}
	return status, value, bytes.Clone(data), nil
}

// take is an idle instance, or a new one (compiling the module first if it is not loaded).
func (p *Parser) take(ctx context.Context) (*instance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.last = time.Now()
	if n := len(p.idle); n > 0 {
		in := p.idle[n-1]
		p.idle = p.idle[:n-1]
		p.busy++
		return in, nil
	}
	if err := p.loadLocked(ctx); err != nil {
		return nil, err
	}
	mod, err := p.rt.InstantiateModule(ctx, p.compiled, wazero.NewModuleConfig().WithName("").
		WithStartFunctions("_initialize").WithStdout(io.Discard).WithStderr(io.Discard))
	if err != nil {
		return nil, fmt.Errorf("pgwasm: instantiate: %w", err)
	}
	in := &instance{mod: mod, alloc: mod.ExportedFunction("jk_alloc"), free: mod.ExportedFunction("jk_free"),
		parse: mod.ExportedFunction("jk_parse"), split: mod.ExportedFunction("jk_split")}
	if in.alloc == nil || in.free == nil || in.parse == nil || in.split == nil {
		mod.Close(ctx)
		return nil, errors.New("pgwasm: the module lacks jk_alloc, jk_free, jk_parse or jk_split")
	}
	p.stats.Instances++
	p.busy++
	return in, nil
}

// give returns an instance after a call: kept for the next, or closed (it failed, or its
// memory grew past Config.Retire).
func (p *Parser) give(in *instance, keep bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.busy--
	p.stats.Parses++
	if keep && p.rt != nil {
		p.idle = append(p.idle, in)
	} else {
		p.stats.Retired++
		in.mod.Close(context.Background())
	}
	p.armLocked()
}

func (p *Parser) armLocked() {
	if p.cfg.Idle < 0 || p.timer != nil {
		return
	}
	p.timer = time.AfterFunc(p.cfg.Idle, p.idleCheck)
}

func (p *Parser) idleCheck() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.timer = nil
	if p.rt == nil {
		return
	}
	if wait := p.cfg.Idle - time.Since(p.last); wait > 0 || p.busy > 0 {
		p.timer = time.AfterFunc(max(wait, time.Second), p.idleCheck)
		return
	}
	p.unloadLocked(context.Background())
}

func (p *Parser) unloadLocked(ctx context.Context) {
	for _, in := range p.idle {
		in.mod.Close(ctx)
	}
	p.idle = nil
	if p.rt != nil && p.busy == 0 {
		p.rt.Close(ctx)
		p.rt, p.compiled = nil, nil
		if p.cache != nil {
			// The compiled code is the cache's, not the runtime's; its files stay for the next load.
			p.cache.Close(ctx)
			p.cache = nil
		}
	}
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
}

// loadLocked compiles the module (or loads it from the cache) into a new runtime.
func (p *Parser) loadLocked(ctx context.Context) error {
	if p.rt != nil {
		return nil
	}
	start := time.Now()
	wasm, err := Module()
	if err != nil {
		return err
	}
	cfg := wazero.NewRuntimeConfig().
		WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
		WithMemoryLimitPages(memoryPages).WithCloseOnContextDone(true)
	if p.cfg.CacheDir != "" {
		if p.cache == nil {
			if c, err := wazero.NewCompilationCacheWithDir(p.cfg.CacheDir); err == nil {
				p.cache = c
			}
		}
		if p.cache != nil {
			cfg = cfg.WithCompilationCache(p.cache)
		}
	}
	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		rt.Close(ctx)
		return fmt.Errorf("pgwasm: wasi: %w", err)
	}
	compiled, err := rt.CompileModule(ctx, wasm)
	if err != nil {
		rt.Close(ctx)
		return fmt.Errorf("pgwasm: compile: %w", err)
	}
	p.rt, p.compiled = rt, compiled
	p.stats.Compiles++
	p.stats.Compile = time.Since(start)
	return nil
}

// Module is the WebAssembly module, decompressed and checked against its SHA-256.
func Module() ([]byte, error) {
	r, err := xz.NewReader(bytes.NewReader(moduleXZ))
	if err != nil {
		return nil, fmt.Errorf("pgwasm: module: %w", err)
	}
	wasm, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("pgwasm: module: %w", err)
	}
	sum := sha256.Sum256(wasm)
	if got := hex.EncodeToString(sum[:]); got != ModuleSum() {
		return nil, fmt.Errorf("pgwasm: module is %s, not the committed %s", got, ModuleSum())
	}
	return wasm, nil
}
