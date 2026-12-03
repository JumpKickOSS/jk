// Command jk-manifest-rewrite rewrites jk.toml files from the Java implementation's flat format
// into jkd's: the top level keeps what every language has, and the JVM settings move under [java]
// (group, java = 25 as [java] version = 25, [dependencies] as [java.dependencies], the JVM halves
// of [test] and [publish] as [java.test] and [java.publish]; docs/manifest.md has the whole
// mapping). Comments, ordering and formatting are kept; a file already in the new format is left
// alone.
//
//	jk-manifest-rewrite [--check] [path ...]
//
// A path is a jk.toml file or a directory: a directory's jk.toml and every member its [workspace]
// lists, and its jk-guards.toml, whose starter guard packs (cc.jumpkick.guards:library and the
// others the Java pack ships) move to the pack's version. With no path, the current directory. --check writes nothing, lists the files that would
// change and exits 1 when there are any. A file the rewrite cannot express without changing its
// meaning is refused (exit 2) and, for a workspace, nothing is written. A key the new format has no
// place for ([env] strict) is left out, and a "note: <file>: …" line says so and why.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"jumpkick.build/jk/packs/java/manifest"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(argv []string) int {
	fs := flag.NewFlagSet("jk-manifest-rewrite", flag.ContinueOnError)
	check := fs.Bool("check", false, "write nothing; list the files that would change and exit 1 if any would")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: jk-manifest-rewrite [--check] [path ...]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	paths := fs.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	var changed, notes []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "jk-manifest-rewrite:", err)
			return 2
		}
		// What a rewrite leaves out, read before anything is written.
		files := []string{p}
		if info.IsDir() {
			files, _ = manifest.WorkspaceFiles(p)
		}
		for _, f := range files {
			if src, err := os.ReadFile(f); err == nil {
				for _, n := range manifest.Notes(src) {
					notes = append(notes, "note: "+filepath.Clean(f)+": "+n)
				}
			}
		}
		if info.IsDir() {
			c, err := manifest.RewriteWorkspace(p, !*check)
			if err != nil {
				fmt.Fprintln(os.Stderr, "jk-manifest-rewrite:", err)
				return 2
			}
			changed = append(changed, c...)
			continue
		}
		c, err := manifest.RewriteFile(p, !*check)
		if err != nil {
			fmt.Fprintln(os.Stderr, "jk-manifest-rewrite:", err)
			return 2
		}
		if c {
			changed = append(changed, filepath.Clean(p))
		}
	}
	verb := "rewrote"
	if *check {
		verb = "would rewrite"
	}
	for _, f := range changed {
		fmt.Println(verb, f)
	}
	for _, n := range notes {
		fmt.Println(n)
	}
	if *check && len(changed) > 0 {
		return 1
	}
	return 0
}
