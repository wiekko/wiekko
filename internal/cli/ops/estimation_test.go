package ops

import "testing"

// TestCheckEstimation covers the estimation values DF-12 accepts per
// estimation mode: the ones the web form offers, empty to clear.
func TestCheckEstimation(t *testing.T) {
	for _, c := range []struct {
		mode, in, want string
		ok             bool
	}{
		{"story_points", "8", "8", true},
		{"story_points", " 13 ", "13", true},
		{"story_points", "4", "", false},
		{"story_points", "M", "", false},
		{"tshirt_sizes", "xl", "XL", true},
		{"tshirt_sizes", "XXXL", "", false},
		{"hours", "04:30", "04:30", true},
		{"hours", "1200:05", "1200:05", true},
		{"hours", "4h", "", false},
		{"hours", "04:75", "", false},
		{"disabled", "3", "", false},
		{"disabled", "", "", true},
		{"hours", "  ", "", true},
	} {
		got, err := checkEstimation(c.mode, c.in)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("checkEstimation(%q, %q) = %q, %v; want %q, ok %v", c.mode, c.in, got, err, c.want, c.ok)
		}
	}
}
