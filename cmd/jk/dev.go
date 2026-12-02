package main

import (
	"context"
	"encoding/json"
	"strconv"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/devloop"
	"jumpkick.build/jk/protocol"
)

// jk dev: a dev session in jkd (internal/devloop): build, start the [dev.sidecars] and the program
// jk run would start, and on every change rebuild and restart it when the build succeeds. Ctrl-C
// (or this client going away, or jkd stopping) stops the program and every sidecar, with
// everything they started. The session is a job: jk status lists it, and another client can attach.
func (c *client) devCommand() *args.Command {
	cmd := c.jobCommand(protocol.VerbDev, "Dev", "Run the program with its [dev.sidecars]; rebuild and restart it on every change")
	cmd.Params = []args.Param{{Name: "ARGS", Help: "Arguments for the program", Arity: args.ZeroOrMore}}
	cmd.Options = append(cmd.Options,
		args.Value("<MS>", "Quiet time after a change before rebuilding (default 150)", "--debounce-ms").Validate(func(v string) string {
			if n, err := strconv.Atoi(v); err != nil || n < 0 || n > 60000 {
				return "--debounce-ms takes 0 to 60000"
			}
			return ""
		}),
		args.Flag("Run the program alone, without the [dev.sidecars]", "-T", "--no-sidecars"))
	cmd.Run = func(ctx context.Context, inv *args.Invocation) int {
		return c.runJob(ctx, inv, protocol.VerbDev, "Dev")
	}
	return cmd
}

// devArgs is job/submit.args of a dev session.
func devArgs(inv *args.Invocation) json.RawMessage {
	r := devloop.Request{Args: inv.Positionals(), NoSidecars: inv.IsSet("no-sidecars")}
	if v, ok := inv.Value("debounce-ms"); ok {
		r.DebounceMs, _ = strconv.Atoi(v)
		if r.DebounceMs == 0 {
			r.DebounceMs = 1
		}
	}
	b, _ := json.Marshal(r)
	return b
}
