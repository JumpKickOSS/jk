// Command properties links the grammars jk links today and properties, for the binary-size table.
package main

import (
	"fmt"

	"github.com/odvcencio/gotreesitter/grammars/java"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	extra "github.com/odvcencio/gotreesitter/grammars/properties"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
)

func main() {
	fmt.Println(java.Language() != nil, javascript.Language() != nil, tsx.Language() != nil, typescript.Language() != nil)
	fmt.Println(extra.Language() != nil)
}
