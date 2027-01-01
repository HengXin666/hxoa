package cloudagent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Push delivery knobs; tests shorten PushRetry.
var (
	PushTries = 3
	PushRetry = time.Second
)

// pushConfig is A2A's PushNotificationConfig.
type pushConfig struct {
	ID             string `json:"id,omitempty"`
	URL            string `json:"url"`
	Token          string `json:"token,omitempty"`
	Authentication *struct {
		Schemes     []string `json:"schemes"`
		Credentials string   `json:"credentials,omitempty"`
	} `json:"authentication,omitempty"`
}

func (p *pushConfig) check() *rpcError {
	u, err := url.Parse(p.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return rpcErr(rpcParams, "pushNotificationConfig.url 要是 http:// 或 https:// 地址")
	}
	return nil
}

type taskPush struct {
	TaskID string      `json:"taskId"`
	Config *pushConfig `json:"pushNotificationConfig"`
}

func (a *A2A) pushSet(ctx context.Context, c Call, raw json.RawMessage) (any, *rpcError) {
	var p taskPush
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil || p.TaskID == "" || p.Config == nil {
		return nil, rpcErr(rpcParams, "params 要有 taskId 和 pushNotificationConfig")
	}
	if e := p.Config.check(); e != nil {
		return nil, e
	}
	if _, e := a.mine(ctx, c, p.TaskID); e != nil {
		return nil, e
	}
	t, ok := a.tasks.update(p.TaskID, func(x *task) { x.push = p.Config })
	if !ok {
		return nil, rpcErr(rpcTaskNotFound, "Task not found: "+p.TaskID)
	}
	if t.state.Terminal() {
		go a.deliver(t.id)
	}
	return taskPush{TaskID: t.id, Config: t.push}, nil
}

func (a *A2A) pushGet(ctx context.Context, c Call, raw json.RawMessage) (any, *rpcError) {
	t, e := a.lookup(ctx, c, raw)
	if e != nil {
		return nil, e
	}
	if t.push == nil {
		return nil, rpcErr(rpcTaskNotFound, "Task "+t.id+" 没有设推送")
	}
	return taskPush{TaskID: t.id, Config: t.push}, nil
}

// changed moves the unfinished tasks of a session along with its cache and
// the dispatched agent's progress, pushing each change to its webhook.
func (a *A2A) changed(gw, key string) {
	ts := a.tasks.onSession(gw, key)
	if len(ts) == 0 {
		return
	}
	h, err := a.Svc.hubByID(gw)
	if err != nil {
		return
	}
	list, _ := h.cached(key)
	note := a.Svc.progressText(gw, key)
	for _, t := range ts {
		o := a.Svc.outcome(gw, key, list, t.id)
		cur, _ := a.tasks.update(t.id, func(x *task) {
			if !same(o, Outcome{Reply: x.reply, Pending: !x.state.Terminal()}) || x.note != note {
				x.apply(o)
				x.note = note
				x.ver++
			}
		})
		if cur.push != nil && cur.ver != t.ver {
			go a.deliver(t.id)
		}
	}
}

var pushLocks sync.Map // task id -> *sync.Mutex

// deliver POSTs the task's newest state to its webhook, in order, a few tries.
func (a *A2A) deliver(id string) {
	mu, _ := pushLocks.LoadOrStore(id, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	t, ok := a.tasks.get(id)
	if !ok || t.push == nil || t.sent >= t.ver && t.sentOnce {
		return
	}
	body, _ := json.Marshal(t.wire())
	hc := a.Svc.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	for i := 0; i < PushTries; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), Timeout)
		req, _ := http.NewRequestWithContext(ctx, "POST", t.push.URL, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if t.push.Token != "" {
			req.Header.Set("X-A2A-Notification-Token", t.push.Token)
		}
		if au := t.push.Authentication; au != nil && au.Credentials != "" && len(au.Schemes) > 0 {
			req.Header.Set("Authorization", au.Schemes[0]+" "+au.Credentials)
		}
		resp, err := hc.Do(req)
		cancel()
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 300 {
				a.tasks.update(id, func(x *task) { x.sent, x.sentOnce = t.ver, true })
				return
			}
		}
		time.Sleep(PushRetry * time.Duration(i+1))
	}
}
