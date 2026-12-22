package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/wsync"
)

// A workspace created on the hub from a client's placeholder starts empty
// and fetches its files the first time it is used (a token's request or
// "立即同步"): a partial clone at the client's commit, then the work tree
// sync for what the client has not committed. Its life is a small state
// machine: placeholder -> fetching -> ready, or error, retried on next use

type MirrorState string

const (
	MirrorPlaceholder MirrorState = "placeholder"
	MirrorFetching    MirrorState = "fetching"
	MirrorReady       MirrorState = "ready"
	MirrorError       MirrorState = "error"
)

// Mirror is the placeholder a workspace was made from and where its fetch is
type Mirror struct {
	wsync.Offer
	From  string      `json:"from"` // client node id
	State MirrorState `json:"state"`
	Error string      `json:"error,omitempty"`
	At    time.Time   `json:"at"`             // last state change
	Used  string      `json:"used,omitempty"` // what the clone checked out
}

const (
	mirrorWait  = 25 * time.Second // a token request waits this long for a fetch
	mirrorClone = 15 * time.Minute
)

// mirrorAged is the time cloned files get, so on the first sync any file
// the client changed is newer and wins; the client is never overwritten
var mirrorAged = time.Unix(1, 0)

var mirrorNameRe = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._-]{0,63}$`)

func validMirrorName(n string) bool { return mirrorNameRe.MatchString(n) }

// AddMirror registers dir as a workspace made from a placeholder
func (s *Store) AddMirror(name, dir string, exec bool, m Mirror) (*Workspace, error) {
	w, err := s.AddWorkspace(name, dir, false, exec)
	if err != nil {
		return nil, err
	}
	return s.setMirror(w.ID, func(_ *Workspace, cur *Mirror) { *cur = m })
}

// setMirror changes a workspace's mirror under the lock; the Mirror is
// replaced, never edited in place, since snapshots share the pointer
func (s *Store) setMirror(id string, fn func(w *Workspace, m *Mirror)) (*Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.ws[id]
	if w == nil {
		return nil, errors.New("工作区不存在")
	}
	m := Mirror{}
	if w.Mirror != nil {
		m = *w.Mirror
	}
	fn(w, &m)
	m.At = time.Now()
	w.Mirror = &m
	s.dirty = true
	s.saveLocked()
	c := *w
	return &c, nil
}

// mirrorRoot is where a new workspace from a placeholder goes: the setting,
// else the directory most workspaces sit in, else ~/hxoa-mirrors
func (m *syncMgr) mirrorRoot(store *Store) string {
	m.mu.Lock()
	root := m.set.MirrorRoot
	m.mu.Unlock()
	if root != "" {
		return expandHome(root)
	}
	ws, _ := store.Snapshot()
	count, best := map[string]int{}, ""
	for _, w := range ws {
		d := filepath.Dir(w.Path)
		count[d]++
		if count[d] > count[best] {
			best = d
		}
	}
	if best != "" {
		return best
	}
	return expandHome("~/hxoa-mirrors")
}

// createFromPlaceholder makes the empty workspace; nothing is fetched yet
func (s *Server) createFromPlaceholder(name, dir string, execOn bool) (*Workspace, error) {
	m := &s.wsync
	m.mu.Lock()
	var ph *wsync.Placeholder
	for _, p := range m.placeholdersLocked(s.Store) {
		if p.Name == name {
			p := p
			ph = &p
		}
	}
	m.mu.Unlock()
	if ph == nil {
		return nil, errors.New("没有叫 " + name + " 的占位 (客户端没报过, 已被禁止映射, 或这里已有同名工作区)")
	}
	if dir == "" {
		dir = filepath.Join(m.mirrorRoot(s.Store), name)
	}
	dir = expandHome(dir)
	if ents, err := os.ReadDir(dir); err == nil && len(ents) > 0 {
		return nil, errors.New("目录已存在且不是空的: " + dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return s.Store.AddMirror(name, dir, execOn, Mirror{Offer: ph.Offer, From: ph.From, State: MirrorPlaceholder})
}

type mirrorRuns struct {
	mu   sync.Mutex
	runs map[string]chan struct{} // by workspace id, closed when the fetch ends
}

// mirrorStart fetches a mirror workspace's files once, however many callers
func (s *Server) mirrorStart(id string) <-chan struct{} {
	g := &s.wsync.fetch
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.runs == nil {
		g.runs = map[string]chan struct{}{}
	}
	if ch, ok := g.runs[id]; ok {
		return ch
	}
	ch := make(chan struct{})
	g.runs[id] = ch
	go func() {
		s.mirrorRun(id)
		g.mu.Lock()
		delete(g.runs, id)
		g.mu.Unlock()
		close(ch)
	}()
	return ch
}

// mirrorReady waits up to d for a workspace's fetch; true once it is ready
func (s *Server) mirrorReady(id string, d time.Duration) bool {
	select {
	case <-s.mirrorStart(id):
	case <-time.After(d):
	}
	w := s.Store.Workspace(id)
	return w != nil && (w.Mirror == nil || w.Mirror.State == MirrorReady)
}

func (s *Server) mirrorRun(id string) {
	w := s.Store.Workspace(id)
	if w == nil || w.Mirror == nil || w.Mirror.State == MirrorReady {
		return
	}
	s.Store.setMirror(id, func(_ *Workspace, m *Mirror) { m.State, m.Error = MirrorFetching, "" })
	used, err := fetchMirror(w.Path, *w.Mirror)
	if err == nil {
		err = s.wsync.turnOn(w.Name)
	}
	s.Store.setMirror(id, func(ws *Workspace, m *Mirror) {
		if err != nil {
			m.State, m.Error = MirrorError, err.Error()
			return
		}
		m.State, m.Used = MirrorReady, used
		if isGitRepo(ws.Path) {
			ws.Workers = true
		}
	})
	s.ops.add(opEntry{At: time.Now(), Who: "hxoad", WS: w.Name, Op: "mirror", OK: err == nil, Note: errText(err)})
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// turnOn adds a mirror to this hub's sync list, where clients find it
func (m *syncMgr) turnOn(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	set, err := wsync.LoadSettings(m.data)
	if err != nil {
		return err
	}
	if set.Peer != "" {
		return errors.New("这台 hxoad 是客户端 (设了 peer), 不能当占位工作区的 hub")
	}
	if set.IsOn(name) {
		return nil
	}
	set.On = append(set.On, name)
	return wsync.SaveSettings(m.data, set)
}

// turnOff drops a removed mirror from the sync list
func (m *syncMgr) turnOff(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	set, err := wsync.LoadSettings(m.data)
	if err != nil || !set.IsOn(name) {
		return
	}
	var on []string
	for _, n := range set.On {
		if n != name {
			on = append(on, n)
		}
	}
	set.On = on
	wsync.SaveSettings(m.data, set)
}

// fetchMirror partially clones the offered repository into the empty dir
// at the client's commit (its branch, else the remote default when the
// commit never left the client) and ages the files; a workspace without a
// reachable remote gets everything from the work tree sync instead
func fetchMirror(dir string, m Mirror) (string, error) {
	if !m.Git || m.Remote == "" && m.Web == "" || isGitRepo(dir) {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), mirrorClone)
	defer cancel()
	var errs []string
	cloned := false
	for _, u := range uniq(m.Remote, m.Web) {
		if _, err := gitCtx(ctx, dir, "clone", "--filter=blob:none", "--no-checkout", "--no-tags", u, "."); err != nil {
			errs = append(errs, u+": "+err.Error())
			os.RemoveAll(filepath.Join(dir, ".git"))
			continue
		}
		cloned = true
		break
	}
	if !cloned {
		return "", errors.New("克隆失败: " + strings.Join(errs, "; "))
	}
	if m.Head != "" {
		gitCtx(ctx, dir, "fetch", "--filter=blob:none", "--no-tags", "origin", m.Head)
	}
	var used string
	for _, t := range []string{m.Head, "origin/" + m.Branch, "origin/HEAD"} {
		if t == "" || t == "origin/" {
			continue
		}
		if _, err := gitCtx(ctx, dir, "rev-parse", "--verify", "-q", t+"^{commit}"); err == nil {
			used = t
			break
		}
	}
	if used == "" {
		return "", errors.New("克隆好了, 但找不到能检出的提交")
	}
	args := []string{"checkout", "-q", "--detach", used}
	if m.Branch != "" {
		args = []string{"checkout", "-q", "-B", m.Branch, used}
	}
	if _, err := gitCtx(ctx, dir, args...); err != nil {
		return "", errors.New("检出 " + used + " 失败: " + err.Error())
	}
	if m.Branch != "" && used != "origin/"+m.Branch {
		gitCtx(ctx, dir, "branch", "-q", "--set-upstream-to", "origin/"+m.Branch)
	}
	files, _ := gitCtx(ctx, dir, "ls-files", "-z")
	for _, f := range strings.Split(files, "\x00") {
		if f != "" {
			os.Chtimes(filepath.Join(dir, filepath.FromSlash(f)), mirrorAged, mirrorAged)
		}
	}
	return used, nil
}

func uniq(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if x == "" {
			continue
		}
		dup := false
		for _, o := range out {
			dup = dup || o == x
		}
		if !dup {
			out = append(out, x)
		}
	}
	return out
}

// gitCtx runs git without a prompt: no password, no unknown host question
func gitCtx(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new")
	out, err := cmd.CombinedOutput()
	s := strings.TrimRight(string(out), "\n")
	if err != nil {
		if s == "" {
			s = err.Error()
		}
		return s, errors.New(lastLine(s))
	}
	return s, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return s
}

func (s *Server) mirrorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/sync/offers", s.takeOffers)
	mux.HandleFunc("POST /api/placeholders/{name}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Path string `json:"path"`
			Exec *bool  `json:"exec"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		ex := in.Exec == nil || *in.Exec
		ws, err := s.createFromPlaceholder(r.PathValue("name"), strings.TrimSpace(in.Path), ex)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), WS: ws.Name, Op: "placeholder", Target: ws.Path, OK: true})
		writeJSON(w, 200, map[string]any{"ok": true, "workspace": ws})
	})
	mux.HandleFunc("POST /api/workspaces/{id}/mirror", func(w http.ResponseWriter, r *http.Request) {
		ws := s.Store.Workspace(r.PathValue("id"))
		if ws == nil || ws.Mirror == nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "这个工作区不是从占位新建的"})
			return
		}
		s.mirrorReady(ws.ID, 2*time.Second)
		writeJSON(w, 200, map[string]any{"ok": true, "workspace": s.Store.Workspace(ws.ID)})
	})
}

// mirrorBusy is what a token hears while its workspace is still a placeholder
func mirrorBusy(w *Workspace) string {
	if w == nil || w.Mirror == nil {
		return "工作区还没准备好, 稍后重试"
	}
	if w.Mirror.State == MirrorError {
		return "工作区 " + w.Name + " 是从本机占位新建的, 按需拉取失败: " + w.Mirror.Error + "; 下次访问会再试, 也可以在面板点「立即同步」"
	}
	return "工作区 " + w.Name + " 是从本机占位新建的, 第一次用到, 正在按需拉取代码 (懒同步), 约一分钟后重试"
}
