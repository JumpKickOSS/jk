package devloop

import (
	"errors"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetExtendedTcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

const (
	tcpTableOwnerPIDListener = 3 // TCP_TABLE_OWNER_PID_LISTENER
	errInsufficientBuffer    = 122
)

// listeners reads the TCP listener table (IPv4 and IPv6, with each socket's owning pid) from
// GetExtendedTcpTable; with owners it names each pid's image.
func listeners(port int, owners bool) ([]listener, error) {
	var out []listener
	for _, af := range []uint32{windows.AF_INET, afInet6} {
		b, err := tcpTable(af)
		if err != nil {
			return nil, err
		}
		out = append(out, tcpTableListeners(b, af, port)...)
	}
	if owners {
		for i := range out {
			out[i].cmd = imageName(out[i].pid)
		}
	}
	return out, nil
}

func tcpTable(af uint32) ([]byte, error) {
	if err := procGetExtendedTcpTable.Find(); err != nil {
		return nil, err
	}
	size := uint32(4096)
	for range 5 {
		b := make([]byte, size)
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&size)), 0,
			uintptr(af), tcpTableOwnerPIDListener, 0)
		switch r {
		case 0:
			return b[:size], nil
		case errInsufficientBuffer:
			size += 1024 // the table may grow between the two calls
		default:
			return nil, windows.Errno(r)
		}
	}
	return nil, errors.New("GetExtendedTcpTable: the table kept growing")
}

func imageName(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:n]))
}
