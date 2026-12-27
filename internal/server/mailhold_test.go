package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// HX-AIOA #2021: mails parked by the Worker are batched and handed to one leader;
// the rest learn ok / fallback from its report, one batch out at a time.

type holdReply struct {
	Lead     string         `json:"lead"`
	Items    []mailHoldItem `json:"items"`
	OK       bool           `json:"ok"`
	Fallback bool           `json:"fallback"`
}

type holdCall struct {
	headAt time.Time
	reply  chan holdReply
}

func holdSetup(t *testing.T) (*httptest.Server, string, *Server) {
	t.Helper()
	s, adm := pstoreSetup(t)
	s.mailHold.doneWait = 300 * time.Millisecond
	srv := httptest.NewServer(s.AgentHandler())
	t.Cleanup(srv.Close)
	return srv, adm, s
}

// park posts one mail and returns once the headers are back; the reply arrives on the channel.
func park(t *testing.T, ctx context.Context, srv *httptest.Server, adm, key string, windowMs int, now bool) *holdCall {
	t.Helper()
	body := fmt.Sprintf(`{"key":%q,"input":{"from":"a@x","to":"me@x","subject":%q},"now":%v,"window_ms":%d}`, key, key, now, windowMs)
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/v1/admin/mailhold", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adm)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	c := &holdCall{headAt: time.Now(), reply: make(chan holdReply, 1)}
	go func() {
		defer res.Body.Close()
		var r holdReply
		if json.NewDecoder(bufio.NewReader(res.Body)).Decode(&r) == nil {
			c.reply <- r
		}
	}()
	return c
}

func holdDone(t *testing.T, srv *httptest.Server, adm, id string, n int) bool {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+"/v1/admin/mailhold/done", strings.NewReader(fmt.Sprintf(`{"id":%q,"n":%d}`, id, n)))
	req.Header.Set("Authorization", "Bearer "+adm)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return out["ok"] == true
}

func wait(t *testing.T, c *holdCall, d time.Duration) holdReply {
	t.Helper()
	select {
	case r := <-c.reply:
		return r
	case <-time.After(d):
		t.Fatal("no reply")
	}
	return holdReply{}
}

func keys(items []mailHoldItem) string {
	var k []string
	for _, it := range items {
		k = append(k, it.Key)
	}
	return strings.Join(k, ",")
}

func TestMailHoldBatchInOrderToLeader(t *testing.T) {
	srv, adm, _ := holdSetup(t)
	ctx := context.Background()
	a := park(t, ctx, srv, adm, "a", 150, false)
	b := park(t, ctx, srv, adm, "b", 150, false)
	c := park(t, ctx, srv, adm, "c", 150, false)
	lead := wait(t, a, time.Second)
	if lead.Lead == "" || keys(lead.Items) != "a,b,c" {
		t.Fatalf("leader got %+v", lead)
	}
	if string(lead.Items[1].Input) != `{"from":"a@x","to":"me@x","subject":"b"}` {
		t.Fatalf("input changed: %s", lead.Items[1].Input)
	}
	select {
	case r := <-b.reply:
		t.Fatalf("follower answered before done: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	if !holdDone(t, srv, adm, lead.Lead, 2) {
		t.Fatal("done not matched")
	}
	if r := wait(t, b, time.Second); !r.OK {
		t.Fatalf("b: %+v", r)
	}
	if r := wait(t, c, time.Second); !r.Fallback {
		t.Fatalf("c beyond n must fall back: %+v", r)
	}
	if holdDone(t, srv, adm, lead.Lead, 3) {
		t.Fatal("second done for the same batch matched")
	}
}

func TestMailHoldHeadersBeforeWindow(t *testing.T) {
	srv, adm, _ := holdSetup(t)
	t0 := time.Now()
	a := park(t, context.Background(), srv, adm, "a", 400, false)
	if d := a.headAt.Sub(t0); d > 200*time.Millisecond {
		t.Fatalf("headers took %v, want them before the window closes", d)
	}
	r := wait(t, a, time.Second)
	if time.Since(t0) < 350*time.Millisecond {
		t.Fatal("batch released before the window")
	}
	holdDone(t, srv, adm, r.Lead, 1)
}

func TestMailHoldNoReportFallsBack(t *testing.T) {
	srv, adm, _ := holdSetup(t)
	ctx := context.Background()
	a := park(t, ctx, srv, adm, "a", 50, false)
	b := park(t, ctx, srv, adm, "b", 50, false)
	wait(t, a, time.Second)
	if r := wait(t, b, 2*time.Second); !r.Fallback {
		t.Fatalf("b without a report: %+v", r)
	}
}

func TestMailHoldUrgentClosesNow(t *testing.T) {
	srv, adm, _ := holdSetup(t)
	ctx := context.Background()
	t0 := time.Now()
	a := park(t, ctx, srv, adm, "a", 5000, false)
	b := park(t, ctx, srv, adm, "otp", 5000, true)
	r := wait(t, a, time.Second)
	if time.Since(t0) > time.Second || keys(r.Items) != "a,otp" {
		t.Fatalf("urgent did not close the batch: %+v after %v", r, time.Since(t0))
	}
	holdDone(t, srv, adm, r.Lead, 2)
	if rb := wait(t, b, time.Second); !rb.OK {
		t.Fatalf("otp: %+v", rb)
	}
}

func TestMailHoldOneBatchOutAtATime(t *testing.T) {
	srv, adm, _ := holdSetup(t)
	ctx := context.Background()
	a := park(t, ctx, srv, adm, "a", 0, true)
	first := wait(t, a, time.Second)
	b := park(t, ctx, srv, adm, "b", 0, true)
	select {
	case r := <-b.reply:
		t.Fatalf("second batch out before the first reported: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
	holdDone(t, srv, adm, first.Lead, 1)
	second := wait(t, b, time.Second)
	if second.Lead == "" || second.Lead == first.Lead || keys(second.Items) != "b" {
		t.Fatalf("second batch: %+v", second)
	}
	holdDone(t, srv, adm, second.Lead, 1)
}

func TestMailHoldDropsRequestsThatGaveUp(t *testing.T) {
	srv, adm, _ := holdSetup(t)
	gone, cancel := context.WithCancel(context.Background())
	a := park(t, gone, srv, adm, "a", 150, false)
	_ = a
	b := park(t, context.Background(), srv, adm, "b", 150, false)
	cancel()
	r := wait(t, b, time.Second)
	if keys(r.Items) != "b" || r.Lead == "" {
		t.Fatalf("a gave up and delivers itself; b leads alone: %+v", r)
	}
	holdDone(t, srv, adm, r.Lead, 1)
}

func TestMailHoldBadRequests(t *testing.T) {
	s, adm := pstoreSetup(t)
	for _, body := range []string{`{"key":"","input":{}}`, `{"key":"a","input":"x"}`, `{"key":"a","input":{},"window_ms":20000}`, `nope`} {
		w, _ := adminDo(s, "POST", "/v1/admin/mailhold", adm, body)
		if w.Code != 400 {
			t.Fatalf("%s: %d", body, w.Code)
		}
	}
	if w, _ := adminDo(s, "POST", "/v1/admin/mailhold", "", `{}`); w.Code != 401 {
		t.Fatalf("no token: %d", w.Code)
	}
	if w, out := adminDo(s, "POST", "/v1/admin/mailhold/done", adm, `{"id":"9","n":1}`); w.Code != 200 || out["ok"] != false {
		t.Fatalf("done for nothing: %d %v", w.Code, out)
	}
}
