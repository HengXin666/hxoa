package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// 人员池镜像落盘 (HX-AIOA #2019): Hub 推来的 ctx_relay_agents (颁发人调度镜像 + 各网关直连地址与令牌) 按令牌哈希存进数据目录 (0600, 原子写),
// hxoad 重启后, 或 Hub 还没推镜像 / 上游没连上时, agents/src 与 fill 照落盘的那份直连网关答, 不再回 agents_wait / relay_down 让 CLI 回落 CF。
// 镜像最多用 relayDiskAge 内的 (调度状态按时刻判, 太旧不如回落); 网关地址与令牌不过期, 换了以 Hub 下一次推的为准。

const (
	relayDiskFile = "aioa-relay-agents.json"
	relayDiskAge  = 10 * time.Minute // 同读副本缓存最长存的时长
	relayDiskMax  = 64               // 最多记多少把令牌
)

// relayPersist 收到镜像帧时调 (按令牌哈希落盘)
type relayPersist func(key string, mirror json.RawMessage, gw []relayAgentsGw)

type relayDiskEntry struct {
	Mirror json.RawMessage `json:"mirror"`
	Gw     []relayAgentsGw `json:"gw"`
	At     int64           `json:"at"`
}

type relayDisk struct {
	mu   sync.Mutex
	path string
	m    map[string]relayDiskEntry
	save sync.Mutex
}

var relayDiskNow = time.Now

func (s *Server) relayDisk() *relayDisk {
	d := &s.aioa.disk
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.m == nil {
		d.m = map[string]relayDiskEntry{}
		if s.Store != nil {
			d.path = filepath.Join(s.Store.DataDir(), relayDiskFile)
			if b, err := os.ReadFile(d.path); err == nil {
				json.Unmarshal(b, &d.m)
			}
		}
	}
	return d
}

// put 记下这把令牌最新一份镜像与网关清单; 和存的一样不写盘。
func (d *relayDisk) put(key string, mirror json.RawMessage, gw []relayAgentsGw) {
	d.mu.Lock()
	old, had := d.m[key]
	same := had && string(old.Mirror) == string(mirror) && gwSame(old.Gw, gw)
	d.m[key] = relayDiskEntry{Mirror: mirror, Gw: gw, At: relayDiskNow().UnixMilli()}
	if !had && len(d.m) > relayDiskMax {
		oldest, at := "", int64(0)
		for k, e := range d.m {
			if k != key && (oldest == "" || e.At < at) {
				oldest, at = k, e.At
			}
		}
		delete(d.m, oldest)
	}
	raw, _ := json.Marshal(d.m)
	path := d.path
	d.mu.Unlock()
	if same || path == "" {
		return
	}
	d.save.Lock()
	defer d.save.Unlock()
	tmp := path + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		os.Rename(tmp, path)
	}
}

// get 落盘的那份: 镜像超过 relayDiskAge 的不给镜像 (网关清单照给)。
func (d *relayDisk) get(key string) (mirror json.RawMessage, gw []relayAgentsGw, at int64, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.m[key]
	if !ok {
		return nil, nil, 0, false
	}
	if relayDiskNow().Sub(time.UnixMilli(e.At)) > relayDiskAge {
		return nil, e.Gw, e.At, true
	}
	return e.Mirror, e.Gw, e.At, true
}

// drop 令牌吊销 (4401) 时连落盘的一起删。
func (d *relayDisk) drop(key string) {
	d.mu.Lock()
	if _, ok := d.m[key]; !ok {
		d.mu.Unlock()
		return
	}
	delete(d.m, key)
	raw, _ := json.Marshal(d.m)
	path := d.path
	d.mu.Unlock()
	if path == "" {
		return
	}
	d.save.Lock()
	defer d.save.Unlock()
	tmp := path + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		os.Rename(tmp, path)
	}
}

func gwSame(a, b []relayAgentsGw) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
