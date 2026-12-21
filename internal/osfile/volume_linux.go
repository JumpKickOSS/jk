package osfile

import "golang.org/x/sys/unix"

func volumeSpace(path string) (Space, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return Space{}, err
	}
	// Linux counts Blocks and Bavail in fragments (Frsize), which df uses; Bsize is the preferred
	// I/O size and may differ. Bavail is what an unprivileged writer may use.
	fs := st.Frsize
	if fs <= 0 {
		fs = st.Bsize
	}
	return Space{Total: int64(st.Blocks) * fs, Free: int64(st.Bavail) * fs}, nil
}
