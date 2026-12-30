package reorder

import "testing"

func TestMinMax(t *testing.T) {
	tests := []struct {
		name string
		free int
		want int
	}{
		{"empty", 0, 100},
		{"below the minimum", 19, 81},
		{"at the minimum", 20, 0},
		{"above the minimum", 60, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var p Policy = tablePolicy{tt.free: tt.want}
			if got := p.Quantity(tt.free); got != tt.want {
				t.Errorf("Quantity(%d) = %d, want %d", tt.free, got, tt.want)
			}
		})
	}
}
