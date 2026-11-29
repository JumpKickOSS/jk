package tools

import (
	"context"
	"testing"
)

// fakeExporter is a lifecycle backend that also exports.
type fakeExporter struct{ fakeLifecycle }

func (fakeExporter) Export(context.Context, ExportAsk) (ExportAnswer, error) {
	return ExportAnswer{}, nil
}

// export is listed only when the lifecycle backend exports and a loaded pack serves it.
func TestExportListedOnlyWhenAPackExports(t *testing.T) {
	cases := []struct {
		name string
		l    Lifecycle
		want bool
	}{
		{"no lifecycle backend", nil, false},
		{"a backend that cannot export", fakeLifecycle{map[string]bool{"export": true}}, false},
		{"no pack serves project/export", fakeExporter{fakeLifecycle{map[string]bool{"import": true}}}, false},
		{"a pack exports", fakeExporter{fakeLifecycle{map[string]bool{"export": true}}}, true},
	}
	for _, tc := range cases {
		got := false
		for _, tl := range New(Backends{Lifecycle: tc.l}).Tools() {
			got = got || tl.Spec().Name == "export"
		}
		if got != tc.want {
			t.Errorf("%s: export listed %v, want %v", tc.name, got, tc.want)
		}
	}
}
