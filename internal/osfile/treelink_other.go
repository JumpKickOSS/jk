//go:build !windows

package osfile

import "errors"

// readJunction: no junctions outside Windows.
func readJunction(string) (string, bool) { return "", false }

func makeJunction(string, string) error { return errors.ErrUnsupported }
