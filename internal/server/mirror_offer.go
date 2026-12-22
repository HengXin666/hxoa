package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/wsync"
)

// Placeholders (docs/SYNC.md 占位与懒同步): a client reports the workspaces
// it lets the hub map; the hub lists the ones it lacks and, once one of them
// is created and used there, answers with its name in Want so the client
// syncs it without a manual `sync on`

type nodeOffers struct {
	At     time.Time     `json:"at"`
	Offers []wsync.Offer `json:"offers"`
}

func offersPath(data string) string { return filepath.Join(data, "sync", "offers.json") }

// offersLocked loads the hub's book of client offers once; m.mu is held
func (m *syncMgr) offersLocked() map[string]nodeOffers {
	if m.offers == nil {
		m.offers = map[string]nodeOffers{}
		if raw, err := os.ReadFile(offersPath(m.data)); err == nil {
			json.Unmarshal(raw, &m.offers)
		}
	}
	return m.offers
}

func (m *syncMgr) saveOffersLocked() {
	raw, _ := json.MarshalIndent(m.offers, "", "  ")
	os.MkdirAll(filepath.Dir(offersPath(m.data)), 0o700)
	tmp := offersPath(m.data) + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		os.Rename(tmp, offersPath(m.data))
	}
}

// mappable is every workspace a client may offer: a unique, usable name the
// owner did not mark no_map; an agent's temporary workspace (recycle.go) stays home
func mappable(ws []Workspace) []Workspace {
	count := map[string]int{}
	for _, w := range ws {
		count[w.Name]++
	}
	var out []Workspace
	for _, w := range ws {
		if !w.NoMap && !w.Temp && count[w.Name] == 1 && validMirrorName(w.Name) {
			out = append(out, w)
		}
	}
	return out
}

// offersOf builds what a client reports
func offersOf(store *Store) []wsync.Offer {
	ws, _ := store.Snapshot()
	out := []wsync.Offer{}
	for _, w := range mappable(ws) {
		o := wsync.Offer{Name: w.Name, Git: isGitRepo(w.Path)}
		if o.Git {
			o.Branch, _ = git(w.Path, "symbolic-ref", "--short", "-q", "HEAD")
			o.Head, _ = git(w.Path, "rev-parse", "HEAD")
			if w.RemotesAt.IsZero() {
				if out, err := git(w.Path, "remote", "-v"); err == nil {
					w.Remotes = parseRemotes(out)
					store.SetRemotes(w.ID, w.Remotes, time.Now())
				}
			}
			for _, r := range w.Remotes {
				if r.Name == "origin" && r.Host != "" {
					o.Remote = r.URL
					if r.Web != "" {
						o.Web = r.Web + ".git"
					}
				}
			}
		}
		out = append(out, o)
	}
	return out
}

// offerLoop runs on a client: report every OfferEvery, keep the hub's Want
func (m *syncMgr) offerLoop(store *Store) {
	var last time.Time
	for {
		time.Sleep(2 * time.Second)
		m.mu.Lock()
		set := m.set
		m.mu.Unlock()
		if set.Peer == "" || set.Token == "" {
			m.setWant(nil, "")
			continue
		}
		if time.Since(last) < wsync.OfferEvery {
			continue
		}
		last = time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		rep, err := wsync.PostOffers(ctx, set.Peer, set.Token, wsync.OffersReq{Node: set.Node, Offers: offersOf(store)})
		cancel()
		if err != nil {
			m.setWantErr(err.Error())
			continue
		}
		m.setWant(rep.Want, "")
	}
}

func (m *syncMgr) setWant(want []string, errMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.want, m.offerErr = want, errMsg
}

// setWantErr keeps the last Want: a hub briefly out of reach must not stop
// the syncs it asked for
func (m *syncMgr) setWantErr(errMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if errMsg != m.offerErr {
		log.Printf("上报工作区清单失败: %s", errMsg)
	}
	m.offerErr = errMsg
}

// wantedLocked is every name this machine syncs: `sync on` plus, on a
// client, what the hub uses among the workspaces it may map
func (m *syncMgr) wantedLocked(store *Store) []string {
	names := append([]string{}, m.set.On...)
	if m.set.Peer == "" || len(m.want) == 0 {
		return names
	}
	ws, _ := store.Snapshot()
	ok := map[string]bool{}
	for _, w := range mappable(ws) {
		ok[w.Name] = true
	}
	for _, n := range m.want {
		if ok[n] && !m.set.IsOn(n) {
			names = append(names, n)
		}
	}
	return names
}

// placeholdersLocked lists offers fresher than OfferTTL whose name no
// workspace here has, the newest report per name; m.mu is held
func (m *syncMgr) placeholdersLocked(store *Store) []wsync.Placeholder {
	if m.set.Peer != "" {
		return nil
	}
	ws, _ := store.Snapshot()
	have := map[string]bool{}
	for _, w := range ws {
		have[w.Name] = true
	}
	best := map[string]wsync.Placeholder{}
	for node, no := range m.offersLocked() {
		if time.Since(no.At) > wsync.OfferTTL {
			continue
		}
		for _, o := range no.Offers {
			if have[o.Name] || !validMirrorName(o.Name) {
				continue
			}
			if cur, ok := best[o.Name]; !ok || no.At.After(cur.Seen) {
				best[o.Name] = wsync.Placeholder{Offer: o, From: node, Seen: no.At}
			}
		}
	}
	out := make([]wsync.Placeholder, 0, len(best))
	for _, p := range best {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// takeOffers records a client's report on the hub and answers which of
// the offered workspaces are in use here
func (s *Server) takeOffers(w http.ResponseWriter, r *http.Request) {
	m := &s.wsync
	now := time.Now().UnixNano()
	var req wsync.OffersReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Node) == "" {
		writeJSON(w, 400, wsync.OffersReply{Now: now, Error: "请求体要是带 node 的 JSON"})
		return
	}
	m.mu.Lock()
	if m.set.Peer != "" {
		m.mu.Unlock()
		writeJSON(w, 409, wsync.OffersReply{Now: now, Error: "这台 hxoad 自己是客户端 (设了 peer), 不接受上报"})
		return
	}
	m.offersLocked()[req.Node] = nodeOffers{At: time.Now(), Offers: req.Offers}
	m.saveOffersLocked()
	m.mu.Unlock()
	offered := map[string]bool{}
	for _, o := range req.Offers {
		offered[o.Name] = true
	}
	want := []string{}
	ws, _ := s.Store.Snapshot()
	for _, x := range ws {
		if x.Mirror != nil && x.Mirror.State == MirrorReady && offered[x.Name] {
			want = append(want, x.Name)
		}
	}
	writeJSON(w, 200, wsync.OffersReply{OK: true, Now: now, Want: want})
}
