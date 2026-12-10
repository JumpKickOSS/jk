package proc

import "testing"

func TestParseMemorySize(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
		bad  bool
	}{
		{in: "1073741824", want: 1 << 30},
		{in: "800MiB", want: 800 << 20},
		{in: "1.5GiB", want: 3 << 29},
		{in: " 2GB ", want: 2e9},
		{in: "512mib", want: 512 << 20},
		{in: "32MiB", bad: true}, // below 64 MiB
		{in: "lots", bad: true},
		{in: "-1GiB", bad: true},
		{in: "", bad: true},
	} {
		got, err := ParseMemorySize(tc.in)
		if (err != nil) != tc.bad || !tc.bad && got != tc.want {
			t.Errorf("%q: %d, %v; want %d (bad %v)", tc.in, got, err, tc.want, tc.bad)
		}
	}
}
