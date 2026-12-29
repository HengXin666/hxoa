package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Each desk command turns its arguments into the request the server reads.
func TestDeskCommandTable(t *testing.T) {
	for _, c := range []struct {
		args []string
		want proto.DeskActReq
	}{
		{[]string{"move", "10,300"}, proto.DeskActReq{Op: "move", At: &proto.DeskPoint{X: 10, Y: 300}}},
		{[]string{"click", "510,360", "--in", "s3", "--double"}, proto.DeskActReq{Op: "click", At: &proto.DeskPoint{X: 510, Y: 360}, Count: 2, Shot: "s3"}},
		{[]string{"click", "5.5,6", "--right"}, proto.DeskActReq{Op: "click", At: &proto.DeskPoint{X: 5.5, Y: 6}, Button: "right"}},
		{[]string{"drag", "1,2", "3,4"}, proto.DeskActReq{Op: "drag", At: &proto.DeskPoint{X: 1, Y: 2}, To: &proto.DeskPoint{X: 3, Y: 4}}},
		{[]string{"scroll", "-3", "--dx", "2", "--at", "100,400"}, proto.DeskActReq{Op: "scroll", DY: -3, DX: 2, At: &proto.DeskPoint{X: 100, Y: 400}}},
		{[]string{"key", "ctrl+shift+t"}, proto.DeskActReq{Op: "key", Keys: "ctrl+shift+t"}},
		{[]string{"type", "你好", "世界", "--paste-key", "ctrl+shift+v"}, proto.DeskActReq{Op: "type", Text: "你好 世界", PasteKey: "ctrl+shift+v"}},
		{[]string{"focus", "Firefox"}, proto.DeskActReq{Op: "focus", Window: "Firefox"}},
		{[]string{"windows"}, proto.DeskActReq{Op: "windows"}},
		{[]string{"draw", "arrow", "10,20", "300,400", "--text", "点这里", "--in", "s3"}, proto.DeskActReq{Op: "draw", Shot: "s3", Marks: []proto.DeskMark{{Kind: "arrow", Pts: []proto.DeskPoint{{X: 10, Y: 20}, {X: 300, Y: 400}}, Text: "点这里"}}}},
		{[]string{"draw", "circle", "100,200,50,20", "--color", "blue", "--hold", "30"}, proto.DeskActReq{Op: "draw", Hold: 30, Marks: []proto.DeskMark{{Kind: "circle", Pts: []proto.DeskPoint{{X: 100, Y: 200}, {X: 150, Y: 220}}, Color: "blue"}}}},
		{[]string{"draw", "text", "40,50", "先点", "保存"}, proto.DeskActReq{Op: "draw", Marks: []proto.DeskMark{{Kind: "text", Pts: []proto.DeskPoint{{X: 40, Y: 50}}, Text: "先点 保存"}}}},
		{[]string{"clear"}, proto.DeskActReq{Op: "clear"}},
	} {
		dc := deskCmds[c.args[0]]
		f := parse(c.args[1:], dc.vals...)
		got, err := dc.build(f)
		if err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		got.Shot = f.str("in")
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(c.want)
		if string(a) != string(b) {
			t.Fatalf("%v:\n got %s\nwant %s", c.args, a, b)
		}
	}
	for _, bad := range [][]string{{"move"}, {"move", "10"}, {"click", "a,b"}, {"drag", "1,2"}, {"scroll", "x"}, {"key"}, {"type"}, {"focus"},
		{"draw", "arrow", "1,2"}, {"draw", "box", "1,2"}, {"draw", "text", "1,2"}, {"draw", "star", "1,2"}, {"draw", "underline", "1,2,3,4", "--hold", "x"}} {
		dc := deskCmds[bad[0]]
		if _, err := dc.build(parse(bad[1:], dc.vals...)); err == nil {
			t.Fatalf("%v should be refused", bad)
		}
	}
}

// On a machine without a desktop hxoa desk is just an unknown command, and a
// stale cached flag is dropped.
func TestDeskUnknownWithoutKDE(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(proto.TookHeader, "1")
		w.WriteHeader(404)
		json.NewEncoder(w).Encode(proto.Error{Error: "hxoad agent API; 用 hxoa 客户端连接", Code: proto.CodeNotFound})
	}))
	defer srv.Close()
	c := testCfg(t, srv.URL)
	c.Desk = true
	err := cmdDesk(c, []string{"click", "1,300"})
	var ee *exitErr
	if !errors.As(err, &ee) || ee.code != 2 || !strings.Contains(ee.msg, "未知命令 desk") {
		t.Fatalf("got %v", err)
	}
	if c.Desk {
		t.Fatal("the cached desk flag stays")
	}
	if err := cmdDesk(c, nil); err == nil || !strings.Contains(err.Error(), "未知命令 desk") {
		t.Fatalf("help without desk: %v", err)
	}
}

// A shot lands in a file and its mapping is printed on one line.
func TestDeskShotWritesFile(t *testing.T) {
	var frames []bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req proto.DeskShotReq
		json.NewDecoder(r.Body).Decode(&req)
		frames = append(frames, !req.NoFrame)
		if r.URL.Path != "/v1/desk/shot" || req.Region == nil || req.Region.W != 300 || req.Scale != 2 {
			w.WriteHeader(400)
			return
		}
		w.Header().Set(proto.TookHeader, "1")
		json.NewEncoder(w).Encode(proto.DeskShot{OK: true, ID: "s7", JPEG: []byte("\xff\xd8jpeg"), W: 600, H: 400, Crop: *req.Region, Scale: 2})
	}))
	defer srv.Close()
	c := testCfg(t, srv.URL)
	dir := t.TempDir()
	out := dir + "/a.jpg"
	if err := cmdDeskShot(c, []string{"--region", "2100,300,300,200", "--scale", "2", "-o", out}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "\xff\xd8jpeg" {
		t.Fatalf("file %q %v", b, err)
	}
	args := []string{"--region", "2100,300,300,200", "--scale", "2", "-o", out}
	cmdDeskShot(c, append(args, "--no-frame"))
	t.Setenv("HXOA_DESK_FRAME", "off")
	cmdDeskShot(c, args)
	if fmt.Sprint(frames) != "[true false false]" {
		t.Fatalf("frame asked for: %v", frames)
	}
}
