//go:build !unix && !windows

package graph

import "os"

// mapFile reads the file where no mapping is wired up (neither Unix nor Windows).
func mapFile(path string) (data []byte, release func(), err error) {
	data, err = os.ReadFile(path)
	return data, nil, err
}

func dropResident([]byte) {}
