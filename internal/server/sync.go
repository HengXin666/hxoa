package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/wsync"
)

// Workspace sync with a peer hxoad (see internal/wsync); Settings live in
// <data>/sync/config.json, edited by `hxoad sync`; this loop rereads them,
// runs one replica per synced workspace and writes <data>/sync/status.json
// A client reaches its hub through the hub's remote admin API, so the hub
// needs nothing reachable on the client side

type syncMgr struct {
	once sync.Once
	data string
	mu   sync.Mutex
	set  wsync.Settings
	mod  time.Time
	reps map[string]*syncRep // by workspace name
	// placeholders (mirror_offer.go): a hub's book of client offers, a
	// client's Want from its hub and why its last report failed
	offers   map[string]nodeOffers
	want     []string
	offerErr string
	fetch    mirrorRuns
}

type syncRep struct {
	name, root, key string
	sig             string
	rep             *wsync.Replica
	hub             bool
	stop            chan struct{}
	done            chan struct{}
	mu              sync.Mutex
	last            time.Time
	err             string
}

func (s *Server) startSync() {
	m := &s.wsync
	m.once.Do(func() {
		m.data = s.Store.DataDir()
		m.reps = map[string]*syncRep{}
		go func() {
			for {
				m.reconcile(s.Store)
				time.Sleep(time.Second)
			}
		}()
		go m.offerLoop(s.Store)
	})
}

func (m *syncMgr) reconcile(store *Store) {
	st, err := os.Stat(wsync.SettingsPath(m.data))
	if err != nil && !os.IsNotExist(err) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if st != nil && !st.ModTime().Equal(m.mod) || m.set.Node == "" {
		set, err := wsync.LoadSettings(m.data)
		if err != nil {
			log.Printf("同步设置读不了: %v", err)
			return
		}
		m.set = set
		if st, err := os.Stat(wsync.SettingsPath(m.data)); err == nil {
			m.mod = st.ModTime()
		}
	}
	want := map[string]bool{}
	names := m.wantedLocked(store)
	for _, name := range names {
		want[name] = true
		root, err := workspaceByName(store, name)
		key := m.keyFor(root)
		cur := m.reps[name]
		if cur != nil && (cur.key != key || cur.sig != m.sig() || err != nil) {
			cur.halt()
			delete(m.reps, name)
			cur = nil
		}
		if err != nil {
			m.reps[name] = &syncRep{name: name, err: err.Error()}
			continue
		}
		if cur == nil || cur.rep == nil {
			m.reps[name] = m.open(name, root, key)
		}
	}
	for name, r := range m.reps {
		if !want[name] {
			r.halt()
			delete(m.reps, name)
		}
	}
	if len(names) > 0 || m.set.Peer != "" || len(m.offers) > 0 {
		wsync.WriteReport(m.data, m.reportLocked(store))
	}
}

// keyFor names a replica's state directory: a new root or peer starts a
// fresh replica instead of reusing cursors that meant something else
func (m *syncMgr) keyFor(root string) string {
	sum := sha256.Sum256([]byte(root + "|" + m.set.Peer))
	return hex.EncodeToString(sum[:6])
}

// sig changes with any setting a running replica was opened with
func (m *syncMgr) sig() string {
	s := m.set
	s.On = nil
	raw, _ := json.Marshal(s)
	return string(raw)
}

var unsafeName = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

func (m *syncMgr) open(name, root, key string) *syncRep {
	r := &syncRep{name: name, root: root, key: key, sig: m.sig(), hub: m.set.Peer == ""}
	rep, err := wsync.Open(wsync.Config{
		Root: root, Node: m.set.Node, Hub: r.hub, MaxBytes: m.set.MaxBytes, Exclude: m.set.Excludes(),
		State: filepath.Join(m.data, "sync", "ws", unsafeName.ReplaceAllString(name, "_")+"-"+key),
	})
	if err != nil {
		r.err = err.Error()
		return r
	}
	r.rep, r.stop, r.done = rep, make(chan struct{}), make(chan struct{})
	var c *wsync.Client
	if !r.hub {
		c = &wsync.Client{Rep: rep, Base: m.set.Peer, Token: m.set.Token, Name: name}
	}
	go r.run(c, m.set.Every())
	return r
}

func (r *syncRep) run(c *wsync.Client, every time.Duration) {
	defer close(r.done)
	defer r.rep.Close()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		var err error
		if c != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			_, _, err = c.Cycle(ctx)
			cancel()
		} else if _, err = r.rep.Scan(); err == nil {
			err = r.rep.Compact()
		}
		r.mu.Lock()
		if err != nil {
			r.err = err.Error()
		} else {
			r.err, r.last = "", time.Now()
		}
		r.mu.Unlock()
		select {
		case <-r.stop:
			return
		case <-t.C:
		}
	}
}

func (r *syncRep) halt() {
	if r.stop != nil {
		close(r.stop)
		<-r.done
	}
}

func workspaceByName(store *Store, name string) (string, error) {
	ws, _ := store.Snapshot()
	var hit []string
	for _, w := range ws {
		if w.Name == name {
			hit = append(hit, w.Path)
		}
	}
	switch len(hit) {
	case 0:
		return "", errors.New("这台机器没有叫 " + name + " 的工作区, 先在面板里添加")
	case 1:
		return hit[0], nil
	}
	return "", errors.New("有多个叫 " + name + " 的工作区, 改名后再同步")
}

func (m *syncMgr) reportLocked(store *Store) wsync.Report {
	rep := wsync.Report{At: time.Now(), Node: m.set.Node, Role: "hub", Peer: m.set.Peer,
		Interval: m.set.Every().String(), MaxBytes: m.set.MaxBytes, Exclude: m.set.Excludes(),
		Want: m.want, OfferError: m.offerErr, Placeholders: m.placeholdersLocked(store)}
	if rep.MaxBytes <= 0 {
		rep.MaxBytes = wsync.DefaultMaxBytes
	}
	if m.set.Peer != "" {
		rep.Role = "client"
	}
	for _, r := range m.reps {
		w := wsync.WSReport{Name: r.name, Path: r.root}
		r.mu.Lock()
		w.LastSync, w.Error = r.last, r.err
		r.mu.Unlock()
		if r.rep != nil {
			w.Status = r.rep.Status()
			w.Branch = r.rep.Branch()
		}
		rep.Workspaces = append(rep.Workspaces, w)
	}
	sort.Slice(rep.Workspaces, func(i, j int) bool { return rep.Workspaces[i].Name < rep.Workspaces[j].Name })
	return rep
}

// hubReplica is the replica a client's push or pull lands on
func (m *syncMgr) hubReplica(name string) (*wsync.Replica, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.set.Peer != "" {
		return nil, errors.New("这台 hxoad 自己是客户端 (设了 peer), 不接受同步")
	}
	r := m.reps[name]
	switch {
	case r == nil:
		return nil, errors.New("这台 hxoad 没开 " + name + " 的同步, 在它上面跑 hxoad sync on " + name)
	case r.rep == nil:
		return nil, errors.New(r.err)
	}
	return r.rep, nil
}

func (s *Server) syncRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sync", func(w http.ResponseWriter, r *http.Request) {
		s.wsync.mu.Lock()
		rep := s.wsync.reportLocked(s.Store)
		s.wsync.mu.Unlock()
		writeJSON(w, 200, map[string]any{"ok": true, "sync": rep})
	})
	mux.HandleFunc("POST /api/sync/{name}/push", func(w http.ResponseWriter, r *http.Request) {
		rep, err := s.wsync.hubReplica(r.PathValue("name"))
		if err != nil {
			writeJSON(w, 409, wsync.PushReply{Now: time.Now().UnixNano(), Error: err.Error()})
			return
		}
		var req wsync.PushReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, 400, wsync.PushReply{Now: time.Now().UnixNano(), Error: "请求体不是 JSON: " + err.Error()})
			return
		}
		writeJSON(w, 200, wsync.HubPush(rep, req))
	})
	mux.HandleFunc("GET /api/sync/{name}/pull", func(w http.ResponseWriter, r *http.Request) {
		rep, err := s.wsync.hubReplica(r.PathValue("name"))
		if err != nil {
			writeJSON(w, 409, wsync.PullReply{Now: time.Now().UnixNano(), Error: err.Error()})
			return
		}
		q := r.URL.Query()
		writeJSON(w, 200, wsync.HubPull(rep, q.Get("after"), q.Get("origin"), q.Get("branch"), q.Get("max")))
	})
}
