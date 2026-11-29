package gograph

import "testing"

func TestPassArch(t *testing.T) {
	tests := []struct{ goos, host, want string }{
		{"plan9", "arm64", "amd64"},
		{"solaris", "arm64", "amd64"},
		{"plan9", "amd64", "amd64"},
		{"plan9", "arm", "arm"},
		{"freebsd", "arm64", "arm64"},
		{"darwin", "arm64", "arm64"},
		{"windows", "arm64", "arm64"},
		{"linux", "riscv64", "riscv64"},
		{"darwin", "riscv64", "amd64"},
	}
	for _, tc := range tests {
		if got := passArch(tc.goos, tc.host); got != tc.want {
			t.Errorf("passArch(%s, %s) = %s, want %s", tc.goos, tc.host, got, tc.want)
		}
	}
	for _, goos := range DefaultPlatforms {
		if goos != "linux" && passArchs[goos] == nil {
			t.Errorf("no architectures listed for %s", goos)
		}
	}
}
