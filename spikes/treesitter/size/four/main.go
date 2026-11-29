// Command four links the runtime and the Java, Go, TypeScript and C# grammars,
// for the binary-size table.
package main

import (
	"fmt"
	"os"

	ts "github.com/odvcencio/gotreesitter"
	csharp "github.com/odvcencio/gotreesitter/grammars/c_sharp"
	golang "github.com/odvcencio/gotreesitter/grammars/go"
	"github.com/odvcencio/gotreesitter/grammars/java"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
)

func main() {
	for _, lang := range []*ts.Language{java.Language(), golang.Language(), typescript.Language(), csharp.Language()} {
		t, _ := ts.NewParser(lang).Parse([]byte(os.Args[0]))
		q, _ := ts.NewQuery("(identifier) @x", lang)
		fmt.Println(t.RootNode().SExpr(lang), q != nil)
	}
}
