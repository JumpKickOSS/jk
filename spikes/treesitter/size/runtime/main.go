// Command runtime links the gotreesitter runtime with no grammar, for the binary-size table.
package main

import (
	"fmt"
	"os"

	ts "github.com/odvcencio/gotreesitter"
)

func main() {
	if len(os.Args) > 1 {
		lang, err := ts.LoadLanguage([]byte(os.Args[1]))
		if err != nil {
			fmt.Println(err)
			return
		}
		t, _ := ts.NewParser(lang).Parse([]byte(os.Args[1]))
		q, _ := ts.NewQuery("(x) @x", lang)
		fmt.Println(t.RootNode().SExpr(lang), q != nil)
	}
}
