package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func str(v any) string { s, _ := v.(string); return s }

func TestObservePrune(t *testing.T) {
	dir, logs := t.TempDir(), t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	store.OnlineFor = 5 * time.Minute
	s := &Server{Store: store, Events: NewEventLog(logs, store)}
	now := time.Now()
	s.Events.Add(func() []Event {
		return []Event{
			{TS: now.Add(-48 * time.Hour), Tok: "old", Label: "old", WS: "w1", Op: "read"},
			{TS: now.Add(-time.Minute), Tok: "a", Label: "a", WS: "w1", Op: "read"},
			{TS: now.Add(-time.Minute), Tok: "b", Label: "b", WS: "w2", Op: "read"},
		}
	})
	mux := http.NewServeMux()
	s.observeRoutes(mux)
	s.observeRoute(mux)
	s.monitorRoutes(mux)
	do := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	fates := func() map[string]string {
		_, out := do("GET", "/api/observe", "")
		m := map[string]string{}
		for _, x := range out["sessions"].([]any) {
			ss := x.(map[string]any)
			f := ss["fate"].(map[string]any)
			m[ss["tok"].(string)] = f["status"].(string) + "/" + str(f["why"])
		}
		return m
	}
	f := fates()
	if f["old"] != "archived/idle" || f["a"] != "active/" || f["b"] != "active/" {
		t.Fatalf("auto clear %v", f)
	}
	var aID string
	_, out := do("GET", "/api/observe", "")
	for _, x := range out["sessions"].([]any) {
		if ss := x.(map[string]any); ss["tok"] == "a" {
			aID = ss["id"].(string)
		}
	}
	do("POST", "/api/activity/hide", `{"keys":["obs:`+aID+`","ospace:w2"]}`)
	if f = fates(); f["a"] != "dismissed/obs" || f["b"] != "dismissed/ospace" {
		t.Fatalf("hide %v", f)
	}
	if _, out = do("GET", "/api/observe", ""); len(out["monitor"].(map[string]any)["hidden"].([]any)) != 1 {
		t.Fatalf("scopes %v", out["monitor"])
	}
	do("POST", "/api/activity/restore", `{"keys":["obs:`+aID+`","ospace:w2"]}`)
	if f = fates(); f["a"] != "active/" || f["b"] != "active/" {
		t.Fatalf("restore %v", f)
	}

	if c, _ := do("PUT", "/api/observe/settings", `{"hide_min":60,"retain_days":1}`); c != 400 {
		t.Fatal("retention under 3 days accepted")
	}
	stale := filepath.Join(logs, now.AddDate(0, 0, -10).Format("2006-01-02")+".jsonl")
	os.WriteFile(stale, []byte("{}\n"), 0o600)
	if c, out := do("PUT", "/api/observe/settings", `{"hide_min":60,"retain_days":3}`); c != 200 || out["pruned"].(float64) != 1 {
		t.Fatalf("settings %d %v", c, out)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale log kept")
	}
	if _, err := os.Stat(filepath.Join(logs, now.Format("2006-01-02")+".jsonl")); err != nil {
		t.Fatal("today's log pruned")
	}
	again, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m := again.Monitor(); m.ObsHideMin != 60 || m.ObsRetainDays != 3 {
		t.Fatalf("settings lost on restart %+v", m)
	}
}
