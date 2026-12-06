// Command jktree-form puts copies of trees the Java-only jk builds into this jk's jk.toml format
// in place (package jktree): the agent bench (e2e/agentbench/run) runs it over each sandbox of its
// corpus. Test-only: never shipped.
//
//	jktree-form dir ...
//
// Each dir's jk.toml and every member its [workspace] lists are rewritten; a file the rewrite
// cannot express without changing its meaning is refused (exit 2) and, for that workspace, nothing
// is written.
package main

import (
	"fmt"
	"os"

	"jumpkick.build/jk/e2e/jktree"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: jktree-form dir ...")
		os.Exit(2)
	}
	for _, dir := range os.Args[1:] {
		changed, err := jktree.RewriteWorkspace(dir, true)
		if err != nil {
			fmt.Fprintln(os.Stderr, "jktree-form:", err)
			os.Exit(2)
		}
		for _, f := range changed {
			fmt.Println("rewrote", f)
		}
	}
}
