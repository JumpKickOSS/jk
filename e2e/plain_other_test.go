//go:build !windows

package e2e

import "testing"

// plain is e as a person's plain terminal runs it; off Windows there is no other kind.
func plain(t *testing.T, e *env) (*env, bool) {
	t.Helper()
	return e, false
}
