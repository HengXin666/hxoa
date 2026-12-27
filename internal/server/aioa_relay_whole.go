package server

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// 人员池读副本直取整份额度 (HX-AIOA #1766): CLI 带 quota=1 取副本包时, hxoad 照主 DO 的 cachedQuota 取网关整份 GET /quota:
// 30 秒内取过的直接用, 同一网关同时只有一个在飞, 最多等 8 秒, 没回先给上一份并标 pending, 在飞的照常取完进缓存;
// 取到的整份连同这个网关在 额度用完 分组里的 Agent 攒进下一批 ctx_relay_quota 交回主 DO (记读数, 判越线), 不新增轮询。

const (
	relayWholeTTL   = 30 * time.Second // 同 HX-AIOA QUOTA_TTL_MS
	relayWholeWait  = 8 * time.Second  // 同 HX-AIOA QUOTA_WAIT_MS
	relayWholeLimit = 60 * time.Second // 同 HX-AIOA QUOTA_MS
	relayOutLeaf    = "额度用完"           // 同 HX-AIOA CTX_QUOTA_OUT_LEAF
)

// relayWhole 交回主 DO 的一份整份额度: accounts 是网关原样回的 /quota, out 是这个网关在 额度用完 分组里的 Agent
type relayWhole struct {
	Gateway  string          `json:"gateway"`
	Accounts json.RawMessage `json:"accounts"`
	At       int64           `json:"at"`
	Out      []string        `json:"out"`
}

type relayWholeSlot struct {
	at     int64
	body   json.RawMessage
	sent   int64 // 交回过的那份的时刻
	flight chan struct{}
	wait   chan struct{} // 没等到的那次在飞 (取完后交回主 DO)
	err    *string       // 最近一次在飞的失败原因 (只给等它的)
}

var relayWholes = struct {
	sync.Mutex
	m map[string]*relayWholeSlot
}{m: map[string]*relayWholeSlot{}}

// relayWholeGet 取一个网关的整份额度: body 是这份 (pending 时是上一份, 可能为空), errMsg 非空是这次取失败 (照主 DO 回落)
func relayWholeGet(g relayAgentsGw) (body json.RawMessage, at int64, pending bool, errMsg *string, slot *relayWholeSlot) {
	key := g.ID + "|" + g.Base + "|" + g.Token
	relayWholes.Lock()
	s := relayWholes.m[key]
	if s == nil {
		s = &relayWholeSlot{}
		relayWholes.m[key] = s
	}
	if s.body != nil && time.Since(time.UnixMilli(s.at)) < relayWholeTTL {
		body, at = s.body, s.at
		relayWholes.Unlock()
		return body, at, false, nil, s
	}
	if s.flight == nil {
		f := make(chan struct{})
		s.flight = f
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), relayWholeLimit)
			defer cancel()
			b, msg, _ := relayGwGet(ctx, g, "/quota", relayWholeLimit)
			relayWholes.Lock()
			if msg == nil {
				s.body, s.at, s.err = b, time.Now().UnixMilli(), nil
			} else {
				s.err = msg
			}
			s.flight = nil
			relayWholes.Unlock()
			close(f)
		}()
	}
	f := s.flight
	relayWholes.Unlock()
	t := time.NewTimer(relayWholeWait)
	defer t.Stop()
	select {
	case <-f:
	case <-t.C:
		relayWholes.Lock()
		defer relayWholes.Unlock()
		s.wait = f
		return s.body, s.at, true, nil, s
	}
	relayWholes.Lock()
	defer relayWholes.Unlock()
	if s.err != nil && (s.body == nil || time.Since(time.UnixMilli(s.at)) >= relayWholeTTL) {
		return nil, 0, false, s.err, s
	}
	return s.body, s.at, false, nil, s
}

// relayOutOf 网关工作区里在 额度用完 分组的 Agent (同主 DO outAgents: 分组名是这个叶子)
func relayOutOf(ws json.RawMessage) []string {
	var raw struct {
		Workspace *struct {
			Groups []struct{ ID, Name string } `json:"groups"`
			Bots   []struct {
				ID      string `json:"id"`
				GroupID string `json:"groupId"`
			} `json:"bots"`
		} `json:"workspace"`
		Groups []struct{ ID, Name string } `json:"groups"`
		Bots   []struct {
			ID      string `json:"id"`
			GroupID string `json:"groupId"`
		} `json:"bots"`
	}
	out := []string{}
	if json.Unmarshal(ws, &raw) != nil {
		return out
	}
	groups, bots := raw.Groups, raw.Bots
	if raw.Workspace != nil {
		groups, bots = raw.Workspace.Groups, raw.Workspace.Bots
	}
	leaf := map[string]bool{}
	for _, g := range groups {
		if g.Name == relayOutLeaf {
			leaf[g.ID] = true
		}
	}
	for _, b := range bots {
		if b.ID != "" && leaf[b.GroupID] {
			out = append(out, b.ID)
		}
	}
	return out
}

// handBackWhole 这份整份还没交回过就排进下一批 (同一份只交一次)
func (u *relayUp) handBackWhole(s *relayWholeSlot, gw string, ws json.RawMessage) {
	relayWholes.Lock()
	if s.body == nil || s.sent >= s.at {
		relayWholes.Unlock()
		return
	}
	s.sent = s.at
	x := relayWhole{Gateway: gw, Accounts: s.body, At: s.at, Out: relayOutOf(ws)}
	relayWholes.Unlock()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state == linkDead {
		return
	}
	if u.agents.whole == nil {
		u.agents.whole = map[string]relayWhole{}
	}
	u.agents.whole[gw] = x
	u.armQuotaLocked()
}

func (s *relayWholeSlot) waitOf() chan struct{} {
	relayWholes.Lock()
	defer relayWholes.Unlock()
	return s.wait
}
