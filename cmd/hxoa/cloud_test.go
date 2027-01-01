package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

func TestParseCloudTarget(t *testing.T) {
	for in, want := range map[string]cloudTarget{
		"hark1":   {agent: "hark1"},
		"acc1/s2": {account: "acc1", session: "s2"},
		" a/b ":   {account: "a", session: "b"},
	} {
		got, err := parseCloudTarget(in)
		if err != nil || got != want {
			t.Fatal(in, got, err)
		}
	}
	for _, bad := range []string{"", "/s", "a/", "a/b/c"} {
		if _, err := parseCloudTarget(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

// A wait that outlasts the reply exits 5 and prints the message_id.
func TestCloudSendWaitTimeoutExit5(t *testing.T) {
	replies := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/cloud/send":
			json.NewEncoder(w).Encode(proto.CloudSent{Account: "a", Session: "s", MessageID: "m9", CloudReply: proto.CloudReply{Pending: true}})
		case "/v1/cloud/reply":
			replies++
			if r.URL.Query().Get("message_id") != "m9" || r.URL.Query().Get("account") != "a" {
				t.Error(r.URL.RawQuery)
			}
			json.NewEncoder(w).Encode(proto.CloudReply{Pending: true})
		}
	}))
	defer srv.Close()
	c := &config{Base: srv.URL, Token: "hx_x"}
	err := cmdCloud(c, []string{"send", "a/s", "hi", "--wait", "1"})
	var ee *exitErr
	if !errors.As(err, &ee) || ee.code != 5 || !strings.Contains(ee.msg, "m9") {
		t.Fatal(err)
	}
}

// wait re-asks until the deadline and exits 5 naming what is still pending.
func TestCloudWaitExit5(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/cloud/wait" || r.URL.Query().Get("ids") != "m1" {
			t.Error(r.URL)
		}
		json.NewEncoder(w).Encode(proto.CloudWaited{Items: []proto.CloudItem{{MessageID: "m1", State: "pending"}}})
	}))
	defer srv.Close()
	err := cmdCloud(&config{Base: srv.URL, Token: "hx_x"}, []string{"wait", "m1", "--wait", "0"})
	var ee *exitErr
	if !errors.As(err, &ee) || ee.code != 5 || !strings.Contains(ee.msg, "hxoa cloud wait m1") || calls != 1 {
		t.Fatal(err, calls)
	}
}
