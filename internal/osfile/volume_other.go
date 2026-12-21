//go:build !unix && !windows

package osfile

import "errors"

func volumeSpace(string) (Space, error) {
	return Space{}, errors.New("volume space: not supported here")
}
