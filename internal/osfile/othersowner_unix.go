//go:build unix

package osfile

import (
	"os"
	"os/user"
	"strconv"
	"syscall"
)

func foreignOwner(path, beside string) string {
	return foreignUID(os.Geteuid(), uidOf(os.Lstat(path)), uidOf(os.Stat(path)), uidOf(os.Stat(beside)))
}

// foreignUID names the first of a path's owners (link and target) that is not me, root or beside's
// owner; -1 is an owner nothing could read.
func foreignUID(me, link, target, beside int) string {
	for _, uid := range []int{link, target} {
		if uid < 0 || uid == me || uid == 0 || uid == beside {
			continue
		}
		id := strconv.Itoa(uid)
		if u, err := user.LookupId(id); err == nil && u.Username != "" {
			return u.Username
		}
		return "uid " + id
	}
	return ""
}

func uidOf(fi os.FileInfo, err error) int {
	if err != nil {
		return -1
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return -1
	}
	return int(st.Uid)
}
