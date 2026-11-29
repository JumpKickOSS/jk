// Command jk-gocacheprog is jk's helper for the go command: a GOCACHEPROG program backed by jk's
// content-addressed store.
//
//	GOCACHEPROG="jk-gocacheprog -dir /path/to/jk/cache/go -cas /path/to/jk/cache/cas" go build ./...
//
// -dir (or JK_GOCACHEPROG_DIR) holds the ActionID index (dir/index) and, unless -cas names jk's
// own CAS, the blobs (dir/cas). jkd runs the go command of Go pack actions with -cas pointed at
// the store its action cache uses, so both caches share every blob. -stats FILE appends one JSON
// line of counters (gets, hits, misses, puts, bytes) when the go command closes the program.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"jumpkick.build/jk/internal/gopack/cacheprog"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fs := flag.NewFlagSet("jk-gocacheprog", flag.ContinueOnError)
	dir := fs.String("dir", os.Getenv("JK_GOCACHEPROG_DIR"), "cache directory (CAS and index)")
	casDir := fs.String("cas", os.Getenv("JK_GOCACHEPROG_CAS"), "the CAS directory (default <dir>/cas)")
	stats := fs.String("stats", "", "append a JSON line of counters to this file on close")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "jk-gocacheprog: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *dir == "" {
		fmt.Fprintln(os.Stderr, "jk-gocacheprog: -dir or JK_GOCACHEPROG_DIR is required")
		return 2
	}
	srv, err := cacheprog.OpenWith(*dir, *casDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "jk-gocacheprog:", err)
		return 1
	}
	serr := srv.Serve(ctx, os.Stdin, os.Stdout)
	if *stats != "" {
		if f, err := os.OpenFile(*stats, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_ = json.NewEncoder(f).Encode(srv.Stats())
			f.Close()
		}
	}
	if serr != nil {
		fmt.Fprintln(os.Stderr, "jk-gocacheprog:", serr)
		return 1
	}
	return 0
}
