package gopack

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"jumpkick.build/jk/protocol"
)

// go test and go run start the program they built and let the system answer, so jk refuses only what the
// system is known to answer no to. It starts, beside its own architecture's programs:
//
//   - 386 on amd64, where Linux, Windows and the BSDs run 32-bit programs (macOS has not since 10.15,
//     and Go builds none for it);
//   - arm on arm64: some processors run it and some do not, which only a try tells;
//   - amd64 on macOS for arm64, by Rosetta: whether it is installed only a try tells;
//   - amd64 and 386 on Windows for arm64, which emulates them;
//   - on Linux, whatever a registered interpreter runs (binfmt_misc: qemu-user).
//
// Where a try fails, go test's own error names the program that could not be started.

// binfmtDir is where Linux lists the interpreters it starts foreign programs with.
const binfmtDir = "/proc/sys/fs/binfmt_misc"

// runsHere reports whether the machine here may run a program built for target; binfmt is binfmtDir.
func runsHere(here, target protocol.Platform, binfmt string) bool {
	if target.OS != here.OS {
		return false
	}
	switch here.Arch + " runs " + target.Arch {
	case "amd64 runs 386":
		return here.OS != "darwin"
	case "arm64 runs arm":
		return here.OS != "darwin"
	case "arm64 runs amd64":
		if here.OS == "darwin" || here.OS == "windows" {
			return true
		}
	case "arm64 runs 386":
		if here.OS == "windows" {
			return true
		}
	}
	return target.Arch == here.Arch || here.OS == "linux" && interpreted(binfmt, target.Arch)
}

// interpreted reports whether an interpreter registered in dir takes a Linux program of arch. A
// registration that cannot be read may be one that does: the try tells.
func interpreted(dir, arch string) bool {
	head := elfHead(arch)
	if head == nil {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	for _, e := range entries {
		if e.Name() == "register" || e.Name() == "status" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return true
		}
		if takes(string(b), head) {
			return true
		}
	}
	return false
}

// takes reports whether the binfmt_misc entry text ("enabled", then "offset 0", "magic <hex>" and
// "mask <hex>" lines) is of a program that begins with head.
func takes(text string, head []byte) bool {
	if !strings.HasPrefix(text, "enabled") {
		return false
	}
	field := func(name string) string {
		for l := range strings.Lines(text) {
			if v, ok := strings.CutPrefix(l, name+" "); ok {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	offset, err := strconv.Atoi(field("offset"))
	if err != nil {
		return false // by a file name's extension
	}
	magic, err := hex.DecodeString(field("magic"))
	if err != nil || len(magic) == 0 || offset < 0 || offset+len(magic) > len(head) {
		return false
	}
	mask, err := hex.DecodeString(field("mask"))
	if err != nil {
		return false
	}
	for i, m := range magic {
		keep := byte(0xff)
		if i < len(mask) {
			keep = mask[i]
		}
		if (head[offset+i]^m)&keep != 0 {
			return false
		}
	}
	return true
}

// elfHead is how a Linux program of arch begins, through its machine: nil for one not known.
func elfHead(arch string) []byte {
	m, ok := map[string]struct {
		machine uint16
		bits    byte // 32 or 64
		big     bool
	}{
		"386": {3, 32, false}, "amd64": {62, 64, false}, "arm": {40, 32, false}, "arm64": {183, 64, false},
		"loong64": {258, 64, false}, "riscv64": {243, 64, false}, "s390x": {22, 64, true},
		"ppc64": {21, 64, true}, "ppc64le": {21, 64, false}, "mips": {8, 32, true}, "mipsle": {8, 32, false},
		"mips64": {8, 64, true}, "mips64le": {8, 64, false},
	}[arch]
	if !ok {
		return nil
	}
	h := make([]byte, 20)
	copy(h, "\x7fELF")
	h[4], h[5], h[6] = m.bits/32, 1, 1 // class, byte order, version
	var order binary.ByteOrder = binary.LittleEndian
	if m.big {
		h[5], order = 2, binary.BigEndian
	}
	order.PutUint16(h[16:], 2) // an executable
	order.PutUint16(h[18:], m.machine)
	return h
}
