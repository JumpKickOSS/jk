// Command hcl links the grammars jk links today and hcl, for the binary-size table.
package main

import (
	"fmt"

	extra "github.com/odvcencio/gotreesitter/grammars/hcl"
	"github.com/odvcencio/gotreesitter/grammars/java"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
)

func main() {
	fmt.Println(java.Language() != nil, javascript.Language() != nil, tsx.Language() != nil, typescript.Language() != nil)
	fmt.Println(extra.Language() != nil)
}
