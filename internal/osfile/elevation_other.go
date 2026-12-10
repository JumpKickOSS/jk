//go:build !windows

package osfile

// FollowsOnlyAdminJunctions is false outside Windows: no redirection trust policy refuses a link.
func FollowsOnlyAdminJunctions() bool { return false }

// UntrustedJunction is false outside Windows.
func UntrustedJunction(error) bool { return false }

// ElevatedOwner is "" outside Windows: POSIX has no split-token UAC elevation.
func ElevatedOwner(string) string { return "" }

// RedirectionTrustEnforced is false outside Windows.
func RedirectionTrustEnforced() bool { return false }
