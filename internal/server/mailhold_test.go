package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	a := park(t, ctx, srv, adm, "a", 5000, false)
	b := park(t, ctx, srv, adm, "b", 5000, false)
	c := park(t, ctx, srv, adm, "c", 5000, true)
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

// The Worker reaches hxoad through Cloudflare and the WAF on the VPS (nginx-like): it passes the
// response headers on only together with body bytes. Headers alone (#2021 as shipped) sat there until
// the batch closed, the Worker gave up after 3 s and every mail went the old way 3 s late.
// holdHeadProxy forwards like that hop does, so hxoad must send a body byte right away.
func holdHeadProxy(t *testing.T, upstream string) *httptest.Server {
	t.Helper()
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, upstream+r.URL.Path, r.Body)
		req.Header = r.Header.Clone()
		res, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer res.Body.Close()
		first := make([]byte, 1)
		n, _ := io.ReadFull(res.Body, first) // headers wait for the first body byte
		for k, v := range res.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(res.StatusCode)
		w.Write(first[:n])
		w.(http.Flusher).Flush()
		io.Copy(w, res.Body)
	}))
	t.Cleanup(px.Close)
	return px
}

func TestMailHoldHeadersThroughProxy(t *testing.T) {
	srv, adm, _ := holdSetup(t)
	px := holdHeadProxy(t, srv.URL)
	t0 := time.Now()
	a := park(t, context.Background(), px, adm, "a", 1500, false)
	if d := a.headAt.Sub(t0); d > 500*time.Millisecond {
		t.Fatalf("headers through a proxy took %v, want them before the window closes", d)
	}
	r := wait(t, a, 4*time.Second)
	if r.Lead == "" || keys(r.Items) != "a" {
		t.Fatalf("reply %+v", r)
	}
	if !holdDone(t, srv, adm, r.Lead, 1) {
		t.Fatal("done not taken")
	}
	b := park(t, context.Background(), px, adm, "b", 0, true)
	if r := wait(t, b, 2*time.Second); r.Lead == "" || keys(r.Items) != "b" {
		t.Fatalf("urgent reply through proxy %+v", r)
	}
}

func TestMailHoldNoReportFallsBack(t *testing.T) {
	srv, adm, _ := holdSetup(t)
	ctx := context.Background()
	a := park(t, ctx, srv, adm, "a", 5000, false)
	b := park(t, ctx, srv, adm, "b", 5000, true)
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

// gaveUp waits until hxoad has seen the parked request for key end.
func gaveUp(t *testing.T, s *Server, key string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		s.mailHold.mu.Lock()
		seen := false
		if b := s.mailHold.open; b != nil {
			for _, m := range b.held {
				seen = seen || m.item.Key == key && m.gone()
			}
		}
		s.mailHold.mu.Unlock()
		if seen {
			return
		}
	}
	t.Fatalf("hxoad never saw %s give up", key)
}

func TestMailHoldDropsRequestsThatGaveUp(t *testing.T) {
	srv, adm, s := holdSetup(t)
	gone, cancel := context.WithCancel(context.Background())
	park(t, gone, srv, adm, "a", 5000, false)
	b := park(t, context.Background(), srv, adm, "b", 5000, false)
	cancel()
	gaveUp(t, s, "a")
	park(t, context.Background(), srv, adm, "c", 0, true)
	r := wait(t, b, time.Second)
	if keys(r.Items) != "b,c" || r.Lead == "" {
		t.Fatalf("a gave up and delivers itself; b leads: %+v", r)
	}
	holdDone(t, srv, adm, r.Lead, 2)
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
