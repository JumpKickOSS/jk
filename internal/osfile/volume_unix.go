//go:build unix

package osfile

import "golang.org/x/sys/unix"

func volumeSpace(path string) (Space, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return Space{}, err
	}
	// Blocks is the volume's size as df gives it; Bavail what an unprivileged writer may use.
	bs := int64(st.Bsize) // its type differs between systems
	return Space{Total: int64(st.Blocks) * bs, Free: int64(st.Bavail) * bs}, nil
}
