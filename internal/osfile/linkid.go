package osfile

import "io/fs"

// LinkID is a file's identity when it has more than one name (a hard link): a size count meets
// it once whichever name it walks first. ok is false for a file with one name, and on Windows,
// where jk never links.
type LinkID struct{ Dev, Ino uint64 }

// HardLinkID returns fi's LinkID when the file has other names.
func HardLinkID(fi fs.FileInfo) (LinkID, bool) { return hardLinkID(fi) }

// DiskBytes is the space fi's file takes on its volume: its allocated blocks on unix (a small
// file takes a whole block, a sparse one less than its size), its size elsewhere.
func DiskBytes(fi fs.FileInfo) int64 { return diskBytes(fi) }
