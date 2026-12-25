package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// HX-AIOA #1441: 永久 ns, rev, 按 rev 翻页, 按段, 一次取多条。

const psKeep = "/v1/admin/pstore/feed.keep"

// 键分段
func sk(parts ...string) string { return strings.Join(parts, "\x1f") }

func pstoreCaps(t *testing.T, n, b int) {
	t.Helper()
	oldN, oldB := pstoreMaxRecs, pstoreMaxBytes
	pstoreMaxRecs, pstoreMaxBytes = n, b
	t.Cleanup(func() { pstoreMaxRecs, pstoreMaxBytes = oldN, oldB })
}

func pstoreRevs(t *testing.T, out map[string]any) []int64 {
	t.Helper()
	raw, ok := out["revs"].([]any)
	if !ok {
		t.Fatalf("revs not a list: %v", out)
	}
	revs := make([]int64, len(raw))
	for i, v := range raw {
		revs[i] = int64(v.(float64))
	}
	return revs
}

// pjs 把字符串编成 JSON 字面量 (\u001f 要转义)
func pjs(v string) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func pstoreQ(v string) string { return strings.ReplaceAll(v, "\x1f", "%1F") }

func TestPstorePermanentKeeps(t *testing.T) {
	s, adm := pstoreSetup(t)
	pstoreCaps(t, 3, 1000)
	now := pstoreClock(t, time.UnixMilli(1_800_000_000_000))
	at := now.UnixMilli()
	w, out := adminDo(s, "PUT", psKeep, adm, `{"ttl_s":0,"records":[`+pstoreRec("a", at-9_000_000_000)+`,`+pstoreRec("b", at)+`]}`)
	if w.Code != 200 || len(pstoreRevs(t, out)) != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	// 过了最长 ttl 也不过期
	*now = now.Add(200 * 24 * time.Hour)
	if _, out = adminDo(s, "GET", psKeep, adm, ""); pstoreKeys(t, out) != "b,a" {
		t.Fatal("expired", out)
	}
	// 超条数上限: 整批拒, 一条都不写, 旧的不丢
	w, out = adminDo(s, "PUT", psKeep, adm, pstorePutBody(pstoreRec("c", at), pstoreRec("d", at)))
	if w.Code != 507 || out["error"] == nil {
		t.Fatal("over count", w.Code, w.Body.String())
	}
	if _, out = adminDo(s, "GET", psKeep, adm, ""); pstoreKeys(t, out) != "b,a" {
		t.Fatal("partial write", out)
	}
	// 覆盖已有键不算新增条数
	if w, _ = adminDo(s, "PUT", psKeep, adm, pstorePutBody(pstoreRec("a", at), pstoreRec("c", at))); w.Code != 200 {
		t.Fatal("overwrite in cap", w.Code, w.Body.String())
	}
	// 超字节上限同样整批拒
	big := strings.Repeat("x", 990)
	w, _ = adminDo(s, "PUT", psKeep, adm, `{"records":[{"key":"a","value":"`+big+`"}]}`)
	if w.Code != 507 {
		t.Fatal("over bytes", w.Code)
	}
	if _, out = adminDo(s, "GET", psKeep+"?key=a", adm, ""); out["record"].(map[string]any)["value"].(map[string]any)["k"] != "a" {
		t.Fatal("value replaced", out)
	}
	// 不带 ttl_s 的 PUT 不改永久; 非 0 ttl_s 回 409 且不写
	if w, _ = adminDo(s, "PUT", psKeep, adm, pstorePutBody(pstoreRec("b", at))); w.Code != 200 {
		t.Fatal("plain put", w.Code)
	}
	w, out = adminDo(s, "PUT", psKeep, adm, `{"ttl_s":3600,"records":[`+pstoreRec("z", at)+`]}`)
	if w.Code != 409 || out["error"] == nil {
		t.Fatal("409", w.Code, w.Body.String())
	}
	if w, _ = adminDo(s, "GET", psKeep+"?key=z", adm, ""); w.Code != 404 {
		t.Fatal("409 wrote", w.Code)
	}
	if w, _ = adminDo(s, "PUT", psKeep, adm, `{"ttl_s":0,"records":[`+pstoreRec("b", at)+`]}`); w.Code != 200 {
		t.Fatal("ttl 0 again", w.Code)
	}
	*now = now.Add(400 * 24 * time.Hour)
	if _, out = adminDo(s, "GET", psKeep, adm, ""); pstoreKeys(t, out) != "a,b,c" {
		t.Fatal("after all", out)
	}
	// 普通 ns 照旧按上限丢最旧的
	at = now.UnixMilli()
	adminDo(s, "PUT", psBase, adm, pstorePutBody(pstoreRec("a", at-4), pstoreRec("b", at-3), pstoreRec("c", at-2), pstoreRec("d", at-1)))
	if _, out = adminDo(s, "GET", psBase, adm, ""); pstoreKeys(t, out) != "d,c,b" {
		t.Fatal("non-permanent cap", out)
	}
}

func TestPstoreRev(t *testing.T) {
	s, adm := pstoreSetup(t)
	now := pstoreClock(t, time.UnixMilli(1_800_000_000_000))
	ms := now.UnixMilli()
	_, out := adminDo(s, "PUT", psKeep, adm, `{"ttl_s":0,"records":[{"key":"a","value":1},{"key":"b","value":2},{"key":"a","value":3}]}`)
	revs := pstoreRevs(t, out)
	if revs[0] != ms || revs[1] != ms+1 || revs[2] != ms+2 {
		t.Fatal("issued", revs)
	}
	// 不带 at 取现在
	_, out = adminDo(s, "GET", psKeep+"?key=a", adm, "")
	if rec := out["record"].(map[string]any); rec["at"].(float64) != float64(ms) || rec["rev"].(float64) != float64(ms+2) {
		t.Fatal("record", rec)
	}
	// 时钟回退 rev 仍只增
	*now = now.Add(-time.Hour)
	_, out = adminDo(s, "PUT", psKeep, adm, `{"records":[{"key":"c","value":1}]}`)
	if r := pstoreRevs(t, out); r[0] != ms+3 {
		t.Fatal("clock back", r)
	}
	// 迁移: 带 rev 原样落, 之后发的更大; 带的比 last 小也原样
	_, out = adminDo(s, "PUT", psKeep, adm, fmt.Sprintf(`{"records":[{"key":"m1","rev":%d,"value":1},{"key":"m0","rev":5,"value":1},{"key":"n","value":1}]}`, ms+1000))
	if r := pstoreRevs(t, out); r[0] != ms+1000 || r[1] != 5 || r[2] != ms+1001 {
		t.Fatal("migrate", r)
	}
	_, out = adminDo(s, "GET", psKeep+"?key=m0", adm, "")
	if out["record"].(map[string]any)["rev"].(float64) != 5 {
		t.Fatal("migrated rev", out)
	}
}

func TestPstoreRevPersist(t *testing.T) {
	s, adm := pstoreSetup(t)
	now := pstoreClock(t, time.UnixMilli(1_800_000_000_000))
	ms := now.UnixMilli()
	adminDo(s, "PUT", psKeep, adm, fmt.Sprintf(`{"ttl_s":0,"records":[{"key":"a","value":1},{"key":"top","rev":%d,"value":1}]}`, ms+5000))
	adminDo(s, "DELETE", psKeep+"?key=top", adm, "")
	s.FlushPstore()
	raw, _ := os.ReadFile(filepath.Join(s.Store.DataDir(), "pstore", "feed.keep.json"))
	var f pstoreFile
	if json.Unmarshal(raw, &f) != nil || !f.Perm || f.TTL != 0 || f.Last != ms+5000 {
		t.Fatal("file", string(raw))
	}
	// 重启: 新 server 同数据目录, 时钟远在 ttl 之后
	*now = now.Add(365 * 24 * time.Hour)
	s2 := &Server{Store: s.Store, Tunnel: s.Tunnel}
	w, out := adminDo(s2, "PUT", psKeep, adm, `{"records":[{"key":"b","value":1}]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if r := pstoreRevs(t, out); r[0] <= ms+5000 {
		t.Fatal("rev went back", r)
	}
	if _, out = adminDo(s2, "GET", psKeep+"?key=a", adm, ""); out["record"] == nil {
		t.Fatal("permanent lost on restart", out)
	}
	if w, _ = adminDo(s2, "PUT", psKeep, adm, `{"ttl_s":86400,"records":[{"key":"b","value":1}]}`); w.Code != 409 {
		t.Fatal("perm flag lost", w.Code)
	}
}

func TestPstoreLegacyFileGetsRevs(t *testing.T) {
	s, adm := pstoreSetup(t)
	now := pstoreClock(t, time.UnixMilli(1_800_000_000_000))
	ms := now.UnixMilli()
	path := filepath.Join(s.Store.DataDir(), "pstore", "cloud-agent.runs.json")
	old := fmt.Sprintf(`{"ttl_s":86400,"records":[{"key":"y","at":%d,"value":1},{"key":"x","at":%d,"value":1}]}`, ms-10, ms-20)
	if err := writeFile0600(path, []byte(old)); err != nil {
		t.Fatal(err)
	}
	_, out := adminDo(s, "GET", psBase+"?order=rev", adm, "")
	if pstoreKeys(t, out) != "x,y" {
		t.Fatal("legacy order", out)
	}
	_, out = adminDo(s, "PUT", psBase, adm, `{"records":[{"key":"z","at":1,"value":1}]}`)
	if r := pstoreRevs(t, out); r[0] != ms {
		t.Fatal("after legacy", r)
	}
}

func TestPstoreOrderRevPaging(t *testing.T) {
	s, adm := pstoreSetup(t)
	pstoreClock(t, time.UnixMilli(1_800_000_000_000))
	var recs []string
	for i := range 5 {
		recs = append(recs, fmt.Sprintf(`{"key":%s,"value":%d}`, pjs(sk("g1", "acc", fmt.Sprint(i))), i))
	}
	_, out := adminDo(s, "PUT", psKeep, adm, `{"ttl_s":0,"records":[`+strings.Join(recs, ",")+`]}`)
	revs := pstoreRevs(t, out)
	_, out = adminDo(s, "GET", psKeep+"?order=rev&limit=2", adm, "")
	if pstoreKeys(t, out) != sk("g1", "acc", "0")+","+sk("g1", "acc", "1") || out["more"] != true {
		t.Fatal("page 1", out)
	}
	_, out = adminDo(s, "GET", psKeep+fmt.Sprintf("?order=rev&limit=2&since=%d", revs[1]), adm, "")
	if pstoreKeys(t, out) != sk("g1", "acc", "2")+","+sk("g1", "acc", "3") || out["more"] != true {
		t.Fatal("page 2", out)
	}
	_, out = adminDo(s, "GET", psKeep+fmt.Sprintf("?order=rev&limit=2&since=%d", revs[3]), adm, "")
	if pstoreKeys(t, out) != sk("g1", "acc", "4") || out["more"] != false {
		t.Fatal("page 3", out)
	}
	rec := out["records"].([]any)[0].(map[string]any)
	if rec["rev"].(float64) != float64(revs[4]) || rec["at"] == nil || rec["value"].(float64) != 4 {
		t.Fatal("record shape", rec)
	}
	// 改一条后它排到最后
	adminDo(s, "PUT", psKeep, adm, `{"records":[{"key":`+pjs(sk("g1", "acc", "0"))+`,"value":9}]}`)
	_, out = adminDo(s, "GET", psKeep+fmt.Sprintf("?order=rev&since=%d", revs[4]), adm, "")
	if pstoreKeys(t, out) != sk("g1", "acc", "0") || out["more"] != false {
		t.Fatal("changed", out)
	}
	// 空 ns 回 [] 不回 null
	if w, _ := adminDo(s, "GET", "/v1/admin/pstore/none?order=rev", adm, ""); !strings.Contains(w.Body.String(), `"records":[]`) {
		t.Fatal("empty", w.Body.String())
	}
	for _, q := range []string{"?order=at", "?order=rev&since=x", "?order=rev&limit=0"} {
		if w, _ := adminDo(s, "GET", psKeep+q, adm, ""); w.Code != 400 {
			t.Fatal(q, w.Code)
		}
	}
}

func TestPstoreSeg(t *testing.T) {
	if !segMatch(sk("g", "a", "i"), sk("g", "", "i")) || !segMatch(sk("g", "a", "i"), "g") ||
		!segMatch(sk("g", "a", "i"), sk("", "a")) || segMatch("g", sk("g", "a")) ||
		segMatch(sk("g2", "a"), "g") || !segMatch("x", "") {
		t.Fatal("segMatch")
	}
	s, adm := pstoreSetup(t)
	keys := []string{sk("g1", "a1", "i1"), sk("g1", "a2", "i1"), sk("g2", "a1", "i1"), sk("g1", "a1", "i2"), "g1"}
	var recs []string
	for _, k := range keys {
		recs = append(recs, `{"key":`+pjs(k)+`,"value":1}`)
	}
	adminDo(s, "PUT", psKeep, adm, `{"ttl_s":0,"records":[`+strings.Join(recs, ",")+`]}`)
	list := func(seg string) string {
		_, out := adminDo(s, "GET", psKeep+"?order=rev&seg="+pstoreQ(seg), adm, "")
		return pstoreKeys(t, out)
	}
	if got := list(sk("", "a1")); got != keys[0]+","+keys[2]+","+keys[3] {
		t.Fatal("wildcard", got)
	}
	if got := list("g1"); got != keys[0]+","+keys[1]+","+keys[3]+",g1" {
		t.Fatal("prefix", got)
	}
	if got := list(sk("g1", "", "i1")); got != keys[0]+","+keys[1] {
		t.Fatal("middle wildcard", got)
	}
	w, out := adminDo(s, "DELETE", psKeep+"?seg="+pstoreQ(sk("g1", "a1")), adm, "")
	if w.Code != 200 || out["n"].(float64) != 2 {
		t.Fatal("delete seg", w.Code, w.Body.String())
	}
	if got := list(""); got != keys[1]+","+keys[2]+",g1" {
		t.Fatal("after delete", got)
	}
	if w, _ = adminDo(s, "DELETE", psKeep+"?seg=", adm, ""); w.Code != 400 {
		t.Fatal("empty seg", w.Code)
	}
}

func TestPstoreGetMany(t *testing.T) {
	s, adm := pstoreSetup(t)
	adminDo(s, "PUT", psKeep, adm, `{"ttl_s":0,"records":[{"key":"a","value":1},{"key":"b","value":2}]}`)
	w, out := adminDo(s, "POST", psKeep+"/get", adm, `{"keys":["b","nope","a","b"]}`)
	if w.Code != 200 || pstoreKeys(t, out) != "b,a" {
		t.Fatal(w.Code, w.Body.String())
	}
	rec := out["records"].([]any)[0].(map[string]any)
	if rec["value"].(float64) != 2 || rec["rev"] == nil || rec["at"] == nil {
		t.Fatal("shape", rec)
	}
	many := `{"keys":[` + strings.TrimSuffix(strings.Repeat(`"k",`, 501), ",") + `]}`
	for _, b := range []string{`{"keys":[]}`, "nope", many} {
		if w, _ = adminDo(s, "POST", psKeep+"/get", adm, b); w.Code != 400 {
			t.Fatal("bad body", w.Code)
		}
	}
}

// 面板侧 /api/pstore/{ns} 同样支持
func TestPstorePanelRoutes(t *testing.T) {
	s, _ := pstoreSetup(t)
	mux := http.NewServeMux()
	s.apiRoutes(mux)
	do := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	base := "/api/pstore/feed.keep"
	if c, out := do("PUT", base, `{"ttl_s":0,"records":[{"key":`+pjs(sk("g", "a"))+`,"value":1}]}`); c != 200 || len(pstoreRevs(t, out)) != 1 {
		t.Fatal("put", c, out)
	}
	if c, out := do("GET", base+"?order=rev&seg=g", ""); c != 200 || pstoreKeys(t, out) != sk("g", "a") {
		t.Fatal("list", c, out)
	}
	if c, out := do("POST", base+"/get", `{"keys":[`+pjs(sk("g", "a"))+`]}`); c != 200 || pstoreKeys(t, out) != sk("g", "a") {
		t.Fatal("get", c, out)
	}
	if c, _ := do("PUT", base, `{"ttl_s":3600,"records":[{"key":"x"}]}`); c != 409 {
		t.Fatal("409", c)
	}
	if c, out := do("DELETE", base+"?seg="+pstoreQ(sk("", "a")), ""); c != 200 || out["n"].(float64) != 1 {
		t.Fatal("delete", c, out)
	}
}
