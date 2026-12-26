// Command wiretypes writes web/src/protocol/wire.ts from protocol/schema. Run it from the repository's root:
//
//	go run ./web/cmd/wiretypes
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"jumpkick.build/jk/protocol/schema"
	"jumpkick.build/jk/web/wiretypes"
)

func main() {
	out, err := wiretypes.Generate(schema.FS(), wiretypes.Roots)
	if err == nil {
		err = os.WriteFile(filepath.FromSlash(wiretypes.File), out, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
