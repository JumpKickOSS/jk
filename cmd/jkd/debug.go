package main

import (
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"path/filepath"
	"runtime/metrics"
	runpprof "runtime/pprof"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/httpapi"
	"jumpkick.build/jk/internal/transport"
)

// Opt-in diagnostics for measuring the daemon's own memory and CPU, read from the environment so a
// daemon a client spawns inherits them. Neither is on by default; neither changes behaviour.
//
//	JKD_PPROF=127.0.0.1:6060   serve net/http/pprof (/debug/pprof/) on that loopback address, to a
//	                           request that carries the daemon's HTTP token (Authorization: Bearer,
//	                           or ?token=): any local process can reach loopback, and a profile
//	                           holds the daemon's command line and memory
//	JKD_HEAP_PEAKS=<dir>       write a heap profile to <dir> each time the heap reaches a new high
//	                           (15 % over the last one written, from 32 MiB; after the heap falls
//	                           to a third of that, over twice the new level), named
//	                           heap-<n>-<MiB>.pb.gz, so the profile nearest each peak is on disk
//	JKD_CPU_PROFILE=<dir>      profile the CPU for the daemon's life, in files of 10 s each
//	                           (cpu-<n>.pb.gz), so the run being measured is in one or two
//	JKD_GRAPH_PARSE_BYTES=<n>  the source bytes the syntactic graph tier parses at once
//	                           (syntactic.ParseBytes), for measuring a first index
const (
	envPprof      = "JKD_PPROF"
	envHeapPeaks  = "JKD_HEAP_PEAKS"
	envParseBytes = "JKD_GRAPH_PARSE_BYTES"
	envCPUProfile = "JKD_CPU_PROFILE"
)

func startDiagnostics(log *slog.Logger, home string) {
	if v := os.Getenv(envParseBytes); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			syntactic.ParseBytes = n
			log.Info("graph parse bytes", "bytes", n)
		}
	}
	if addr := os.Getenv(envPprof); addr != "" {
		if err := servePprof(addr, home, log); err != nil {
			log.Warn("pprof", "addr", addr, "err", err)
		}
	}
	if dir := os.Getenv(envCPUProfile); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Warn("cpu profile", "dir", dir, "err", err)
		} else {
			go cpuProfiles(dir, log)
		}
	}
	if dir := os.Getenv(envHeapPeaks); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Warn("heap peaks", "dir", dir, "err", err)
		} else {
			go heapPeaks(dir, log)
		}
	}
}

func servePprof(addr, home string, log *slog.Logger) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("not a loopback address")
	}
	token, err := httpapi.LoadOrMintToken(transport.Paths(home).HTTPToken, transport.WriteOwnerOnly)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	log.Info("pprof", "addr", ln.Addr().String(), "auth", "the HTTP token (jk web prints it)")
	go func() { _ = http.Serve(ln, pprofHandler(token)) }()
	return nil
}

// pprofHandler serves net/http/pprof to requests carrying token (a Bearer header or ?token=).
func pprofHandler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.URL.Query().Get("token")
		if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
			got = strings.TrimSpace(h[7:])
		}
		if token == "" || subtle.ConstantTimeCompare([]byte(got), want) != 1 {
			http.Error(w, "jkd pprof: present the daemon's HTTP token (Authorization: Bearer <token>, or ?token=)", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// heapPeaks samples the heap's object bytes every 50 ms and writes a heap profile at each new high.
func heapPeaks(dir string, log *slog.Logger) {
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	var last uint64 = 32 << 20
	n := 0
	for range time.Tick(50 * time.Millisecond) {
		metrics.Read(sample)
		v := sample[0].Value.Uint64()
		if v < last/3 && last > 96<<20 {
			last = max(v*2, 32<<20) // the episode ended: profile the next one's highs too
		}
		if v < last+last*15/100 {
			continue
		}
		last = v
		n++
		p := filepath.Join(dir, fmt.Sprintf("heap-%03d-%dMiB.pb.gz", n, v>>20))
		f, err := os.Create(p)
		if err != nil {
			log.Warn("heap peaks", "err", err)
			return
		}
		_ = runpprof.Lookup("heap").WriteTo(f, 0)
		_ = f.Close()
	}
}

// cpuProfiles profiles the CPU into one file per 10 s, for as long as the daemon runs.
func cpuProfiles(dir string, log *slog.Logger) {
	for n := 1; ; n++ {
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("cpu-%03d.pb.gz", n)))
		if err != nil {
			log.Warn("cpu profile", "err", err)
			return
		}
		if err := runpprof.StartCPUProfile(f); err != nil {
			log.Warn("cpu profile", "err", err)
			_ = f.Close()
			return
		}
		time.Sleep(10 * time.Second)
		runpprof.StopCPUProfile()
		_ = f.Close()
	}
}
