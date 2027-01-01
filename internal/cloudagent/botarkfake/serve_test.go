package botarkfake

import (
	"net/http"
	"os"
	"testing"
)

// TestServe runs the fake on FAKE_BOTARK_ADDR for a manual smoke run; it is
// skipped otherwise.
func TestServe(t *testing.T) {
	addr := os.Getenv("FAKE_BOTARK_ADDR")
	if addr == "" {
		t.Skip("set FAKE_BOTARK_ADDR to serve")
	}
	f := New(os.Getenv("FAKE_BOTARK_TOKEN"))
	t.Fatal(http.ListenAndServe(addr, f))
}
