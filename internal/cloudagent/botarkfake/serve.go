package botarkfake

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ServeHTTP answers /api/v1/* and the /_fake/* knobs.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/_fake/") {
		f.control(w, r)
		return
	}
	p := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1"), "/"), "/")
	if len(p) == 1 && p[0] == "health" {
		write(w, 200, obj{"ok": true, "app": "botark", "api": "v1", "version": "9.9.9"})
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.Token {
		fail(w, 401, "unauthorized", "API 密钥无效或已失效")
		return
	}
	route := r.Method + " " + p[len(p)-1]
	if len(p) == 3 && p[0] == "accounts" && p[2] == "projects" {
		route = r.Method + " projects"
	}
	if len(p) == 3 && p[0] == "accounts" && p[2] == "quota" {
		route = r.Method + " quota/" + p[1]
	}
	if len(p) == 1 && p[0] == "events" {
		f.count(route)
		f.events(w, r)
		return
	}
	if route == "GET quota" && len(p) == 1 {
		f.mu.Lock()
		d := f.QuotaAllDelay
		f.mu.Unlock()
		time.Sleep(d)
	}
	if len(p) == 3 && p[0] == "accounts" && p[2] == "quota" {
		f.mu.Lock()
		d := f.QuotaDelay
		f.mu.Unlock()
		select {
		case <-time.After(d):
		case <-r.Context().Done():
			return
		}
	}
	var body obj
	if r.Method == "POST" {
		json.NewDecoder(r.Body).Decode(&body)
	}
	text, _ := body["text"].(string)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[route]++
	switch {
	case len(p) == 1 && p[0] == "workspace" && r.Method == "GET":
		write(w, 200, obj{"ok": true, "workspace": f.snapshot()})
	case len(p) == 2 && p[0] == "workspace" && p[1] == "groups" && r.Method == "GET":
		write(w, 200, obj{"ok": true, "groupsRev": 1, "groups": f.snapshot()["groups"]})
	case len(p) == 1 && p[0] == "quota" && r.Method == "GET":
		rows := []obj{}
		for id := range f.Accounts {
			rows = append(rows, f.quotaRow(id))
		}
		write(w, 200, obj{"ok": true, "quotas": rows})
	case len(p) == 3 && p[0] == "accounts" && p[2] == "quota" && r.Method == "GET":
		row := f.quotaRow(p[1])
		if e, ok := row["error"].(obj); ok {
			fail(w, 503, e["code"].(string), e["message"].(string))
			return
		}
		write(w, 200, obj{"ok": true, "accountId": p[1], "platform": "hark", "quota": row["quota"]})
	case len(p) == 1 && p[0] == "bots" && r.Method == "GET":
		write(w, 200, obj{"ok": true, "bots": f.Bots})
	case len(p) == 3 && p[0] == "bots" && p[2] == "messages" && r.Method == "POST":
		b := f.bot(p[1])
		if b == nil {
			fail(w, 404, "bot_not_found", "Bot 不存在")
			return
		}
		acc, _ := b["activeAccountId"].(string)
		if f.locked(w, acc) {
			return
		}
		sess, _ := body["projectId"].(string)
		if sess == "" {
			sess, _ = b["activeSessionId"].(string)
		}
		write(w, 200, obj{"ok": true, "accepted": true, "accountId": acc, "projectId": sess, "messageId": f.post(acc, sess, text), "botId": p[1]})
	case len(p) == 3 && p[0] == "accounts" && p[2] == "projects" && r.Method == "GET":
		var rows []obj
		prefix := p[1] + "/"
		for k := range f.msgs {
			if strings.HasPrefix(k, prefix) {
				rows = append(rows, obj{"id": strings.TrimPrefix(k, prefix), "title": nil, "status": "idle"})
			}
		}
		write(w, 200, obj{"ok": true, "accountId": p[1], "projects": rows})
	case len(p) == 3 && p[0] == "accounts" && p[2] == "projects" && r.Method == "POST":
		if f.locked(w, p[1]) {
			return
		}
		if f.Fail502[p[1]] {
			w.Header().Set("Content-Type", "text/plain; charset=UTF-8")
			w.WriteHeader(502)
			w.Write([]byte("error code: 502"))
			return
		}
		id := f.next("s")
		if f.msgs == nil {
			f.msgs = map[string][]obj{}
		}
		f.msgs[p[1]+"/"+id] = []obj{}
		write(w, 200, obj{"ok": true, "accountId": p[1], "project": obj{"id": id, "title": body["title"], "kind": "project"}})
	case len(p) == 5 && p[0] == "accounts" && p[2] == "projects" && p[4] == "messages" && r.Method == "GET":
		list := f.msgs[p[1]+"/"+p[3]]
		if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n < len(list) {
			list = list[len(list)-n:]
		}
		write(w, 200, obj{"ok": true, "accountId": p[1], "projectId": p[3], "messages": list})
	case len(p) == 5 && p[0] == "accounts" && p[2] == "projects" && p[4] == "messages" && r.Method == "POST":
		if f.locked(w, p[1]) {
			return
		}
		write(w, 200, obj{"ok": true, "accepted": true, "accountId": p[1], "projectId": p[3], "messageId": f.post(p[1], p[3], text)})
	case len(p) == 5 && p[0] == "accounts" && p[2] == "projects" && p[4] == "stop" && r.Method == "POST" && f.HasStop:
		f.Stops = append(f.Stops, p[1]+"/"+p[3])
		write(w, 200, obj{"ok": true})
	default:
		fail(w, 404, "not_found", "接口不存在")
	}
}

// quotaRow is one /quota row; the caller holds f.mu.
func (f *Fake) quotaRow(id string) obj {
	switch q := f.Quota[id].(type) {
	case string:
		return obj{"accountId": id, "error": obj{"code": "quota_error", "message": q}}
	case nil:
		return obj{"accountId": id, "error": obj{"code": "quota_not_supported", "message": "该平台没有可查询的额度接口"}}
	default:
		return obj{"accountId": id, "platform": "hark", "quota": q}
	}
}

func (f *Fake) count(route string) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[route]++
	f.mu.Unlock()
}

// events is GET /api/v1/events: the snapshot, a replay after Last-Event-ID
// when it is still in the history (nothing otherwise), then live events.
func (f *Fake) events(w http.ResponseWriter, r *http.Request) {
	s := &sub{ch: make(chan []byte, 1024), done: make(chan struct{})}
	f.mu.Lock()
	if f.noEvt {
		f.mu.Unlock()
		http.Error(w, "events down", 503)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.WriteHeader(200)
	snap, _ := json.Marshal(obj{"type": "snapshot", "snapshot": f.snapshot()})
	w.Write([]byte("retry: 3000\n\nid: snapshot\nevent: snapshot\ndata: " + string(snap) + "\n\n"))
	if last := r.Header.Get("Last-Event-ID"); last != "" {
		for i, e := range f.hist {
			if e.id == last {
				for _, x := range f.hist[i+1:] {
					w.Write(x.payload)
				}
				break
			}
		}
	}
	if f.subs == nil {
		f.subs = map[*sub]bool{}
	}
	f.subs[s] = true
	f.mu.Unlock()
	fl, _ := w.(http.Flusher)
	if fl != nil {
		fl.Flush()
	}
	ping := f.PingEvery
	if ping <= 0 {
		ping = 20 * time.Second
	}
	t := time.NewTicker(ping)
	defer t.Stop()
	defer func() {
		f.mu.Lock()
		delete(f.subs, s)
		f.mu.Unlock()
	}()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.done:
			return
		case p := <-s.ch:
			w.Write(p)
		case <-t.C:
			w.Write([]byte(": ping\n\n"))
		}
		if fl != nil {
			fl.Flush()
		}
	}
}

// Knobs are the smoke run's controls, all POST /_fake/<knob>.
var Knobs = []string{"step", "drop?n=", "lose", "kill", "down?on=1|0", "lock?account=", "status?account=&status=", "groups", "calls", "hark?on=1|0", "fail502?account=&on=1|0", "accounts?n=", "posts"}

// control serves the knobs; an unknown one is 404 with the list.
func (f *Fake) control(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	knob := strings.TrimPrefix(r.URL.Path, "/_fake/")
	known := false
	for _, k := range Knobs {
		known = known || strings.SplitN(k, "?", 2)[0] == knob
	}
	if !known {
		fail(w, 404, "not_found", "没有 knob "+knob+", 有: "+strings.Join(Knobs, ", "))
		return
	}
	if r.Method != http.MethodPost {
		fail(w, 405, "method_not_allowed", "knob 用 POST /_fake/"+knob)
		return
	}
	switch knob {
	case "step":
		f.Step()
	case "drop":
		n, _ := strconv.Atoi(q.Get("n"))
		f.Drop(max(n, 1))
	case "lose":
		f.LoseHistory()
	case "kill":
		f.KillStreams()
	case "down":
		f.EventsDown(q.Get("on") != "0")
	case "lock":
		f.Lock(q.Get("account"))
	case "status":
		f.SetStatus(q.Get("account"), q.Get("status"))
	case "groups":
		f.TwoGroups()
	case "hark":
		f.mu.Lock()
		f.Hark = q.Get("on") != "0"
		f.mu.Unlock()
	case "fail502":
		f.mu.Lock()
		if f.Fail502 == nil {
			f.Fail502 = map[string]bool{}
		}
		f.Fail502[q.Get("account")] = q.Get("on") != "0"
		f.mu.Unlock()
	case "accounts":
		n, _ := strconv.Atoi(q.Get("n"))
		f.ManyAccounts(n)
	case "posts":
		write(w, 200, f.Sent())
		return
	case "calls":
		f.mu.Lock()
		defer f.mu.Unlock()
		write(w, 200, f.calls)
		return
	}
	write(w, 200, obj{"ok": true})
}
