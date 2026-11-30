package server

import "testing"

func TestNewerVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v2.8.0", "hxoad/2.7.0", true},
		{"v2.7.0", "hxoad/2.7.0", false},
		{"v2.6.10", "hxoad/2.7.0", false},
		{"v2.10.0", "hxoad/2.9.9", true},
		{"hxoad/3.0", "v2.99.1", true},
	}
	for _, c := range cases {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("newerVersion(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestExecStagedIgnoresMissingOrBroken(t *testing.T) {
	dir := t.TempDir()
	ExecStaged(dir) // nothing staged: must return
}
