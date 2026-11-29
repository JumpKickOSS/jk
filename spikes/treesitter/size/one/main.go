// Command one links the runtime and the Java grammar, for the binary-size table.
package main

import (
	"fmt"
	"os"

	ts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/java"
)

func main() {
	lang := java.Language()
	t, _ := ts.NewParser(lang).Parse([]byte(os.Args[0]))
	q, _ := ts.NewQuery("(identifier) @x", lang)
	fmt.Println(t.RootNode().SExpr(lang), q != nil)
}
