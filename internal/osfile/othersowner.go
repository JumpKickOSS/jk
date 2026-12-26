package osfile

// ForeignOwner is who owns path, for a message, when path belongs to neither this user, nor the
// system's administrator (root; Administrators and the system accounts on Windows), nor the owner
// of beside; "" when it does, or when no owner can be read. It is git's safe.directory rule for a
// file jk finds by climbing: beside is where the user chose to run jk, so a checkout that belongs
// to one other user whole (a container's bind mount) is taken as that choice, and a file someone
// else put above it is not. A link belongs to who made it and to who owns what it leads to: either
// one being foreign makes the path so.
func ForeignOwner(path, beside string) string { return foreignOwner(path, beside) }
