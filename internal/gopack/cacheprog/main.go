package cacheprog

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
)

// Command is the jk sub-command that is the helper: `jk gocacheprog …` is a GOCACHEPROG program
// backed by jk's content-addressed store.
//
//	GOCACHEPROG="jk gocacheprog -dir /path/to/jk/cache/go -cas /path/to/jk/cache/cas" go build ./...
//
// -dir (or JK_GOCACHEPROG_DIR) holds the ActionID index (dir/index) and, unless -cas names jk's
// own CAS, the blobs (dir/cas). jkd runs the go command of Go pack actions with -cas pointed at
// the store its action cache uses, so both caches share every blob. -stats FILE appends one JSON
// line of counters (gets, hits, misses, puts, bytes) when the go command closes the program.
const Command = "gocacheprog"

// Main is `jk gocacheprog` with args, the arguments after the sub-command, serving the go command
// on stdin and stdout until it closes the program; its exit code.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fs := flag.NewFlagSet("jk "+Command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", os.Getenv("JK_GOCACHEPROG_DIR"), "cache directory (CAS and index)")
	casDir := fs.String("cas", os.Getenv("JK_GOCACHEPROG_CAS"), "the CAS directory (default <dir>/cas)")
	stats := fs.String("stats", "", "append a JSON line of counters to this file on close")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	say := func(a ...any) { fmt.Fprintln(stderr, append([]any{"jk " + Command + ":"}, a...)...) }
	if fs.NArg() > 0 {
		say(fmt.Sprintf("unexpected argument %q", fs.Arg(0)))
		return 2
	}
	if *dir == "" {
		say("-dir or JK_GOCACHEPROG_DIR is required")
		return 2
	}
	srv, err := OpenWith(*dir, *casDir)
	if err != nil {
		say(err)
		return 1
	}
	serr := srv.Serve(ctx, stdin, stdout)
	RecordWritten(*dir, srv.Store.Written())
	if *stats != "" {
		if f, err := os.OpenFile(*stats, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_ = json.NewEncoder(f).Encode(srv.Stats())
			f.Close()
		}
	}
	if serr != nil {
		say(serr)
		return 1
	}
	return 0
}
