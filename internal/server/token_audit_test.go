package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type auditPage struct {
	Events []AuditEvent `json:"events"`
	More   bool         `json:"more"`
}

func auditGet(t *testing.T, k ovKit, q, tok string) auditPage {
	t.Helper()
	w := ovGet(k.s, "/v1/overview/audit?"+q, tok, "https://aioa.woa.qzz.io")
	if w.Code != 200 {
		t.Fatal(q, w.Code, w.Body.String())
	}
	var p auditPage
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAuditOwnerPagesNewestFirstWithIP(t *testing.T) {
	k := newOvKit(t) // push URL .../api/v1/hxoa/c1/push
	tk := &Token{ID: "t1", Label: "青蘅", LastIP: "203.0.113.9"}
	ws := &Workspace{ID: "w1", Name: "HX-AIOA"}
	for i := 0; i < 120; i++ {
		k.s.tokenEvent([]string{"connected", "bye", "offline"}[i%3], tk, ws)
	}
	tok := k.tok(func(c *OverviewClaims) { c.Audit = []string{"c1"} })

	p := auditGet(t, k, "conn=c1", tok)
	if len(p.Events) != auditPageDef || !p.More {
		t.Fatalf("first page %d more=%v", len(p.Events), p.More)
	}
	e := p.Events[0]
	if e.ID != 120 || e.IP != "203.0.113.9" || e.Tok != "t1" || e.Label != "青蘅" || e.WS != "w1" || e.WSName != "HX-AIOA" || e.Got != e.At || e.At == 0 {
		t.Fatalf("newest %+v", e)
	}
	for i := 1; i < len(p.Events); i++ {
		if p.Events[i].ID >= p.Events[i-1].ID {
			t.Fatal("not newest first", p.Events[i-1].ID, p.Events[i].ID)
		}
	}
	p2 := auditGet(t, k, fmt.Sprintf("conn=c1&before=%d&limit=100", p.Events[len(p.Events)-1].ID), tok)
	if len(p2.Events) != 70 || p2.More || p2.Events[0].ID != 70 || p2.Events[69].ID != 1 {
		t.Fatalf("second page %d more=%v", len(p2.Events), p2.More)
	}
	if p3 := auditGet(t, k, "conn=c1&limit=500", tok); len(p3.Events) != auditPageMax || !p3.More {
		t.Fatalf("limit cap %d", len(p3.Events))
	}
	// the wire shape is HxoaAuditEvent: camelCase wsName
	w := ovGet(k.s, "/v1/overview/audit?conn=c1&limit=1", tok, "")
	if !strings.Contains(w.Body.String(), `"wsName":"HX-AIOA"`) || !strings.Contains(w.Body.String(), `"got":`) {
		t.Fatal(w.Body.String())
	}
}

func TestAuditRejects(t *testing.T) {
	k := newOvKit(t)
	k.s.tokenEvent("connected", &Token{ID: "t1", Label: "a", LastIP: "203.0.113.9"}, nil)
	now := time.Now()
	cases := []struct {
		name, q, tok string
		code         int
		errCode      string
	}{
		{"conn not in audit", "conn=c1", k.tok(func(c *OverviewClaims) { c.Audit = []string{"c2"} }), 403, "audit_denied"},
		{"no audit claim", "conn=c1", k.tok(nil), 403, "audit_denied"},
		{"no conn", "", k.tok(func(c *OverviewClaims) { c.Audit = []string{"c1"} }), 403, "audit_denied"},
		{"agent token", "conn=c1", k.tok(func(c *OverviewClaims) { c.Acct = "ctx:abc"; c.Audit = []string{"c1"} }), 403, "audit_denied"},
		{"expired", "conn=c1", k.tok(func(c *OverviewClaims) {
			c.Audit = []string{"c1"}
			c.Iat = now.Add(-30 * time.Hour).Unix()
			c.Exp = now.Add(-6 * time.Hour).Unix()
		}), 401, "overview_auth"},
		{"other host", "conn=c1", k.tok(func(c *OverviewClaims) { c.Audit = []string{"c1"}; c.Hosts = []string{"fs.lolioa.com"} }), 403, "overview_auth"},
	}
	for _, c := range cases {
		w := ovGet(k.s, "/v1/overview/audit?"+c.q, c.tok, "")
		var b map[string]any
		json.Unmarshal(w.Body.Bytes(), &b)
		if w.Code != c.code || b["code"] != c.errCode || strings.Contains(w.Body.String(), "203.0.113.9") {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body.String())
		}
	}
	if w := ovGet(k.s, "/v1/overview/audit?conn=c1", k.tok(func(c *OverviewClaims) { c.Audit = []string{"c1"} }), "https://evil.example"); w.Code != 403 {
		t.Errorf("bad origin: %d", w.Code)
	}
}

func TestAuditNotKeptWithoutPush(t *testing.T) {
	s, _ := remoteServer(t)
	s.tokenEvent("connected", &Token{ID: "t1"}, nil)
	if _, err := os.Stat(filepath.Join(s.Store.DataDir(), auditFile)); !os.IsNotExist(err) {
		t.Fatal("kept an event with push off", err)
	}
}

func fileLines(t *testing.T, dir string) (n int, perConn map[string]int) {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, auditFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	perConn = map[string]int{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r auditRec
		json.Unmarshal(sc.Bytes(), &r)
		n++
		perConn[r.Conn]++
	}
	return n, perConn
}

func TestAuditCompactsKeepingFiveHundredPerConn(t *testing.T) {
	dir := t.TempDir()
	var a tokenAudit
	tk := &Token{ID: "t1"}
	for i := 0; i < 1300; i++ {
		a.add(dir, "A", "connected", tk, nil, time.Now())
		if i%40 == 0 {
			a.add(dir, "B", "offline", tk, nil, time.Now())
		}
	}
	n, per := fileLines(t, dir)
	if n > 2*(auditKeep+33) || per["A"] < auditKeep || per["B"] != 33 {
		t.Fatalf("file %d lines %v", n, per)
	}
	// a fresh reader (restart) still sees the newest 500 of A and all of B
	var b tokenAudit
	ev, more := b.page(dir, "A", 0, 10000)
	if len(ev) != auditKeep || more || ev[0].ID != 1333 || ev[auditKeep-1].ID <= 1333-auditKeep-33 {
		t.Fatalf("A after reload: %d first %d last %d", len(ev), ev[0].ID, ev[len(ev)-1].ID)
	}
	if ev, _ := b.page(dir, "B", 0, 10000); len(ev) != 33 {
		t.Fatalf("B after reload: %d", len(ev))
	}
}

func TestAuditIDContinuesAfterRestart(t *testing.T) {
	dir := t.TempDir()
	var a tokenAudit
	for i := 0; i < 1200; i++ { // past one compaction
		a.add(dir, "A", "connected", &Token{ID: "t1"}, nil, time.Now())
	}
	var b tokenAudit // restart
	b.add(dir, "A", "bye", &Token{ID: "t1"}, nil, time.Now())
	ev, _ := b.page(dir, "A", 0, 1)
	if ev[0].ID != 1201 || ev[0].Event != "bye" {
		t.Fatalf("after restart %+v", ev[0])
	}
}

func TestPushConn(t *testing.T) {
	for in, want := range map[string]string{
		"https://hub.example/api/v1/hxoa/c1/push":     "c1",
		"https://hub.example/api/v1/hxoa/ab-9/push?x": "ab-9",
		"https://hub.example/other":                   "",
	} {
		if got := pushConn(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}
