//go:build windows

package osfile

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

// refusedAsHeld: Windows refuses to rename a directory a process holds a file under with access
// denied (or a sharing violation, for the directory's own handle).
func refusedAsHeld(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

var (
	rstrtmgr            = windows.NewLazySystemDLL("rstrtmgr.dll")
	rmStartSession      = rstrtmgr.NewProc("RmStartSession")
	rmRegisterResources = rstrtmgr.NewProc("RmRegisterResources")
	rmGetList           = rstrtmgr.NewProc("RmGetList")
	rmEndSession        = rstrtmgr.NewProc("RmEndSession")
)

// rmProcessInfo is RM_PROCESS_INFO.
type rmProcessInfo struct {
	PID         uint32
	Start       windows.Filetime
	AppName     [256]uint16 // CCH_RM_MAX_APP_NAME+1
	ServiceName [64]uint16  // CCH_RM_MAX_SVC_NAME+1
	AppType     uint32
	AppStatus   uint32
	TSSessionID uint32
	Restartable int32
}

const errorMoreData = 234

// rmBatch is how many files one RmRegisterResources call names.
const rmBatch = 512

func holders(dir string) []Holder {
	var files []*uint16
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if len(files) >= maxHolderFiles {
			return filepath.SkipAll
		}
		if u, err := windows.UTF16PtrFromString(fixLong(p)); err == nil {
			files = append(files, u)
		}
		return nil
	})
	if len(files) == 0 || rstrtmgr.Load() != nil {
		return nil
	}
	var session uint32
	var key [33]uint16 // CCH_RM_SESSION_KEY+1
	if r, _, _ := rmStartSession.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0]))); r != 0 {
		return nil
	}
	defer rmEndSession.Call(uintptr(session))
	for batch := range slices.Chunk(files, rmBatch) {
		if r, _, _ := rmRegisterResources.Call(uintptr(session), uintptr(len(batch)), uintptr(unsafe.Pointer(&batch[0])), 0, 0, 0, 0); r != 0 {
			return nil
		}
	}
	var infos []rmProcessInfo
	for range 3 {
		var needed, n uint32
		var reasons uint32
		var p uintptr
		if len(infos) > 0 {
			n = uint32(len(infos))
			p = uintptr(unsafe.Pointer(&infos[0]))
		}
		r, _, _ := rmGetList.Call(uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&n)), p, uintptr(unsafe.Pointer(&reasons)))
		if r == 0 {
			infos = infos[:n]
			break
		}
		if r != errorMoreData {
			return nil
		}
		infos = make([]rmProcessInfo, needed+2)
	}
	var out []Holder
	for _, in := range infos {
		h := Holder{PID: int(in.PID), Name: exeName(in.PID)}
		if h.Name == "" {
			h.Name = windows.UTF16ToString(in.AppName[:])
		}
		if !slices.ContainsFunc(out, func(o Holder) bool { return o.PID == h.PID }) {
			out = append(out, h)
		}
	}
	return out
}

// exeName is pid's executable's base name, or "".
func exeName(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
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
