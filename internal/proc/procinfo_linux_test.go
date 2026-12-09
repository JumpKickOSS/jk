package proc

import (
	"syscall"
	"testing"
)

// A process its parent reaps between ProcessAlive's two probes (the signal answers, then the stat
// is gone) is gone, not alive; one that still answers stays alive, and a zombie is gone.
func TestProcessAliveWhenReapedBetweenProbes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		signals []error // what each signal probe answers, in order
		stat    string  // "" for none
		want    bool
	}{
		{"running", []error{nil}, "S", true},
		{"a zombie", []error{nil}, "Z", false},
		{"reaped between the probes", []error{nil, syscall.ESRCH}, "", false},
		{"no stat but still answers", []error{nil, nil}, "", true},
		{"gone", []error{syscall.ESRCH}, "S", false},
		{"another user's", []error{syscall.EPERM}, "S", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := 0
			signal := func(int) error {
				err := tt.signals[min(n, len(tt.signals)-1)]
				n++
				return err
			}
			stat := func(int) ([]string, string, bool) {
				if tt.stat == "" {
					return nil, "", false
				}
				return []string{tt.stat}, tt.stat, true
			}
			if got := processAlive(4242, signal, stat); got != tt.want {
				t.Errorf("alive %v, want %v", got, tt.want)
			}
		})
	}
}
