package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// reconnect posts the target as given and prints one line on what happened.
func TestCloudReconnectLine(t *testing.T) {
	var got proto.CloudReconnectReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/cloud/reconnect" || r.Method != "POST" {
			t.Error(r.Method, r.URL)
		}
		json.NewDecoder(r.Body).Decode(&got)
		json.NewEncoder(w).Encode(proto.CloudReconnected{Account: "acc1", Session: "s1", MessageID: "m7", TaskID: "task-m7",
			ResumeOf: "m3", ResumeTitle: "修登录页", TokenID: "ab12", Reissued: true})
	}))
	defer srv.Close()
	r, w, _ := os.Pipe()
	stdout := os.Stdout
	os.Stdout = w
	err := cmdCloud(&config{Base: srv.URL, Token: "hx_x"}, []string{"reconnect", "acc1/s1", "-g", "b"})
	w.Close()
	os.Stdout = stdout
	out, _ := io.ReadAll(r)
	if err != nil || got.Account != "acc1" || got.Session != "s1" || got.Gateway != "b" || got.Agent != "" {
		t.Fatal(err, got)
	}
	line := string(out)
	for _, want := range []string{"acc1/s1", "新颁 ab12", "m7", "令牌连上后接着做 m3 「修登录页」"} {
		if !strings.Contains(line, want) {
			t.Fatalf("%q lacks %q", line, want)
		}
	}
	if err := cmdCloud(&config{Base: srv.URL, Token: "hx_x"}, []string{"reconnect"}); err == nil {
		t.Fatal("no target accepted")
	}
}
