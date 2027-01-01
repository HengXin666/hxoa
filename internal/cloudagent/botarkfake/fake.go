// Package botarkfake is a small in-memory BotArk REST v1 for tests and smoke
// runs. A reply moves one step each time its session's messages are read.
package botarkfake

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

type obj = map[string]any

// Fake is the server; set fields before serving.
type Fake struct {
	Token   string
	Bots    []obj
	HasStop bool
	// Reply gives the successive states of the reply to text; nil echoes
	// after one step with a running tool.
	Reply func(text string) []obj

	mu      sync.Mutex
	n       int
	clock   int64
	msgs    map[string][]obj // by account/session
	pending []*pending
	Posts   []Post
	Stops   []string
}

// Post is one message a caller sent.
type Post struct {
	Account, Session, Text string
}

type pending struct {
	key   string
	id    string
	steps []obj
	at    int // next step; the message is in msgs once at > 0
}

// New is a fake with one Hark bot on account acc1, session s0.
func New(token string) *Fake {
	return &Fake{Token: token, Bots: []obj{{"id": "hark1", "name": "Hark", "platformId": "hark", "activeAccountId": "acc1", "activeSessionId": "s0", "activeSessionTitle": "main"}}}
}

func (f *Fake) next(prefix string) string {
	f.n++
	return prefix + strconv.Itoa(f.n)
}

func (f *Fake) now() int64 {
	f.clock += 1000
	return 1767000000000 + f.clock
}

// Seed puts messages into a session as they are.
func (f *Fake) Seed(account, session string, msgs ...obj) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.msgs == nil {
		f.msgs = map[string][]obj{}
	}
	k := account + "/" + session
	for _, m := range msgs {
		if _, ok := m["createdAt"]; !ok {
			m["createdAt"] = f.now()
		}
		f.msgs[k] = append(f.msgs[k], m)
	}
}

// Sent is a copy of every message callers sent.
func (f *Fake) Sent() []Post {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Post(nil), f.Posts...)
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	write(w, status, obj{"ok": false, "error": obj{"code": code, "message": msg}})
}

func (f *Fake) defaultReply(text string) []obj {
	line := strings.TrimSpace(text)
	if i := strings.LastIndex(line, "\n"); i >= 0 {
		line = line[i+1:]
	}
	return []obj{
		{"role": "assistant", "text": "", "toolCalls": []any{obj{"name": "search", "status": "running"}}},
		{"role": "assistant", "text": "echo: " + line, "toolCalls": []any{obj{"name": "search", "status": "completed", "summary": "1 hit"}}},
	}
}

func (f *Fake) post(account, session, text string) string {
	if f.msgs == nil {
		f.msgs = map[string][]obj{}
	}
	k := account + "/" + session
	id := f.next("m")
	f.msgs[k] = append(f.msgs[k], obj{"id": id, "role": "user", "text": text, "createdAt": f.now()})
	f.Posts = append(f.Posts, Post{account, session, text})
	steps := f.defaultReply(text)
	if f.Reply != nil {
		steps = f.Reply(text)
	}
	if len(steps) > 0 {
		f.pending = append(f.pending, &pending{key: k, id: f.next("r"), steps: steps})
	}
	return id
}

// advance moves every reply of session k one step.
func (f *Fake) advance(k string) {
	for _, p := range f.pending {
		if p.key != k || p.at >= len(p.steps) {
			continue
		}
		m := obj{}
		for key, v := range p.steps[p.at] {
			m[key] = v
		}
		m["id"] = p.id
		list := f.msgs[k]
		found := false
		for i := range list {
			if list[i]["id"] == p.id {
				m["createdAt"] = list[i]["createdAt"]
				list[i], found = m, true
			}
		}
		if !found {
			m["createdAt"] = f.now()
			f.msgs[k] = append(list, m)
		}
		p.at++
	}
}

func (f *Fake) bot(id string) obj {
	for _, b := range f.Bots {
		if b["id"] == id {
			return b
		}
	}
	return nil
}

// ServeHTTP answers /api/v1/*.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1"), "/"), "/")
	if len(p) == 1 && p[0] == "health" {
		write(w, 200, obj{"ok": true, "app": "botark", "api": "v1", "version": "9.9.9"})
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.Token {
		fail(w, 401, "unauthorized", "API 密钥无效或已失效")
		return
	}
	var body obj
	if r.Method == "POST" {
		json.NewDecoder(r.Body).Decode(&body)
	}
	text, _ := body["text"].(string)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case len(p) == 1 && p[0] == "workspace" && r.Method == "GET":
		write(w, 200, obj{"ok": true, "workspace": obj{"bots": f.Bots}})
	case len(p) == 1 && p[0] == "bots" && r.Method == "GET":
		write(w, 200, obj{"ok": true, "bots": f.Bots})
	case len(p) == 3 && p[0] == "bots" && p[2] == "messages" && r.Method == "POST":
		b := f.bot(p[1])
		if b == nil {
			fail(w, 404, "bot_not_found", "Bot 不存在")
			return
		}
		acc, _ := b["activeAccountId"].(string)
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
		id := f.next("s")
		if f.msgs == nil {
			f.msgs = map[string][]obj{}
		}
		f.msgs[p[1]+"/"+id] = []obj{}
		write(w, 200, obj{"ok": true, "accountId": p[1], "project": obj{"id": id, "title": body["title"], "kind": "project"}})
	case len(p) == 5 && p[0] == "accounts" && p[2] == "projects" && p[4] == "messages" && r.Method == "GET":
		k := p[1] + "/" + p[3]
		f.advance(k)
		list := f.msgs[k]
		if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n < len(list) {
			list = list[len(list)-n:]
		}
		write(w, 200, obj{"ok": true, "accountId": p[1], "projectId": p[3], "messages": list})
	case len(p) == 5 && p[0] == "accounts" && p[2] == "projects" && p[4] == "messages" && r.Method == "POST":
		write(w, 200, obj{"ok": true, "accepted": true, "accountId": p[1], "projectId": p[3], "messageId": f.post(p[1], p[3], text)})
	case len(p) == 5 && p[0] == "accounts" && p[2] == "projects" && p[4] == "stop" && r.Method == "POST" && f.HasStop:
		f.Stops = append(f.Stops, p[1]+"/"+p[3])
		write(w, 200, obj{"ok": true})
	default:
		fail(w, 404, "not_found", "接口不存在")
	}
}
