package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// captured runs fn and returns what it printed to stdout and stderr.
func captured(fn func() error) (string, string, error) {
	so, se := os.Stdout, os.Stderr
	ro, wo, _ := os.Pipe()
	re, we, _ := os.Pipe()
	os.Stdout, os.Stderr = wo, we
	err := fn()
	wo.Close()
	we.Close()
	os.Stdout, os.Stderr = so, se
	out, _ := io.ReadAll(ro)
	errb, _ := io.ReadAll(re)
	return string(out), string(errb), err
}

func TestCloudNewWorkspaceTakesValue(t *testing.T) {
	var got proto.CloudNewReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		json.NewEncoder(w).Encode(proto.CloudSent{Account: "a", Session: "s", MessageID: "m1", CloudReply: proto.CloudReply{Pending: true}})
	}))
	defer srv.Close()
	c := &config{Base: srv.URL, Token: "hx_x"}
	if _, _, err := captured(func() error { return cmdCloud(c, []string{"new", "hark1", "--workspace", "wsB", "do it"}) }); err != nil || got.Workspace != "wsB" || got.Text != "do it" {
		t.Fatal(err, got)
	}
	if _, _, err := captured(func() error { return cmdCloud(c, []string{"new", "hark1", "--workspace", ".", "x"}) }); err != nil || got.Workspace != "." {
		t.Fatal(err, got)
	}
	var ee *exitErr
	if err := cmdCloud(c, []string{"new", "hark1", "x", "--workspace"}); !errors.As(err, &ee) || ee.code != 2 {
		t.Fatal("bare --workspace at the end", err)
	}
}

// reply <message_id> finds its session; still pending prints nothing and exits 5.
func TestCloudReplyPending(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/cloud/status":
			json.NewEncoder(w).Encode(proto.CloudStatus{Items: []proto.CloudItem{{MessageID: "m3", Gateway: "g1", Account: "acc1", Session: "s1"}}})
		case "/v1/cloud/reply":
			if q := r.URL.Query(); q.Get("session") != "s1" || q.Get("gw") != "g1" {
				t.Error(r.URL.RawQuery)
			}
			json.NewEncoder(w).Encode(proto.CloudReply{Pending: true, Reply: &proto.CloudMessage{Tools: []proto.CloudTool{{Name: "search", Status: "running"}}}})
		}
	}))
	defer srv.Close()
	c := &config{Base: srv.URL, Token: "hx_x"}
	out, errOut, err := captured(func() error { return cmdCloud(c, []string{"reply", "m3"}) })
	var ee *exitErr
	if !errors.As(err, &ee) || ee.code != 5 || ee.msg != "" || out != "" || !strings.Contains(errOut, "# 还没回复 (search 进行中); hxoa cloud wait m3") {
		t.Fatalf("%v %q %q", err, out, errOut)
	}
	if _, _, err := captured(func() error { return cmdCloud(c, []string{"reply", "m9"}) }); err == nil || !strings.Contains(err.Error(), cloudHint) {
		t.Fatal(err)
	}
}

func TestPickAgentAndClipLines(t *testing.T) {
	list := []proto.CloudAgent{{ID: "hark1", Name: "Hark", Gateway: "g1"}, {ID: "dot", Name: "Dot", Gateway: "g2"}, {ID: "h2", Name: "Hark", Gateway: "g2"}}
	if got := pickAgent(list, "dot"); len(got) != 1 || got[0].ID != "dot" {
		t.Fatal("id first", got)
	}
	if got := pickAgent(list, "hark"); len(got) != 2 {
		t.Fatal("name in any case, on two gateways", got)
	}
	if got := clipLines("1\n2\n3\n4\n5", false); got != "1\n2\n3\n… (+2 行, --full 看全文)" {
		t.Fatal(got)
	}
	if got := clipLines("1\n2\n3\n4", true); got != "1\n2\n3\n4" {
		t.Fatal(got)
	}
}
