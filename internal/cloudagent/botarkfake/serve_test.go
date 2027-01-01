package botarkfake

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// TestServe runs the fake on FAKE_BOTARK_ADDR for a manual smoke run; it is
// skipped otherwise. FAKE_BOTARK_STEP (a duration) steps replies on a timer.
func TestServe(t *testing.T) {
	addr := os.Getenv("FAKE_BOTARK_ADDR")
	if addr == "" {
		t.Skip("set FAKE_BOTARK_ADDR to serve")
	}
	f := New(os.Getenv("FAKE_BOTARK_TOKEN"))
	f.AutoStep, _ = time.ParseDuration(os.Getenv("FAKE_BOTARK_STEP"))
	f.Quota = map[string]any{"acc1": map[string]any{"dailyUsed": 1880.0, "dailyLimit": 2000.0, "poolUsed": 9.4e6, "poolLimit": 1.2e7}}
	f.QuotaPerReply = 40
	f.Start()
	t.Fatal(http.ListenAndServe(addr, f))
}

func TestKnobs(t *testing.T) {
	f := New("k")
	for _, c := range []struct {
		method, path string
		code         int
	}{{"POST", "/_fake/nope", 404}, {"GET", "/_fake/step", 405}, {"POST", "/_fake/groups", 200}} {
		w := httptest.NewRecorder()
		f.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		if w.Code != c.code || c.code == 404 && !strings.Contains(w.Body.String(), "groups") {
			t.Fatal(c, w.Code, w.Body.String())
		}
	}
	if len(f.Groups) != 2 || f.bot("dot1")["groupId"] != "grp_priv" {
		t.Fatal(f.Groups, f.Bots)
	}
}
