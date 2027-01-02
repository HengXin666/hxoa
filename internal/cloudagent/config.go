// Package cloudagent wraps BotArk's REST v1 API so local agents can drive its
// cloud agents: gateway config, the HTTP client, reply matching, waiting and
// an A2A JSON-RPC endpoint. The contract is docs/CLOUD_AGENT.md.
package cloudagent

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// MaxGateways caps how many gateways the config holds.
const MaxGateways = 20

// ConfigFile is the config's name inside the data dir.
const ConfigFile = "cloud-agent.json"

// Gateway is one BotArk instance. Token never leaves this package's store.
type Gateway struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Base    string `json:"base"`
	Token   string `json:"token"`
	AddedAt int64  `json:"added_at"`
	// Groups are the BotArk group ids whose agents may be dispatched; nil
	// is every group. Agents in no group are always dispatchable.
	Groups []string `json:"groups"`
}

// GatewayView is a gateway without its token.
type GatewayView struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Base    string   `json:"base"`
	AddedAt int64    `json:"added_at"`
	Groups  []string `json:"groups"`
}

// View drops the token.
func (g Gateway) View() GatewayView {
	return GatewayView{ID: g.ID, Name: g.Name, Base: g.Base, AddedAt: g.AddedAt, Groups: g.Groups}
}

// allows reports whether agents in group may be dispatched.
func (g Gateway) allows(group string) bool {
	if g.Groups == nil || group == "" {
		return true
	}
	for _, x := range g.Groups {
		if x == group {
			return true
		}
	}
	return false
}

type config struct {
	Enabled  bool      `json:"enabled"`
	Gateways []Gateway `json:"gateways"`
	// automatic reconnect, in minutes; nil is the default, 0 turns it off
	ReconnectAfterMin    *int `json:"reconnect_after_min,omitempty"`
	ReconnectCooldownMin *int `json:"reconnect_cooldown_min,omitempty"`
	// corrections of agents that stop at an error (stuck.go); nil is the default
	Correct *CorrectRules `json:"correct,omitempty"`
}

// Store keeps cloud-agent.json; every change is written at once with 0600.
type Store struct {
	path string
	mu   sync.Mutex
	cfg  config
	// correctC is cfg.Correct compiled, correctOf the value it was compiled from
	correctC  *compiledRules
	correctOf *CorrectRules
}

// OpenStore reads dir/cloud-agent.json; a missing file is an empty, disabled config.
func OpenStore(dir string) (*Store, error) {
	s := &Store{path: filepath.Join(dir, ConfigFile)}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.cfg); err != nil {
		return nil, errors.New(ConfigFile + " 不是合法 JSON: " + err.Error())
	}
	return s, nil
}

func (s *Store) saveLocked() error {
	b, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Enabled reports the global switch.
func (s *Store) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Enabled
}

// SetEnabled flips the global switch.
func (s *Store) SetEnabled(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Enabled = on
	return s.saveLocked()
}

// Gateways is a copy of every gateway, tokens included.
func (s *Store) Gateways() []Gateway {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Gateway(nil), s.cfg.Gateways...)
}

// Views lists the gateways without tokens.
func (s *Store) Views() []GatewayView {
	out := []GatewayView{}
	for _, g := range s.Gateways() {
		out = append(out, g.View())
	}
	return out
}

// Lookup finds a gateway by id or name; "" picks the only one.
func (s *Store) Lookup(key string) (Gateway, error) {
	gs := s.Gateways()
	if key == "" {
		switch len(gs) {
		case 0:
			return Gateway{}, notFound("还没有云 Agent 网关: 到面板「云 Agent」页 添加")
		case 1:
			return gs[0], nil
		}
		return Gateway{}, badRequest("有 " + fmt.Sprint(len(gs)) + " 条网关, 用 gw (命令行 -g) 指定其中一个: " + gatewayKeys(gs))
	}
	for _, g := range gs {
		if g.ID == key {
			return g, nil
		}
	}
	for _, g := range gs {
		if g.Name == key {
			return g, nil
		}
	}
	if len(gs) == 0 {
		return Gateway{}, notFound("没有网关 " + key + ", 也还没有任何网关: 到面板「云 Agent」页 添加")
	}
	return Gateway{}, notFound("没有网关 " + key + ", 现有: " + gatewayKeys(gs))
}

func gatewayKeys(gs []Gateway) string {
	var out []string
	for _, g := range gs {
		out = append(out, g.ID+" ("+g.Name+")")
	}
	return strings.Join(out, ", ")
}

// Add saves a new gateway; the caller has already probed it.
func (s *Store) Add(g Gateway) (Gateway, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cfg.Gateways) >= MaxGateways {
		return Gateway{}, badRequest("网关最多 20 条")
	}
	g.ID = "g" + randHex(3)
	g.AddedAt = time.Now().Unix()
	s.cfg.Gateways = append(s.cfg.Gateways, g)
	if err := s.saveLocked(); err != nil {
		s.cfg.Gateways = s.cfg.Gateways[:len(s.cfg.Gateways)-1]
		return Gateway{}, err
	}
	return g, nil
}

// Replace writes back a changed gateway with the same id.
func (s *Store) Replace(g Gateway) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cfg.Gateways {
		if s.cfg.Gateways[i].ID == g.ID {
			old := s.cfg.Gateways[i]
			s.cfg.Gateways[i] = g
			if err := s.saveLocked(); err != nil {
				s.cfg.Gateways[i] = old
				return err
			}
			return nil
		}
	}
	return notFound("没有网关 " + g.ID)
}

// Delete removes a gateway by id.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, g := range s.cfg.Gateways {
		if g.ID == id {
			s.cfg.Gateways = append(s.cfg.Gateways[:i:i], s.cfg.Gateways[i+1:]...)
			return s.saveLocked()
		}
	}
	return notFound("没有网关 " + id)
}

// NormBase checks a gateway base: http or https, a host, no credentials,
// query or fragment; a path prefix is kept without its trailing slash.
func NormBase(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if strings.ContainsAny(raw, "?#") {
		return "", badRequest("base 不能带查询串或锚点")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", badRequest("base 要是 http:// 或 https:// 开头的地址")
	}
	if u.User != nil {
		return "", badRequest("base 不能带账号")
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/"), nil
}

// NormName trims a gateway name; empty falls back to fallback.
func NormName(name, fallback string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = fallback
	}
	if len([]rune(name)) > 40 {
		return "", badRequest("名字最长 40 字")
	}
	return name, nil
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
