package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pstoreSetup(t *testing.T) (*Server, string) {
	t.Helper()
	s, _ := remoteServer(t)
	secret, _, err := s.Store.AddAdminToken("aioa")
	if err != nil {
		t.Fatal(err)
	}
	return s, secret
}

func pstoreClock(t *testing.T, at time.Time) *time.Time {
	t.Helper()
	now := at
	old := pstoreNow
	pstoreNow = func() time.Time { return now }
	t.Cleanup(func() { pstoreNow = old })
	return &now
}

func pstoreKeys(t *testing.T, out map[string]any) string {
	t.Helper()
	recs, ok := out["records"].([]any)
	if !ok {
		t.Fatalf("records not a list: %v", out)
	}
	var keys []string
	for _, r := range recs {
		keys = append(keys, r.(map[string]any)["key"].(string))
	}
	return strings.Join(keys, ",")
}

func pstorePutBody(recs ...string) string {
	return `{"records":[` + strings.Join(recs, ",") + `]}`
}

func pstoreRec(key string, at int64) string {
	return fmt.Sprintf(`{"key":%q,"at":%d,"value":{"k":%q}}`, key, at, key)
}

const psBase = "/v1/admin/pstore/cloud-agent.runs"

func TestPstorePutGetList(t *testing.T) {
	s, adm := pstoreSetup(t)
	now := pstoreClock(t, time.UnixMilli(1_800_000_000_000))
	at := now.UnixMilli()
	w, out := adminDo(s, "PUT", psBase, adm, pstorePutBody(
		pstoreRec("run:1:sent", at-3000), pstoreRec("run:1:deliv", at-1000),
		pstoreRec("run:2:sent", at-2000), pstoreRec("job:9", at-1000)))
	if w.Code != 200 || out["ok"] != true || out["n"].(float64) != 4 {
		t.Fatal(w.Code, w.Body.String())
	}
	_, out = adminDo(s, "GET", psBase, adm, "")
	if got := pstoreKeys(t, out); got != "job:9,run:1:deliv,run:2:sent,run:1:sent" {
		t.Fatal("order", got)
	}
	_, out = adminDo(s, "GET", psBase+"?prefix=run:&since="+fmt.Sprint(at-2000), adm, "")
	if got := pstoreKeys(t, out); got != "run:1:deliv,run:2:sent" {
		t.Fatal("since+prefix", got)
	}
	_, out = adminDo(s, "GET", psBase+"?prefix=run:&limit=1", adm, "")
	if got := pstoreKeys(t, out); got != "run:1:deliv" {
		t.Fatal("limit", got)
	}
	w, out = adminDo(s, "GET", psBase+"?key=run:2:sent", adm, "")
	rec := out["record"].(map[string]any)
	if w.Code != 200 || rec["at"].(float64) != float64(at-2000) || rec["value"].(map[string]any)["k"] != "run:2:sent" {
		t.Fatal(w.Code, w.Body.String())
	}
	if w, out = adminDo(s, "GET", psBase+"?key=nope", adm, ""); w.Code != 404 || out["error"] != "not found" {
		t.Fatal(w.Code, w.Body.String())
	}
	// unknown namespace lists empty, never null
	if w, _ = adminDo(s, "GET", "/v1/admin/pstore/other", adm, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"records":[]`) {
		t.Fatal(w.Code, w.Body.String())
	}
	// same key overwrites
	adminDo(s, "PUT", psBase, adm, `{"records":[{"key":"job:9","at":`+fmt.Sprint(at)+`,"value":"v2"}]}`)
	_, out = adminDo(s, "GET", psBase+"?key=job:9", adm, "")
	if out["record"].(map[string]any)["value"] != "v2" {
		t.Fatal("overwrite", out)
	}
	_, out = adminDo(s, "GET", psBase, adm, "")
	if got := pstoreKeys(t, out); got != "job:9,run:1:deliv,run:2:sent,run:1:sent" {
		t.Fatal("after overwrite", got)
	}
}

func TestPstoreDelete(t *testing.T) {
	s, adm := pstoreSetup(t)
	at := time.Now().UnixMilli()
	adminDo(s, "PUT", psBase, adm, pstorePutBody(pstoreRec("a:1", at), pstoreRec("a:2", at), pstoreRec("b:1", at)))
	if w, out := adminDo(s, "DELETE", psBase+"?prefix=a:", adm, ""); w.Code != 200 || out["n"].(float64) != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w, out := adminDo(s, "DELETE", psBase+"?key=b:1", adm, ""); w.Code != 200 || out["n"].(float64) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, out := adminDo(s, "GET", psBase, adm, ""); pstoreKeys(t, out) != "" {
		t.Fatal("left", out)
	}
	if w, _ := adminDo(s, "DELETE", psBase+"?prefix=", adm, ""); w.Code != 400 {
		t.Fatal("empty prefix", w.Code)
	}
	if w, _ := adminDo(s, "DELETE", psBase, adm, ""); w.Code != 400 {
		t.Fatal("no selector", w.Code)
	}
}

func TestPstoreBadRequests(t *testing.T) {
	s, adm := pstoreSetup(t)
	at := time.Now().UnixMilli()
	ok := pstorePutBody(pstoreRec("k", at))
	big := `{"records":[{"key":"k","at":1,"value":"` + strings.Repeat("x", 64<<10) + `"}]}`
	for name, c := range map[string]struct{ path, body string }{
		"upper ns":     {"/v1/admin/pstore/Bad", ok},
		"dot ns":       {"/v1/admin/pstore/.x", ok},
		"long ns":      {"/v1/admin/pstore/" + strings.Repeat("a", 65), ok},
		"not json":     {psBase, "nope"},
		"no records":   {psBase, `{"records":[]}`},
		"empty key":    {psBase, `{"records":[{"key":"","at":1,"value":1}]}`},
		"long key":     {psBase, `{"records":[{"key":"` + strings.Repeat("k", 513) + `","at":1,"value":1}]}`},
		"negative at":  {psBase, `{"records":[{"key":"k","at":-1,"value":1}]}`},
		"negative rev": {psBase, `{"records":[{"key":"k","rev":-1,"value":1}]}`},
		"big value":    {psBase, big},
		"low ttl":      {psBase, `{"records":[{"key":"k","at":1}],"ttl_s":60}`},
		"high ttl":     {psBase, `{"records":[{"key":"k","at":1}],"ttl_s":7776001}`},
		"501 records":  {psBase, pstorePutBody(strings.Split(strings.Repeat(pstoreRec("k", at)+"\n", 501), "\n")[:501]...)},
	} {
		if w, out := adminDo(s, "PUT", c.path, adm, c.body); w.Code != 400 || out["error"] == nil {
			t.Fatal(name, w.Code, w.Body.String())
		}
	}
	for _, q := range []string{"?since=x", "?limit=0", "?limit=x"} {
		if w, _ := adminDo(s, "GET", psBase+q, adm, ""); w.Code != 400 {
			t.Fatal(q, w.Code)
		}
	}
	if w, _ := adminDo(s, "GET", "/v1/admin/pstore/Bad", adm, ""); w.Code != 400 {
		t.Fatal("get bad ns", w.Code)
	}
	// a 4 MiB body passes the remote limit; one over it does not
	recs := make([]string, 0, 500)
	for i := range 60 {
		recs = append(recs, fmt.Sprintf(`{"key":"k%d","at":%d,"value":"%s"}`, i, at, strings.Repeat("x", 60<<10)))
	}
	if w, _ := adminDo(s, "PUT", psBase, adm, pstorePutBody(recs...)); w.Code != 200 {
		t.Fatal("3.6 MiB body", w.Code, w.Body.String())
	}
	for i := 60; i < 80; i++ {
		recs = append(recs, fmt.Sprintf(`{"key":"k%d","at":%d,"value":"%s"}`, i, at, strings.Repeat("x", 60<<10)))
	}
	if w, _ := adminDo(s, "PUT", psBase, adm, pstorePutBody(recs...)); w.Code != 400 {
		t.Fatal("4.8 MiB body", w.Code)
	}
}

func TestPstoreTTL(t *testing.T) {
	s, adm := pstoreSetup(t)
	now := pstoreClock(t, time.UnixMilli(1_800_000_000_000))
	at := now.UnixMilli()
	adminDo(s, "PUT", psBase, adm, `{"ttl_s":3600,"records":[`+pstoreRec("old", at-1000)+`,`+pstoreRec("new", at)+`]}`)
	*now = now.Add(3600*time.Second - 500*time.Millisecond)
	if _, out := adminDo(s, "GET", psBase, adm, ""); pstoreKeys(t, out) != "new" {
		t.Fatal("expired listed", out)
	}
	if w, _ := adminDo(s, "GET", psBase+"?key=old", adm, ""); w.Code != 404 {
		t.Fatal("expired by key", w.Code)
	}
	// a PUT without ttl_s keeps the namespace's ttl
	adminDo(s, "PUT", psBase, adm, pstorePutBody(pstoreRec("x", now.UnixMilli())))
	*now = now.Add(3601 * time.Second)
	if _, out := adminDo(s, "GET", psBase, adm, ""); pstoreKeys(t, out) != "" {
		t.Fatal("ttl reset", out)
	}
}

func TestPstoreCaps(t *testing.T) {
	s, adm := pstoreSetup(t)
	oldN, oldB := pstoreMaxRecs, pstoreMaxBytes
	pstoreMaxRecs, pstoreMaxBytes = 3, 1000
	t.Cleanup(func() { pstoreMaxRecs, pstoreMaxBytes = oldN, oldB })
	at := time.Now().UnixMilli()
	adminDo(s, "PUT", psBase, adm, pstorePutBody(pstoreRec("a", at-4), pstoreRec("b", at-3), pstoreRec("c", at-2), pstoreRec("d", at-1)))
	if _, out := adminDo(s, "GET", psBase, adm, ""); pstoreKeys(t, out) != "d,c,b" {
		t.Fatal("count cap", out)
	}
	v := strings.Repeat("x", 600)
	adminDo(s, "PUT", psBase, adm, `{"records":[{"key":"big","at":`+fmt.Sprint(at)+`,"value":"`+v+`"}]}`)
	if _, out := adminDo(s, "GET", psBase, adm, ""); pstoreKeys(t, out) != "big,d,c" {
		t.Fatal("after big", out)
	}
	adminDo(s, "PUT", psBase, adm, `{"records":[{"key":"big2","at":`+fmt.Sprint(at+1)+`,"value":"`+v+`"}]}`)
	if _, out := adminDo(s, "GET", psBase, adm, ""); pstoreKeys(t, out) != "big2" {
		t.Fatal("byte cap", out)
	}
}

func TestPstorePersist(t *testing.T) {
	old := pstoreSaveDelay
	pstoreSaveDelay = 20 * time.Millisecond
	t.Cleanup(func() { pstoreSaveDelay = old })
	s, adm := pstoreSetup(t)
	at := time.Now().UnixMilli()
	adminDo(s, "PUT", psBase, adm, `{"ttl_s":86400,"records":[`+pstoreRec("a", at)+`,`+pstoreRec("b", at+1)+`]}`)
	path := filepath.Join(s.Store.DataDir(), "pstore", "cloud-agent.runs.json")
	deadline := time.Now().Add(2 * time.Second)
	var st os.FileInfo
	var err error
	for {
		if st, err = os.Stat(path); err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal("debounced save", err, st)
	}
	raw, _ := os.ReadFile(path)
	var f pstoreFile
	if json.Unmarshal(raw, &f) != nil || f.TTL != 86400 || len(f.Records) != 2 {
		t.Fatal("file", string(raw))
	}
	// a change flushed on shutdown, read back by a fresh server on the same data dir
	pstoreSaveDelay = time.Hour
	adminDo(s, "DELETE", psBase+"?key=a", adm, "")
	adminDo(s, "PUT", psBase, adm, pstorePutBody(pstoreRec("c", at+2)))
	s.FlushPstore()
	s2 := &Server{Store: s.Store, Tunnel: s.Tunnel}
	if _, out := adminDo(s2, "GET", psBase, adm, ""); pstoreKeys(t, out) != "c,b" {
		t.Fatal("reload", out)
	}
	s2.startPstore().mu.Lock()
	ttl := s2.pstore.ns["cloud-agent.runs"].ttl
	s2.pstore.mu.Unlock()
	if ttl != 86400 {
		t.Fatal("ttl not kept", ttl)
	}
}

func TestPstoreAuth(t *testing.T) {
	s, _ := pstoreSetup(t)
	body := pstorePutBody(pstoreRec("k", 1))
	// 5 failures from one IP stay under the lockout (429 from the 6th)
	for _, m := range []string{"GET", "PUT", "DELETE"} {
		if w, _ := adminDo(s, m, psBase+"?key=k", "", body); w.Code != 401 {
			t.Fatal(m, w.Code)
		}
	}
	if w, _ := adminDo(s, "PUT", psBase, "hxadm_wrong", body); w.Code != 401 {
		t.Fatal("wrong token", w.Code)
	}
	// watch rejects the same way
	if w, _ := adminDo(s, "GET", "/v1/admin/watch", "hxadm_wrong", ""); w.Code != 401 {
		t.Fatal("watch", w.Code)
	}
}
