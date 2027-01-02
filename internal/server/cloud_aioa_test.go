package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/cloudagent"
	"github.com/HengXin666/hxoa/internal/proto"
)

// A message a connection sends reaches AIOA on the registered push, signed
// with its secret, as "dispatch" (or "batch"); the panel switches it.
func TestCloudAioaReportsOnThePush(t *testing.T) {
	old := cloudagent.AioaDebounce
	cloudagent.AioaDebounce = 10 * time.Millisecond
	defer func() { cloudagent.AioaDebounce = old }()
	const secret = "0123456789abcdef-secret"
	var mu sync.Mutex
	var got []proto.AioaDispatch
	bad := ""
	aioa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get(PushSigHeader) != PushSign(secret, body) {
			bad = "signature"
		}
		switch typ := r.Header.Get(PushTypeHeader); typ {
		case "dispatch":
			var m proto.AioaDispatch
			json.Unmarshal(body, &m)
			got = append(got, m)
		case "batch":
			var b struct{ Msgs []proto.AioaDispatch }
			json.Unmarshal(body, &b)
			got = append(got, b.Msgs...)
		case "heartbeat", "token":
		default:
			bad = "event " + typ
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer aioa.Close()
	s, h, admin, f, tok := cloudSetup(t)
	bk := cloudBotark(t, s, f)
	cloudDo(admin, "", "POST", "/api/cloud-agent/gateways", `{"name":"b","base":"`+bk.URL+`","token":"bak_good"}`)
	cloudDo(admin, "", "PUT", "/api/cloud-agent", `{"enabled":true}`)
	_, st := cloudDo(admin, "", "GET", "/api/cloud-agent/aioa-sync", "")
	if sync := st["sync"].(map[string]any); sync["enabled"] != true || sync["target"] != "" {
		t.Fatal(st)
	}
	if _, err := s.Store.SetPush(PushConfig{URL: aioa.URL + "/api/v1/hxoa/c1/push", Secret: secret}); err != nil {
		t.Fatal(err)
	}
	if code, out := cloudDo(h, tok.Secret, "POST", "/v1/cloud/send", `{"agent":"hark1","text":"ship it"}`); code != 200 {
		t.Fatal(code, out)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		var last proto.AioaDispatch
		for _, x := range got {
			if x.State == proto.AioaStateReplied {
				last = x
			}
		}
		b := bad
		mu.Unlock()
		if b != "" {
			t.Fatal(b)
		}
		if last.ID != "" {
			if last.Text != "ship it" || last.Type != "dispatch" || last.Server != ServerVersion {
				t.Fatalf("%+v", last)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no replied report: %+v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	code, out := cloudDo(admin, "", "PUT", "/api/cloud-agent/aioa-sync", `{"enabled":false}`)
	if code != 200 || out["sync"].(map[string]any)["enabled"] != false || !strings.HasSuffix(out["sync"].(map[string]any)["target"].(string), "/c1/push") {
		t.Fatal(code, out)
	}
	if code, _ := cloudDo(admin, "", "PUT", "/api/cloud-agent/aioa-sync", `{}`); code != 400 {
		t.Fatal(code)
	}
}
