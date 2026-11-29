// Command all links the runtime and the whole grammar catalog, for the binary-size table.
package main

import (
	"fmt"
	"os"

	ts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func main() {
	n := 0
	for _, e := range grammars.AllLanguages() {
		if len(os.Args) > 1 && e.Name == os.Args[1] {
			t, _ := ts.NewParser(e.Language()).Parse([]byte(os.Args[0]))
			fmt.Println(t.RootNode().SExpr(e.Language()))
		}
		n++
	}
	fmt.Println(n, "languages")
}
