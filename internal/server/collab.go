package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Change awareness between connections of one workspace.
//
// The server already sees every file a connection reads or writes, so it
// keeps that as the connection's read set. When someone else changes one of
// those files (directly in direct mode, or by landing commits on the user's
// branch in worker mode), the connection gets a one-line notice on its next
// call, in the NoticeHeader. Notices carry only facts the server observed:
// paths, line ranges, commit ids, who wrote. No free text passes from one
// connection to another, so nothing in a notice can read as an instruction.

const (
	maxQueue   = 50
	maxReadSet = 2000
)

type collab struct {
	mu    sync.Mutex
	queue map[string][]string             // token id -> pending notices
	reads map[string]map[string]time.Time // token id -> path -> last read or write
}

func (c *collab) push(tokID, msg string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.queue == nil {
		c.queue = map[string][]string{}
	}
	if len(c.queue[tokID]) < maxQueue {
		c.queue[tokID] = append(c.queue[tokID], msg)
	}
}

func (c *collab) drain(tokID string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.queue[tokID]
	delete(c.queue, tokID)
	return out
}

// saw records that a connection read or wrote a path.
func (c *collab) saw(tokID, rel string) {
	if rel == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reads == nil {
		c.reads = map[string]map[string]time.Time{}
	}
	m := c.reads[tokID]
	if m == nil {
		m = map[string]time.Time{}
		c.reads[tokID] = m
	}
	if _, ok := m[rel]; !ok && len(m) >= maxReadSet {
		// forget the oldest entry
		var oldK string
		var oldT time.Time
		for k, t := range m {
			if oldK == "" || t.Before(oldT) {
				oldK, oldT = k, t
			}
		}
		delete(m, oldK)
	}
	m[rel] = time.Now()
}

// hasSeen reports whether a connection read or wrote the path.
func (c *collab) hasSeen(tokID, rel string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.reads[tokID][rel]
	return ok
}

// unsee drops a path from a connection's read set, so it is told about a
// file once per read rather than once per foreign write.
func (c *collab) unsee(tokID, rel string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.reads[tokID], rel)
}

// forget drops everything kept for a deleted connection.
func (c *collab) forget(tokID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.reads, tokID)
	delete(c.queue, tokID)
}

func cleanRel(p string) string {
	return strings.Trim(filepath.ToSlash(filepath.Clean("/"+p)), "/")
}

// peekPaths reads the workspace paths a request names (query "path", body
// "path" / "from" / "to") without consuming the body.
func peekPaths(r *http.Request) []string {
	var out []string
	if p := r.URL.Query().Get("path"); p != "" {
		out = append(out, p)
	}
	if r.Body == nil || r.Method == http.MethodGet {
		return out
	}
	raw, err := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		return out
	}
	var v struct {
		Path string `json:"path"`
		From string `json:"from"`
		To   string `json:"to"`
	}
	if json.Unmarshal(raw, &v) == nil {
		for _, p := range []string{v.Path, v.From, v.To} {
			if p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

var writeOps = map[string]bool{"write": true, "patch": true, "rm": true, "mv": true, "mkdir": true}

// fileOps are the operations whose paths go into the read set.
var fileOps = map[string]bool{"read": true, "write": true, "patch": true, "rm": true, "mv": true}

// others are the other connections of the same workspace.
func (s *Server) others(c *reqCtx) []Token {
	_, ts := s.Store.Snapshot()
	var out []Token
	for _, t := range ts {
		if t.Workspace == c.ws.ID && t.ID != c.tok.ID {
			out = append(out, t)
		}
	}
	return out
}

// track runs after a successful file operation: it adds the paths to this
// connection's read set and, in direct mode where everyone shares one
// directory, tells the others who had read a path that it just changed.
func (s *Server) track(c *reqCtx, op string, paths []string) {
	if !fileOps[op] {
		return
	}
	for _, p := range paths {
		rel := cleanRel(p)
		if rel == "" {
			continue
		}
		s.collab.saw(c.tok.ID, rel)
		if !writeOps[op] || c.ws.Workers {
			continue
		}
		for _, o := range s.others(c) {
			if s.collab.hasSeen(o.ID, rel) {
				s.collab.push(o.ID, fmt.Sprintf("%s 刚被 %s 改过 (你读过它), 再改之前先重新 cat", rel, c.tok.Label))
				s.collab.unsee(o.ID, rel)
			}
		}
	}
}

func setNotices(w http.ResponseWriter, list []string) {
	if len(list) == 0 {
		return
	}
	raw, _ := json.Marshal(list)
	w.Header().Set(proto.NoticeHeader, base64.StdEncoding.EncodeToString(raw))
}

// fileHunks is one file's changed line ranges on the new side of a diff.
type fileHunks struct {
	Path   string
	Ranges [][2]int // [start, end], 1-based; start > end for pure deletions
}

// parseDiffU0 reads `git diff --unified=0` output into per-file hunks.
func parseDiffU0(out string) []fileHunks {
	var files []fileHunks
	var cur *fileHunks
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			files = append(files, fileHunks{})
			cur = &files[len(files)-1]
		case cur == nil:
		case strings.HasPrefix(l, "--- "):
			if p := strings.TrimPrefix(l, "--- "); p != "/dev/null" {
				cur.Path = strings.TrimPrefix(p, "a/")
			}
		case strings.HasPrefix(l, "+++ "):
			if p := strings.TrimPrefix(l, "+++ "); p != "/dev/null" {
				cur.Path = strings.TrimPrefix(p, "b/")
			}
		case strings.HasPrefix(l, "@@ "):
			// @@ -a,b +c,d @@
			f := strings.Fields(l)
			if len(f) < 3 {
				continue
			}
			var start, n int = 0, 1
			plus := strings.TrimPrefix(f[2], "+")
			if i := strings.IndexByte(plus, ','); i >= 0 {
				fmt.Sscanf(plus[:i], "%d", &start)
				fmt.Sscanf(plus[i+1:], "%d", &n)
			} else {
				fmt.Sscanf(plus, "%d", &start)
			}
			cur.Ranges = append(cur.Ranges, [2]int{start, start + n - 1})
		}
	}
	out2 := files[:0]
	for _, f := range files {
		if f.Path != "" {
			out2 = append(out2, f)
		}
	}
	return out2
}

func rangesText(rs [][2]int) string {
	var parts []string
	for _, r := range rs {
		switch {
		case r[1] < r[0]:
			parts = append(parts, fmt.Sprintf("%d 行后有删除", r[0]))
		case r[0] == r[1]:
			parts = append(parts, fmt.Sprintf("%d", r[0]))
		default:
			parts = append(parts, fmt.Sprintf("%d-%d", r[0], r[1]))
		}
		if len(parts) == 6 && len(rs) > 6 {
			parts = append(parts, fmt.Sprintf("等 %d 处", len(rs)))
			break
		}
	}
	return strings.Join(parts, ", ")
}

// watchers holds one mainline watcher per worker-mode workspace.
var watchers sync.Map // workspace id -> *watcher

type watcher struct {
	last map[string]string // ref -> sha last seen
	told map[string]bool   // token|sha already told
}

const watchEvery = 10 * time.Second

// watch starts (once) the loop that notices commits landing on the user's
// branch of a worker-mode workspace, locally or on origin.
func (s *Server) watch(ws *Workspace) {
	if !ws.Workers {
		return
	}
	if _, loaded := watchers.LoadOrStore(ws.ID, &watcher{}); loaded {
		return
	}
	go func() {
		w := &watcher{last: map[string]string{}, told: map[string]bool{}}
		for {
			cur := s.Store.Workspace(ws.ID)
			if cur == nil || !cur.Workers {
				watchers.Delete(ws.ID)
				return
			}
			s.scanMainline(cur, w)
			time.Sleep(watchEvery)
		}
	}()
}

func (s *Server) scanMainline(ws *Workspace, w *watcher) {
	base := ws.Branch()
	if base == "" {
		return
	}
	for _, ref := range []string{"refs/heads/" + base, "refs/remotes/origin/" + base} {
		sha, err := git(ws.Path, "rev-parse", "--verify", "--quiet", ref)
		if err != nil {
			continue
		}
		old := w.last[ref]
		w.last[ref] = sha
		if old == "" || old == sha {
			continue
		}
		diff, err := git(ws.Path, "diff", "--unified=0", "--no-color", "--no-ext-diff", old, sha)
		if err != nil {
			continue
		}
		s.tellLanded(ws, strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/"), old, sha, parseDiffU0(diff), w.told)
	}
}

// tellLanded tells each connection whose read set meets the changed files,
// unless its own branch already contains the new commit (it wrote it, or
// already merged it).
func (s *Server) tellLanded(ws *Workspace, refName, old, sha string, files []fileHunks, told map[string]bool) {
	if len(files) == 0 {
		return
	}
	if len(told) > 5000 {
		clear(told)
	}
	_, ts := s.Store.Snapshot()
	short := func(x string) string {
		if len(x) > 7 {
			return x[:7]
		}
		return x
	}
	for _, t := range ts {
		if t.Workspace != ws.ID || told[t.ID+"|"+sha] {
			continue
		}
		if _, err := git(ws.Path, "merge-base", "--is-ancestor", sha, workerBranch(&t)); err == nil {
			continue
		}
		var hits []string
		for _, f := range files {
			if s.collab.hasSeen(t.ID, f.Path) {
				hits = append(hits, fmt.Sprintf("%s (新版第 %s 行)", f.Path, rangesText(f.Ranges)))
			}
		}
		if len(hits) == 0 {
			continue
		}
		sort.Strings(hits)
		told[t.ID+"|"+sha] = true
		s.collab.push(t.ID, fmt.Sprintf("%s 有新提交 %s..%s, 改了你读过的 %s; 看改动: hxoa git diff %s %s -- <文件>; 要跟上就 hxoa git merge %s",
			refName, short(old), short(sha), strings.Join(hits, "; "), short(old), short(sha), refName))
	}
}
