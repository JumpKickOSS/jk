package toolchain

import (
	"io"

	"github.com/ulikunitz/xz"
)

// XZ decodes an xz stream (the compression of .tar.xz archives, which some toolchain vendors ship
// exclusively). Every Service has it unless Config.Decoders names another "xz".
func XZ(r io.Reader) (io.Reader, error) { return xz.NewReader(r) }
