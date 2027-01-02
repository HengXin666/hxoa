package cloudagent

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

type notes struct {
	mu   sync.Mutex
	list []string
}

func (n *notes) push(tok, msg string) {
	n.mu.Lock()
	n.list = append(n.list, tok+": "+msg)
	n.mu.Unlock()
}

func (n *notes) has(s string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return strings.Contains(strings.Join(n.list, "\n"), s)
}

func (n *notes) count(s string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return strings.Count(strings.Join(n.list, "\n"), s)
}

// An async send answers at once; the reply reaches the sender as a notice,
// or through an open wait, which then takes the notice's place.
func TestAsyncSendNoticeAndWait(t *testing.T) {
	svc, f, dir := setup(t)
	var n notes
	svc.Notify = n.push
	ctx := context.Background()
	out, err := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "one"}, "A")
	if err != nil || !out.Pending {
		t.Fatal(out, err)
	}
	f.Step()
	f.Step()
	eventually(t, "notice", func() bool {
		return n.has("A: 云 Agent Hark 回复了 " + out.MessageID + " (acc1/s0): echo: one; hxoa cloud reply acc1/s0 " + out.MessageID)
	})

	out2, _ := svc.Send(ctx, proto.CloudSendReq{Agent: "hark1", Text: "two"}, "A")
	done := make(chan proto.CloudWaited)
	go func() {
		w, _ := svc.WaitItems(ctx, "A", nil, 3*time.Second)
		done <- w
	}()
	time.Sleep(20 * time.Millisecond)
	f.Step()
	f.Step()
	w := <-done
	if !w.Done || len(w.Items) != 1 || w.Items[0].MessageID != out2.MessageID || w.Items[0].Reply != "echo: two" {
		t.Fatalf("%+v", w)
	}
	if n.has("回复了 " + out2.MessageID) {
		t.Fatal("a wait took the reply, the notice must not repeat it")
	}
	if _, err := svc.WaitItems(ctx, "A", []string{"nope"}, time.Second); err == nil {
		t.Fatal("unknown id accepted")
	}
	st, _ := os.Stat(filepath.Join(dir, PendingFile))
	if st == nil || st.Mode().Perm() != 0o600 {
		t.Fatal("pending file", st)
	}
}

// Followed items survive a restart and their follow-up resumes.
func TestPendingSurvivesRestart(t *testing.T) {
	svc, f, dir := setup(t)
	out, _ := svc.Send(context.Background(), proto.CloudSendReq{Agent: "hark1", Text: "later"}, "A")
	svc.Close()
	svc2, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	var n notes
	svc2.Notify = n.push
	f.Step()
	f.Step()
	eventually(t, "resumed", func() bool { return n.has("回复了 " + out.MessageID) })
}

// A dispatched agent's plan and steps reach its dispatcher; a quiet spell is flagged once.
func TestProgressNotices(t *testing.T) {
	old := StallAfter
	StallAfter = 100 * time.Millisecond
	defer func() { StallAfter = old }()
	svc, _, _ := setup(t)
	var n notes
	svc.Notify = n.push
	mk := func(name, title string) (InitPrompt, error) { return InitPrompt{Text: "init", TokenID: "tokB"}, nil }
	out, err := svc.NewSession(context.Background(), proto.CloudNewReq{Agent: "hark1", Workspace: "ws2", Text: "fix it"}, mk, "A")
	if err != nil || out.TokenID != "tokB" { // Linked may already be false: the prompt turn can settle first and send the task
		t.Fatal(out, err)
	}
	svc.Connected("tokB")
	eventually(t, "task sent", func() bool {
		return len(svc.Status(context.Background(), "A", "").Items) == 1 && svc.Status(context.Background(), "A", "").Items[0].Connecting == 0
	})
	k := out.Account + "/" + out.Session
	svc.NotePlan("tokB", []proto.CloudStep{{ID: "p1", Title: "读代码"}, {ID: "p2", Title: "改"}})
	if !n.has("A: 云 Agent Hark (" + k + ") 定了计划:\n  p1 读代码\n  p2 改\n理解有偏差就现在纠正") {
		t.Fatal(n.list)
	}
	svc.NoteStep("tokB", "p1", "start", "start")
	svc.NoteOp("tokB", "exec", "go test ./...", "")
	if !n.has("▶ p1 读代码") {
		t.Fatal(n.list)
	}
	eventually(t, "stalled", func() bool { return n.has("可能卡住") })
	time.Sleep(150 * time.Millisecond)
	if c := n.count("可能卡住"); c != 1 {
		t.Fatal("stalled notices", c)
	}
	st := svc.Status(context.Background(), "A", k)
	if len(st.Items) != 1 || st.Items[0].Progress == nil || st.Items[0].Progress.Current != "p1" || !st.Items[0].Progress.Stalled {
		t.Fatalf("%+v", st.Items)
	}
	if l := st.Items[0].Progress.Line(time.Now()); !strings.HasPrefix(l, "▶p1 读代码  ·p2 改; 最后 exec go test ./...") {
		t.Fatal(l)
	}
	svc.NoteOp("tokB", "read", "a.go", "")
	if svc.Status(context.Background(), "A", k).Items[0].Progress.Stalled {
		t.Fatal("an op must clear the stall")
	}
}

// A task with a push config has its final Task POSTed to the webhook.
func TestA2APushNotification(t *testing.T) {
	svc, f, _ := setup(t)
	got := make(chan map[string]any, 10)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-A2A-Notification-Token") != "tk" {
			t.Error("token header", r.Header)
		}
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		got <- m
	}))
	defer hook.Close()
	a := &A2A{Svc: svc}
	push := map[string]any{"url": hook.URL, "token": "tk"}
	if c := errCodeOf(rpc(t, a, "message/send", map[string]any{"message": msg("x", "s0"), "configuration": map[string]any{"pushNotificationConfig": map[string]any{"url": "ftp://h"}}})); c != -32602 {
		t.Fatal("ftp webhook accepted", c)
	}
	res := rpc(t, a, "message/send", map[string]any{"message": msg("hook me", "s0"), "configuration": map[string]any{"pushNotificationConfig": push}})["result"].(map[string]any)
	id := res["id"].(string)
	if g := rpc(t, a, "tasks/pushNotificationConfig/get", map[string]any{"id": id}); g["result"].(map[string]any)["pushNotificationConfig"].(map[string]any)["url"] != hook.URL {
		t.Fatal(g)
	}
	autostep(t, f)
	for end := time.After(3 * time.Second); ; {
		select {
		case m := <-got:
			if m["id"] == id && m["status"].(map[string]any)["state"] == "completed" {
				if m["artifacts"].([]any)[0].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"] != "echo: hook me" {
					t.Fatal(m)
				}
				return
			}
		case <-end:
			t.Fatal("no completed push")
		}
	}
}

// tasks/resubscribe streams from the task's current state to its final event.
func TestA2AResubscribe(t *testing.T) {
	svc, f, _ := setup(t)
	a := &A2A{Svc: svc}
	card, _ := a.Card(context.Background(), Call{Agent: "hark1"})
	if card.(map[string]any)["capabilities"].(map[string]any)["pushNotifications"] != true {
		t.Fatal(card)
	}
	res := rpc(t, a, "message/send", map[string]any{"message": msg("again", "s0")})["result"].(map[string]any)
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tasks/resubscribe", "params": map[string]any{"id": res["id"]}})
	pr, pw := io.Pipe()
	go func() {
		w := &pipeWriter{h: http.Header{}, w: pw}
		a.Serve(w, httptest.NewRequest("POST", "/a2a/g/hark1", strings.NewReader(string(b))), Call{Agent: "hark1", Init: anyInit})
		pw.Close()
	}()
	autostep(t, f)
	var last map[string]any
	sc := bufio.NewScanner(pr)
	for sc.Scan() {
		if line, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			var ev map[string]any
			json.Unmarshal([]byte(line), &ev)
			last = ev["result"].(map[string]any)
		}
	}
	if last["final"] != true || last["status"].(map[string]any)["state"] != "completed" {
		t.Fatal(last)
	}
}

type pipeWriter struct {
	h http.Header
	w io.Writer
}

func (p *pipeWriter) Header() http.Header         { return p.h }
func (p *pipeWriter) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeWriter) WriteHeader(int)             {}
