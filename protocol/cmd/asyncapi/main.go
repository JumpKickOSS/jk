// Command asyncapi writes protocol/asyncapi.json, the AsyncAPI 3 document generated over the
// protocol's method registry and schemas, and protocol/schema/graph-fragment.schema.json, the
// protocol's copy of internal/graph's fragment schema. Run from the repository root:
//
//	go run ./protocol/cmd/asyncapi
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

func main() {
	out := flag.String("o", filepath.Join("protocol", protocol.AsyncAPIFile), "output file")
	fragment := flag.String("fragment", filepath.Join("protocol", "schema", protocol.FragmentSchemaFile), "where the fragment schema copy goes (empty: not written)")
	flag.Parse()
	if *fragment != "" {
		// First: the AsyncAPI document embeds the schemas as the package was built, so a stale
		// copy needs this run and then one more.
		if err := os.WriteFile(*fragment, graph.FragmentSchema(), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "asyncapi:", err)
			os.Exit(1)
		}
	}
	doc, err := protocol.AsyncAPI()
	if err != nil {
		fmt.Fprintln(os.Stderr, "asyncapi:", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, doc, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "asyncapi:", err)
		os.Exit(1)
	}
}
