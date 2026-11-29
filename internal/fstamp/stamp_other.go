//go:build !linux && !darwin && !freebsd && !netbsd && !dragonfly && !windows

package fstamp

import "io/fs"

func platform(*Stamp, string, fs.FileInfo) {}
