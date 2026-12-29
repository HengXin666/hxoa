package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Drawing paints marks where the shot's pixels point and nothing else
// happens: no pointer, no key, no cursor move.
func TestDeskDrawOnlyPaints(t *testing.T) {
	dev := &fakeDesk{}
	s, ws := deskServer(t, dev)
	tok := scopedToken(t, s, ws, "a", nil, false)
	code, raw, _ := agentCall(t, s, tok, "/v1/desk/shot", `{"screen":"HDMI-A-3","scale":1}`)
	var sh proto.DeskShot
	if json.Unmarshal([]byte(raw), &sh); code != 200 {
		t.Fatalf("shot: %d %s", code, raw)
	}
	code, r, raw := act(t, s, tok, `{"op":"draw","shot":"`+sh.ID+`","hold":30,"marks":[
		{"kind":"arrow","pts":[{"x":510,"y":360},{"x":600,"y":400}],"text":"点这里"},
		{"kind":"box","pts":[{"x":100,"y":100},{"x":300,"y":140}],"color":"blue"}]}`)
	if code != 200 || !strings.Contains(r.Note, "没有点击") {
		t.Fatalf("draw: %d %s", code, raw)
	}
	if len(dev.calls) != 0 || len(dev.shown) != 0 {
		t.Fatalf("draw touched the desktop: calls %v, cursor %+v", dev.calls, dev.shown)
	}
	if dev.hold != 30*time.Second || len(dev.marks) != 2 {
		t.Fatalf("drawn %+v for %s", dev.marks, dev.hold)
	}
	a, b := dev.marks[0], dev.marks[1]
	if a.Kind != "arrow" || fmtPt(a.Pts[0]) != "[2217,360]" || fmtPt(a.Pts[1]) != "[2307,400]" || a.Text != "点这里" {
		t.Fatalf("arrow %+v", a)
	}
	if b.Color != "blue" || fmtPt(b.Pts[0]) != "[1807,100]" || fmtPt(b.Pts[1]) != "[2007,140]" {
		t.Fatalf("box %+v", b)
	}
	logged := false
	for _, e := range s.ops.list() {
		logged = logged || (e.Op == "desk-act" && strings.Contains(e.Target, "标注 箭头 框 arrow 2217,360"))
	}
	if !logged {
		t.Fatal("the draw is not in the op log")
	}
	if code, _, raw := act(t, s, tok, `{"op":"draw","marks":[{"kind":"text","pts":[{"x":10,"y":300}],"text":"看这"}]}`); code != 200 || dev.hold != 8*time.Second {
		t.Fatalf("default hold: %d %s %s", code, raw, dev.hold)
	}
	code, r, _ = act(t, s, tok, `{"op":"clear"}`)
	if code != 200 || r.Note != "清掉 3 条标注" || len(dev.marks) != 0 {
		t.Fatalf("clear: %d %+v", code, r)
	}
	agentCall(t, s, tok, "/v1/desk/shot", `{"marks":true}`)
	if strings.Join(dev.calls, ",") != "shot with marks" {
		t.Fatalf("shot --marks: %v", dev.calls)
	}
}

// Bad marks are refused before anything is drawn, and other ops ignore marks.
func TestDeskDrawChecks(t *testing.T) {
	dev := &fakeDesk{}
	s, ws := deskServer(t, dev)
	tok := scopedToken(t, s, ws, "a", nil, false)
	many := strings.Repeat(`{"kind":"text","pts":[{"x":10,"y":300}],"text":"x"},`, 21)
	for _, c := range []struct{ body, want string }{
		{`{"op":"draw"}`, "没有给标注"},
		{`{"op":"draw","marks":[{"kind":"star","pts":[{"x":10,"y":300}]}]}`, "标注只有"},
		{`{"op":"draw","marks":[{"kind":"arrow","pts":[{"x":10,"y":300}]}]}`, "arrow 要 2 个点"},
		{`{"op":"draw","marks":[{"kind":"text","pts":[{"x":10,"y":300}]}]}`, "text 要给文字"},
		{`{"op":"draw","marks":[{"kind":"box","pts":[{"x":10,"y":300},{"x":20,"y":310}],"color":"pink"}]}`, "颜色只有"},
		{`{"op":"draw","hold":500,"marks":[{"kind":"text","pts":[{"x":10,"y":300}],"text":"x"}]}`, "停留时间"},
		{`{"op":"draw","marks":[{"kind":"circle","pts":[{"x":10,"y":300},{"x":100,"y":100}]}]}`, "不在任何屏幕上"},
		{`{"op":"draw","marks":[` + strings.TrimSuffix(many, ",") + `]}`, "一次最多画 20 条"},
	} {
		if code, _, raw := act(t, s, tok, c.body); code != 400 || !strings.Contains(raw, c.want) {
			t.Fatalf("%s: %d %s, want %q", c.body, code, raw, c.want)
		}
	}
	if len(dev.marks) != 0 {
		t.Fatalf("a refused draw drew %+v", dev.marks)
	}
	if code, _, raw := act(t, s, tok, `{"op":"move","at":{"x":10,"y":300},"marks":[{"kind":"star"}]}`); code != 200 || len(dev.marks) != 0 {
		t.Fatalf("move with marks: %d %s", code, raw)
	}
}

// A shot outlines the area it took on the user's screen after the capture,
// so the outline is never in it; no_frame leaves the screen alone.
func TestDeskShotFrame(t *testing.T) {
	dev := &fakeDesk{}
	s, ws := deskServer(t, dev)
	tok := scopedToken(t, s, ws, "a", nil, false)
	for _, body := range []string{`{"region":{"x":1500,"y":300,"w":400,"h":200}}`, `{"no_frame":true}`, `{}`} {
		if code, raw, _ := agentCall(t, s, tok, "/v1/desk/shot", body); code != 200 {
			t.Fatalf("%s: %d %s", body, code, raw)
		}
	}
	want := "capture,frame 1500,300 400x200,capture,capture,frame 0,0 3966x1271"
	if got := strings.Join(dev.shots, ","); got != want {
		t.Fatalf("shots %s, want %s", got, want)
	}
}
