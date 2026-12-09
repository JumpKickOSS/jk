package proc

import "testing"

func TestMachPagesAvailable(t *testing.T) {
	t.Parallel()
	const page = 16384
	tests := []struct {
		name  string
		pages MachPages
		want  int64
	}{
		// An M4 with 16 GiB building beside an editor and a browser (2026-11-28): the kernel said
		// 61% free (kern.memorystatus_level); free, speculative and purgeable alone said 2.06 GiB,
		// which left a new worker 64 MiB after the 2 GiB reserve, one slot and no warm workers.
		{"busy 16 GiB mac", MachPages{Free: 125667, Speculative: 7824, Purgeable: 1262, External: 253046}, 387799 * page},
		{"nothing cached", MachPages{Free: 1000}, 1000 * page},
		{"zero", MachPages{}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.pages.Available(page); got != tc.want {
				t.Fatalf("Available %d, want %d", got, tc.want)
			}
		})
	}
}
