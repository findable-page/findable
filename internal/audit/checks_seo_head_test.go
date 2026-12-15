package audit

import "testing"

func TestBlocksZoomDirectiveValues(t *testing.T) {
	for _, tc := range []struct {
		viewport string
		blocked  bool
	}{
		{"width=device-width,user-scalable=no", true},
		{"user-scalable=0", true},
		{"maximum-scale=1.5", true},
		{"user-scalable=nope", false},
		{"user-scalable=0.5", false},
		{"maximum-scale=1.5px", false},
		{"width=device-width,maximum-scale=2", false},
	} {
		if got := blocksZoom(tc.viewport); got != tc.blocked {
			t.Errorf("blocksZoom(%q) = %v, want %v", tc.viewport, got, tc.blocked)
		}
	}
}
