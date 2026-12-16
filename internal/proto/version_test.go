package proto

import "testing"

func TestAtLeast(t *testing.T) {
	for _, c := range []struct {
		v, min string
		want   bool
	}{{"2.18.0", "2.18.0", true}, {"2.18.1", "2.18.0", true}, {"2.17.9", "2.18.0", false}, {"2.20", "2.18.0", true}, {"", "2.18.0", false}, {"10.0.0", "2.18.0", true}} {
		if got := AtLeast(c.v, c.min); got != c.want {
			t.Errorf("AtLeast(%q, %q) = %v", c.v, c.min, got)
		}
	}
}
