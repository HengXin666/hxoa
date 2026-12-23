package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

func postEvents(k ovKit, in OverviewEvents, secret string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(in)
	r := httptest.NewRequest("POST", "/v1/overview/events", bytes.NewReader(body))
	r.Header.Set(PushSigHeader, PushSign(secret, body))
	w := httptest.NewRecorder()
	k.s.AgentHandler().ServeHTTP(w, r)
	return w
}

// #1115 P3: Hub 转来的云 Agent 一行进总览, 按 space 过滤, 今日时长同 5 分钟口径
func TestOverviewEventsForwardedRow(t *testing.T) {
	k := newOvKit(t)
	now := time.Now()
	ev := func(at time.Time, state string) OverviewEvent {
		return OverviewEvent{ID: "ext:cloud:a1", Label: "青岚", Space: "HX-AIOA", State: state, StepTitle: "写计划", At: at}
	}
	w := postEvents(k, OverviewEvents{At: now, Events: []OverviewEvent{ev(now.Add(-4*time.Minute), "working"), ev(now.Add(-time.Minute), "working"),
		{ID: "ext:cloud:b", Label: "外人", Space: "secret", State: "working", At: now}}}, "0123456789abcdef-push")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	g := ovGet(k.s, "/v1/overview", k.tok(nil), "")
	var v Overview
	json.Unmarshal(g.Body.Bytes(), &v)
	var row *OverviewRow
	for i := range v.Rows {
		if v.Rows[i].ID == "ext:cloud:a1" {
			row = &v.Rows[i]
		}
		if v.Rows[i].Label == "外人" {
			t.Fatal("leaks another space")
		}
	}
	if row == nil || !row.Running || row.StepTitle != "写计划" || row.Today.MS < int64(4*time.Minute/time.Millisecond) {
		t.Fatalf("row %+v", row)
	}
}

func TestOverviewEventsRejects(t *testing.T) {
	k := newOvKit(t)
	now := time.Now()
	ok := OverviewEvents{At: now, Events: []OverviewEvent{{ID: "ext:x", Label: "x", State: "working", At: now}}}
	if w := postEvents(k, ok, "wrong-secret-0123456789"); w.Code != 401 {
		t.Fatal("bad sig", w.Code)
	}
	if w := postEvents(k, OverviewEvents{At: now.Add(-time.Hour), Events: ok.Events}, "0123456789abcdef-push"); w.Code != 400 {
		t.Fatal("replay", w.Code)
	}
	bad := OverviewEvents{At: now, Events: []OverviewEvent{{ID: "t1:main", Label: "冒充本机", State: "working", At: now}}}
	w := postEvents(k, bad, "0123456789abcdef-push")
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"taken":0`)) {
		t.Fatal("non-ext id must be dropped", w.Body.String())
	}
}

func TestOverviewEventsIdleAfterGap(t *testing.T) {
	var x ovExt
	now := time.Now()
	x.apply([]OverviewEvent{{ID: "ext:y", Label: "y", State: "working", At: now.Add(-10 * time.Minute)}}, now)
	r := x.rows(now)
	if len(r) != 1 || r[0].State != "idle" || r[0].Running {
		t.Fatalf("%+v", r)
	}
}
