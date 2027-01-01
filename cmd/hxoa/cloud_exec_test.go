package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

func noStdin() (string, bool, error) { return "", false, nil }
func pipeHi() (string, bool, error)  { return "hi from pipe", true, nil }
func exitCode(err error) int {
	var ee *exitErr
	if errors.As(err, &ee) {
		return ee.code
	}
	if err != nil {
		return 1
	}
	return 0
}

func TestParseExecFlags(t *testing.T) {
	o, _, err := parseExec([]string{"-p", "-a", "hark1", "--cd", "wsB", "--title", "T", "--timeout", "60", "--json", "fix", "it"}, noStdin)
	if err != nil || o.agent != "hark1" || o.ws != "wsB" || o.title != "T" || o.timeout != 60 || o.format != "stream-json" || o.prompt != "fix it" {
		t.Fatal(err, o)
	}
	if o, _, _ := parseExec([]string{"-r", "acc1/s1", "--output-format", "json", "x"}, noStdin); o.resume != "acc1/s1" || o.format != "json" || o.timeout != 1800 {
		t.Fatal(o)
	}
	if o, _, err := parseExec([]string{"-"}, pipeHi); err != nil || o.prompt != "hi from pipe" {
		t.Fatal(err, o)
	}
	if o, _, err := parseExec(nil, pipeHi); err != nil || o.prompt != "hi from pipe" {
		t.Fatal("piped stdin without a prompt", err, o)
	}
	if o, _, err := parseExec([]string{"--no-workspace", "--bg", "x"}, noStdin); err != nil || !o.noWS || !o.bg {
		t.Fatal(err, o)
	}
	for _, bad := range [][]string{
		nil, {"-r", "a/b", "-c", "x"}, {"--output-format", "yaml", "x"}, {"--json", "--output-format", "json", "x"},
		{"-C", ".", "--no-workspace", "x"}, {"-c", "-C", ".", "x"}, {"-r", "s1", "--no-workspace", "x"}, {"x", "-C"}, {"--timeout", "0", "x"},
	} {
		if _, _, err := parseExec(bad, noStdin); exitCode(err) != 2 {
			t.Fatal(bad, err)
		}
	}
}

// fakeHxoad answers the cloud routes exec uses; replies steps through reply states.
type fakeHxoad struct {
	mu      sync.Mutex
	agents  []proto.CloudAgent
	items   []proto.CloudItem
	replies []proto.CloudReply
	reads   int
	newReq  *proto.CloudNewReq
	sendReq *proto.CloudSendReq
	connect bool     // a new session answers with a stand-in whose task waits for the agent
	asked   []string // the message_id of each reply read
}

func (f *fakeHxoad) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	enc := json.NewEncoder(w)
	switch r.URL.Path {
	case "/v1/cloud/agents":
		enc.Encode(map[string]any{"agents": f.agents})
	case "/v1/cloud/status":
		enc.Encode(proto.CloudStatus{Items: f.items})
	case "/v1/cloud/sessions":
		f.newReq = &proto.CloudNewReq{}
		json.NewDecoder(r.Body).Decode(f.newReq)
		if f.connect {
			enc.Encode(proto.CloudSent{Account: "acc1", Session: "s9", MessageID: "task-m1", TokenID: "tk", CloudReply: proto.CloudReply{Pending: true, Connecting: 1767000000000}})
			break
		}
		enc.Encode(proto.CloudSent{Account: "acc1", Session: "s9", MessageID: "m1", TokenID: "tk"})
	case "/v1/cloud/send":
		f.sendReq = &proto.CloudSendReq{}
		json.NewDecoder(r.Body).Decode(f.sendReq)
		enc.Encode(proto.CloudSent{Account: f.sendReq.Account, Session: f.sendReq.Session, MessageID: "m2"})
	case "/v1/cloud/reply":
		i := min(f.reads, len(f.replies)-1)
		f.reads++
		f.asked = append(f.asked, r.URL.Query().Get("message_id"))
		enc.Encode(f.replies[i])
	default:
		http.NotFound(w, r)
	}
}

func replySteps(final proto.CloudReply) []proto.CloudReply {
	return []proto.CloudReply{
		{Pending: true, FP: "a", Reply: &proto.CloudMessage{Tools: []proto.CloudTool{{Name: "search", Status: "running"}}},
			Progress: &proto.CloudProgress{Plan: []proto.CloudStep{{ID: "p1", Title: "读代码"}}, Current: "p1"}},
		final,
	}
}

func runExec(t *testing.T, f *fakeHxoad, args ...string) (string, string, int) {
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := &config{Base: srv.URL, Token: "hx_x"}
	out, errs, err := captured(func() error { return cmdCloud(c, append([]string{"exec"}, args...)) })
	if err != nil {
		errs += "hxoa: " + err.Error() + "\n"
	}
	return out, errs, exitCode(err)
}

var hark = proto.CloudAgent{ID: "hark1", Name: "Hark", Account: "acc1", Session: "s0"}

func done(text string) proto.CloudReply {
	return proto.CloudReply{FP: "b", Reply: &proto.CloudMessage{Text: text, Tools: []proto.CloudTool{{Name: "search", Status: "done"}}}}
}

func TestExecOutputs(t *testing.T) {
	f := &fakeHxoad{agents: []proto.CloudAgent{hark}, replies: replySteps(done("echo: hi"))}
	out, errs, code := runExec(t, f, "hi")
	if code != 0 || out != "echo: hi\n" || !strings.Contains(errs, "工具 search running") || f.newReq.Agent != "hark1" || f.newReq.Workspace != "" || f.newReq.NoWorkspace {
		t.Fatal(code, out, errs, f.newReq)
	}
	if f.sendReq != nil {
		t.Fatal("exec without -r/-c sent to the agent's current session instead of opening a new one", f.sendReq)
	}
	f = &fakeHxoad{agents: []proto.CloudAgent{hark}, replies: replySteps(done("echo: hi"))}
	out, _, code = runExec(t, f, "--output-format", "json", "-C", "wsB", "hi")
	var res map[string]any
	if json.Unmarshal([]byte(out), &res) != nil || code != 0 || res["type"] != "result" || res["subtype"] != "success" || res["is_error"] != false ||
		res["result"] != "echo: hi" || res["session_id"] != "acc1/s9" || res["message_id"] != "m1" || res["duration_ms"] == nil || f.newReq.Workspace != "wsB" {
		t.Fatal(code, out)
	}
	f = &fakeHxoad{agents: []proto.CloudAgent{hark}, replies: replySteps(done("echo: hi"))}
	out, _, _ = runExec(t, f, "--json", "hi")
	var types []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(l), &ev); err != nil || ev["session_id"] != "acc1/s9" {
			t.Fatal(l)
		}
		types = append(types, ev["type"].(string))
		if ev["type"] == "assistant" && ev["message"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"] != "echo: hi" {
			t.Fatal(l)
		}
	}
	if strings.Join(types, " ") != "system tool progress tool assistant result" {
		t.Fatal(types, out)
	}
}

func TestExecExitCodes(t *testing.T) {
	f := &fakeHxoad{agents: []proto.CloudAgent{hark}, replies: replySteps(proto.CloudReply{FP: "c", Error: "boom", Reply: &proto.CloudMessage{Text: "boom"}})}
	if out, errs, code := runExec(t, f, "--output-format", "json", "hi"); code != 1 || !strings.Contains(out, `"is_error":true`) || !strings.Contains(errs, "boom") {
		t.Fatal(code, out, errs)
	}
	f = &fakeHxoad{agents: []proto.CloudAgent{hark}, replies: []proto.CloudReply{{Pending: true, FP: "a"}}}
	if out, errs, code := runExec(t, f, "--timeout", "1", "hi"); code != 5 || out != "" || !strings.Contains(errs, "hxoa cloud exec -r acc1/s9") {
		t.Fatal(code, out, errs)
	}
	f = &fakeHxoad{agents: []proto.CloudAgent{hark, {ID: "dot1", Name: "Dot"}}}
	if _, errs, code := runExec(t, f, "hi"); code != 2 || !strings.Contains(errs, "dot1 (Dot)") {
		t.Fatal(code, errs)
	}
	f = &fakeHxoad{agents: []proto.CloudAgent{hark}}
	if out, _, code := runExec(t, f, "--bg", "hi"); code != 0 || out != "m1\n" || f.reads != 0 {
		t.Fatal(code, out)
	}
}

func TestExecResumeAndContinue(t *testing.T) {
	items := []proto.CloudItem{
		{MessageID: "m8", Gateway: "g1", Account: "acc2", Session: "s7", Agent: "Dot"},
		{MessageID: "m5", Gateway: "g1", Account: "acc1", Session: "s4", Agent: "Hark"},
		{MessageID: "m3", Gateway: "g1", Account: "acc1", Session: "s2", Agent: "Hark"},
	}
	agents := []proto.CloudAgent{hark, {ID: "dot1", Name: "Dot", Account: "acc2"}}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-r", "acc1/s1", "x"}, "acc1/s1"},
		{[]string{"--resume", "s2", "x"}, "acc1/s2"},
		{[]string{"-r", "s0", "x"}, "acc1/s0"}, // an agent's current session
		{[]string{"-c", "-a", "Hark", "x"}, "acc1/s4"},
		{[]string{"--continue", "-a", "dot1", "x"}, "acc2/s7"},
	} {
		f := &fakeHxoad{agents: agents, items: items, replies: []proto.CloudReply{done("ok")}}
		if out, errs, code := runExec(t, f, c.args...); code != 0 || out != "ok\n" || f.newReq != nil || f.sendReq.Account+"/"+f.sendReq.Session != c.want {
			t.Fatal(c.args, code, out, errs, f.sendReq)
		}
	}
	twice := append(items, proto.CloudItem{MessageID: "m9", Gateway: "g1", Account: "acc2", Session: "s2", Agent: "Dot"})
	if _, errs, code := runExec(t, &fakeHxoad{agents: agents, items: twice}, "-r", "s2", "x"); code != 2 || !strings.Contains(errs, "多个账号") {
		t.Fatal(code, errs)
	}
	if _, _, code := runExec(t, &fakeHxoad{agents: agents, items: items}, "-r", "nope", "x"); code != 4 {
		t.Fatal(code)
	}
	if _, errs, code := runExec(t, &fakeHxoad{agents: []proto.CloudAgent{hark}}, "-c", "x"); code != 4 || !strings.Contains(errs, "去掉 -c") {
		t.Fatal(code, errs)
	}
}

func TestCompact(t *testing.T) {
	for n, want := range map[float64]string{0: "0", 120: "120", 999: "999", 1000: "1K", 1880: "1.88K", 2000: "2K", 12345: "12.3K", 9.4e6: "9.4M", 1.2e7: "12M", 3.5e9: "3.5B", 0.5: "0.5"} {
		if got := compact(n); got != want {
			t.Fatal(n, got, want)
		}
	}
	a := proto.CloudAccount{Quota: []proto.CloudMeter{{Label: "今日额度", Used: 1880, Limit: 2000}}}
	if got := quotaLine(a); got != "  今日额度 已用 1.88K / 2K, 剩 120" {
		t.Fatal(got)
	}
}

// A new session's task waits for the agent to connect: exec says so, blocks
// through it, and its output names the task message and its reply only.
func TestExecWaitsForConnect(t *testing.T) {
	steps := func() []proto.CloudReply {
		return append([]proto.CloudReply{{Pending: true, Connecting: 1767000000000, FP: "w"}, {Pending: true, MessageID: "m7", FP: "x"}}, replySteps(done("echo: task"))...)
	}
	f := &fakeHxoad{agents: []proto.CloudAgent{hark}, connect: true, replies: steps()}
	out, errs, code := runExec(t, f, "--output-format", "json", "hi")
	var res map[string]any
	if json.Unmarshal([]byte(out), &res) != nil || code != 0 || res["message_id"] != "m7" || res["result"] != "echo: task" {
		t.Fatal(code, out, errs)
	}
	if !strings.Contains(errs, "等 Hark 连上本地工作区") || !strings.Contains(errs, "任务已发出") || !strings.Contains(errs, "message_id m7") || strings.Contains(errs, "message_id task-m1") {
		t.Fatal(errs)
	}
	if f.asked[0] != "task-m1" || f.asked[len(f.asked)-1] != "m7" {
		t.Fatal(f.asked)
	}
	f = &fakeHxoad{agents: []proto.CloudAgent{hark}, connect: true, replies: steps()}
	out, _, _ = runExec(t, f, "--json", "hi")
	first := strings.SplitN(out, "\n", 2)[0]
	if !strings.Contains(first, `"subtype":"init"`) || !strings.Contains(first, `"message_id":"m7"`) {
		t.Fatal("the init event names the task message:", first)
	}
}
