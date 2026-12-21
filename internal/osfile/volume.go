package osfile

// Space is what a volume holds, as the user running jk sees it: Total its size, Free what this
// user may still write (not the blocks a file system keeps back for its administrator, and less
// when a quota binds).
type Space struct {
	Total int64
	Free  int64
}

// VolumeSpace reads the size and free space of the volume holding path: statfs on Unix (macOS
// included), GetDiskFreeSpaceEx on Windows. In a container it is the file system the path is on
// (an overlay's upper layer, a mounted volume); on a network home, what the server reports.
func VolumeSpace(path string) (Space, error) { return volumeSpace(path) }
