package server

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func bj(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, overviewTZ)
	if err != nil {
		panic(err)
	}
	return t
}

func TestWorkLogOverlapCountsOnce(t *testing.T) {
	var l workLog
	k := workKey{"t1", "w1"}
	l.span(k, bj("2026-12-24 09:00"), bj("2026-12-24 09:30")) // session A
	l.span(k, bj("2026-12-24 09:20"), bj("2026-12-24 09:40")) // session B, parallel
	d := workDays(l.segs(k), bj("2026-12-24 12:00"), 2)
	if got := time.Duration(d[0].MS) * time.Millisecond; got != 40*time.Minute {
		t.Fatalf("overlap: %v, want 40m", got)
	}
	if len(d[0].Segs) != 1 {
		t.Fatalf("segs %v", d[0].Segs)
	}
}

func TestWorkLogWaitingNotCounted(t *testing.T) {
	var l workLog
	k := workKey{"t1", "w1"}
	at := bj("2026-12-24 10:00")
	for i := 0; i < 10; i++ { // an op a minute, 10:00..10:09
		l.point(k, at.Add(time.Duration(i)*time.Minute))
	}
	// waits 50 minutes for the owner's answer (no ops), then works 3 more minutes
	for i := 0; i < 3; i++ {
		l.point(k, at.Add(time.Hour+time.Duration(i)*time.Minute))
	}
	d := workDays(l.segs(k), bj("2026-12-24 12:00"), 1)
	if got := time.Duration(d[0].MS) * time.Millisecond; got != 13*time.Minute {
		t.Fatalf("got %v, want 13m (10 + 3, the wait not counted)", got)
	}
}

func TestWorkLogAcrossMidnightBeijing(t *testing.T) {
	var l workLog
	k := workKey{"t1", "w1"}
	l.span(k, bj("2026-12-23 23:30"), bj("2026-12-24 00:20"))
	d := workDays(l.segs(k), bj("2026-12-24 08:00"), 2)
	if d[0].Day != "2026-12-24" || time.Duration(d[0].MS)*time.Millisecond != 20*time.Minute {
		t.Fatalf("today %+v", d[0])
	}
	if d[1].Day != "2026-12-23" || time.Duration(d[1].MS)*time.Millisecond != 30*time.Minute {
		t.Fatalf("yesterday %+v", d[1])
	}
	// the time bar's last 3h / 6h view crosses midnight: yesterday keeps its stretch too
	if len(d[0].Segs) != 1 || len(d[1].Segs) != 1 || d[1].Segs[0][0] != bj("2026-12-23 23:30").UTC().Format(time.RFC3339) {
		t.Fatalf("segs today %v yesterday %v", d[0].Segs, d[1].Segs)
	}
	if d := workDays(l.segs(k), bj("2026-12-26 08:00"), 3); len(d[2].Segs) != 0 {
		t.Fatalf("older than yesterday keeps no stretches: %v", d[2].Segs)
	}
}

func TestWorkLogKeepsThirtyDays(t *testing.T) {
	var l workLog
	k := workKey{"t1", "w1"}
	at := bj("2026-11-01 10:00")
	for i := 0; i < 60; i++ {
		l.point(k, at.AddDate(0, 0, i))
	}
	segs := l.segs(k)
	if len(segs) > 31 || segs[0].S.Before(at.AddDate(0, 0, 59).Add(-workKeep-time.Hour)) {
		t.Fatalf("kept %d, first %v", len(segs), segs[0].S)
	}
}

type ovKit struct {
	s    *Server
	priv ed25519.PrivateKey
}

func newOvKit(t *testing.T) ovKit {
	t.Helper()
	s, _ := remoteServer(t)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := s.Store.SetPush(PushConfig{URL: "https://hub.example/api/v1/hxoa/c1/push", Secret: "0123456789abcdef-push",
		OverviewKey: base64.StdEncoding.EncodeToString(pub)}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.activity.op(actWho{Tok: "t1", Label: "青蘅", Agent: "main", Space: "HX-AIOA", WS: "w1"}, now.Add(-3*time.Minute), "write", "", "a.go", "a.go")
	s.activity.op(actWho{Tok: "t1", Label: "青蘅", Agent: "main", Sess: "s2", Space: "HX-AIOA", WS: "w1"}, now.Add(-time.Minute), "read", "", "b.go", "")
	s.activity.op(actWho{Tok: "t2", Label: "别人", Agent: "main", Space: "secret", WS: "w2"}, now.Add(-time.Minute), "read", "", "c.go", "")
	return ovKit{s, priv}
}

func (k ovKit) tok(mod func(*OverviewClaims)) string {
	now := time.Now()
	c := OverviewClaims{V: 1, Acct: "u1", Spaces: []string{"HX-AIOA"}, Hosts: []string{"example.com"}, Iat: now.Unix(), Exp: now.Add(24 * time.Hour).Unix(), Jti: "j1"}
	if mod != nil {
		mod(&c)
	}
	return SignOverviewToken(k.priv, c)
}

func ovGet(s *Server, path, tok, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	s.AgentHandler().ServeHTTP(w, r)
	return w
}

func TestOverviewSnapshotFiltersBySpace(t *testing.T) {
	k := newOvKit(t)
	w := ovGet(k.s, "/v1/overview", k.tok(nil), "https://aioa.woa.qzz.io")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "https://aioa.woa.qzz.io" {
		t.Fatal("cors", w.Header())
	}
	var v Overview
	json.Unmarshal(w.Body.Bytes(), &v)
	if len(v.Rows) != 1 || v.Rows[0].Label != "青蘅" || v.Rows[0].Sessions != 2 {
		t.Fatalf("rows %+v", v.Rows)
	}
	if v.Rows[0].Today.MS < int64(3*time.Minute/time.Millisecond) || len(v.Rows[0].Days) != ovDays {
		t.Fatalf("today %+v days %d", v.Rows[0].Today, len(v.Rows[0].Days))
	}
	if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "别人") {
		t.Fatal("leaks another space")
	}
}

func TestOverviewRejects(t *testing.T) {
	k := newOvKit(t)
	admin, _, _ := k.s.Store.AddAdminToken("aioa")
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now()
	forged := SignOverviewToken(other, OverviewClaims{V: 1, Acct: "u1", Spaces: []string{"*"}, Hosts: []string{"example.com"}, Iat: now.Unix(), Exp: now.Add(time.Hour).Unix(), Jti: "x"})
	cases := []struct {
		name, tok, origin string
		code              int
	}{
		{"no token", "", "", 401},
		{"admin token", admin, "", 401},
		{"forged", forged, "", 401},
		{"expired", k.tok(func(c *OverviewClaims) { c.Iat = now.Add(-30 * time.Hour).Unix(); c.Exp = now.Add(-6 * time.Hour).Unix() }), "", 401},
		{"too long-lived", k.tok(func(c *OverviewClaims) { c.Exp = now.Add(72 * time.Hour).Unix() }), "", 401},
		{"other host", k.tok(func(c *OverviewClaims) { c.Hosts = []string{"fs.lolioa.com"} }), "", 403},
		{"bad origin", k.tok(nil), "https://evil.example", 403},
	}
	for _, c := range cases {
		if w := ovGet(k.s, "/v1/overview", c.tok, c.origin); w.Code != c.code {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body.String())
		}
	}
	// revoked through the push registration
	k.s.Store.SetPush(PushConfig{URL: "https://hub.example/api/v1/hxoa/c1/push", OverviewRevoked: []string{"j1"}})
	if w := ovGet(k.s, "/v1/overview", k.tok(nil), ""); w.Code != 401 {
		t.Errorf("revoked: %d", w.Code)
	}
	if !k.s.Store.Push().HasKeyFor() {
		t.Error("key dropped by a partial update")
	}
}

func (c PushConfig) HasKeyFor() bool { return c.OverviewKey != "" && c.Secret != "" }

func TestOverviewNoKeyRegistered(t *testing.T) {
	s, _ := remoteServer(t)
	if w := ovGet(s, "/v1/overview", "hxov1.x.y", ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func TestOverviewStreamDiffWithinASecond(t *testing.T) {
	k := newOvKit(t)
	srv := httptest.NewServer(k.s.AgentHandler())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	tok := k.tok(func(c *OverviewClaims) { c.Hosts = []string{host} })
	req, _ := http.NewRequest("GET", srv.URL+"/v1/overview/stream", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(err, resp)
	}
	defer resp.Body.Close()
	rd := bufio.NewReader(resp.Body)
	next := func() (string, string) {
		var ev, data string
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			line = strings.TrimRight(line, "\n")
			switch {
			case strings.HasPrefix(line, "event: "):
				ev = line[7:]
			case strings.HasPrefix(line, "data: "):
				data = line[6:]
			case line == "" && ev != "":
				return ev, data
			}
		}
	}
	if ev, data := next(); ev != "snap" || !strings.Contains(data, "青蘅") {
		t.Fatal(ev, data)
	}
	// the agent declares a plan: the step shows up as a diff within a second
	start := time.Now()
	k.s.activity.mu.Lock()
	e := k.s.activity.m[actKey{"t1", "main", "s2"}]
	e.plan = &ActPlan{Steps: []string{"量基线", "写接口"}, Done: 1, At: time.Now()}
	k.s.activity.mu.Unlock()
	k.s.activity.op(actWho{Tok: "t1", Label: "青蘅", Agent: "main", Sess: "s2", Space: "HX-AIOA", WS: "w1"}, time.Now(), "read", "", "b.go", "")
	ev, data := next()
	if ev != "diff" || !strings.Contains(data, "写接口") || strings.Contains(data, "别人") {
		t.Fatal(ev, data)
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("diff took %v", d)
	}
}
