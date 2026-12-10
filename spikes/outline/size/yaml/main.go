// Command yaml links the grammars jk links today and yaml, for the binary-size table.
package main

import (
	"fmt"

	"github.com/odvcencio/gotreesitter/grammars/java"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
	extra "github.com/odvcencio/gotreesitter/grammars/yaml"
)

func main() {
	fmt.Println(java.Language() != nil, javascript.Language() != nil, tsx.Language() != nil, typescript.Language() != nil)
	fmt.Println(extra.Language() != nil)
}
