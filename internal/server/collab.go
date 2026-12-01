package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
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
//
// Writes that bypass the file API (hxoa exec, the user's own editor, a git
// pull) are caught lazily: each read-set entry also keeps the file's mtime
// and size at the time it was seen, and before a direct-mode connection's
// call the server stats its read set. A changed or vanished entry becomes a
// notice; a listed directory whose entries changed does too.

const (
	maxQueue   = 50
	maxReadSet = 2000
)

// rescanGap bounds the stat passes: at most one per connection per gap.
var rescanGap = 2 * time.Second

// seen is one read-set entry: when it was seen and what it looked like then.
type seen struct {
	at   time.Time
	mod  int64 // mtime in ns; 0 when the path did not exist
	size int64
	dir  bool // a listed directory: only entry changes count
}

type collab struct {
	mu      sync.Mutex
	queue   map[string][]string        // token id -> pending notices
	reads   map[string]map[string]seen // token id -> path -> stamp
	scanned map[string]time.Time       // token id -> last stat pass
}

// stamp stats a workspace path for the read set. For a directory the mtime
// moves only when entries are added, removed or renamed in it.
func stamp(root, rel string) seen {
	st := seen{at: time.Now()}
	fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return st
	}
	st.mod, st.dir = fi.ModTime().UnixNano(), fi.IsDir()
	if !st.dir {
		st.size = fi.Size()
	}
	return st
}

func (a seen) same(b seen) bool { return a.mod == b.mod && a.size == b.size && a.dir == b.dir }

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

// saw records that a connection read or wrote a path, as it looks now.
func (c *collab) saw(tokID, rel string, st seen) {
	if rel == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reads == nil {
		c.reads = map[string]map[string]seen{}
	}
	m := c.reads[tokID]
	if m == nil {
		m = map[string]seen{}
		c.reads[tokID] = m
	}
	if _, ok := m[rel]; !ok && len(m) >= maxReadSet {
		// forget the oldest entry
		var oldK string
		var oldT time.Time
		for k, e := range m {
			if oldK == "" || e.at.Before(oldT) {
				oldK, oldT = k, e.at
			}
		}
		delete(m, oldK)
	}
	m[rel] = st
}

// restamp refreshes an entry the connection already has, so its own writes
// (a file it created in a directory it listed) do not come back as notices.
func (c *collab) restamp(tokID, rel string, st seen) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.reads[tokID][rel]; ok {
		st.at = e.at
		c.reads[tokID][rel] = st
	}
}

// snapshot copies a connection's read set, or returns nil when it was
// checked less than rescanGap ago.
func (c *collab) snapshot(tokID string, now time.Time) map[string]seen {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.scanned == nil {
		c.scanned = map[string]time.Time{}
	}
	if now.Sub(c.scanned[tokID]) < rescanGap {
		return nil
	}
	c.scanned[tokID] = now
	out := make(map[string]seen, len(c.reads[tokID]))
	for k, v := range c.reads[tokID] {
		out[k] = v
	}
	return out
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
	delete(c.scanned, tokID)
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

// fileOps are the operations whose paths go into the read set. A listed
// directory goes in too, so files appearing or vanishing in it are noticed.
var fileOps = map[string]bool{"read": true, "write": true, "patch": true, "rm": true, "mv": true, "ls": true}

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
	if op == "ls" && len(paths) == 0 {
		paths = []string{"."}
	}
	for _, p := range paths {
		rel := cleanRel(p)
		if rel == "" {
			if op != "ls" {
				continue
			}
			rel = "."
		}
		s.collab.saw(c.tok.ID, rel, stamp(c.root, rel))
		if writeOps[op] {
			s.collab.restamp(c.tok.ID, parentRel(rel), stamp(c.root, parentRel(rel)))
		}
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

func parentRel(rel string) string {
	if d := filepath.ToSlash(filepath.Dir(rel)); d != "" {
		return d
	}
	return "."
}

// rescan runs before a direct-mode call: read-set entries whose file changed
// without passing through the file API (exec, the user's editor, git) become
// notices. A changed file leaves the read set until it is read again; a
// listed directory stays and is restamped.
func (s *Server) rescan(c *reqCtx) {
	if c.ws.Workers {
		return // a worktree only changes by its own connection; mainline commits are watched
	}
	snap := s.collab.snapshot(c.tok.ID, time.Now())
	if len(snap) == 0 {
		return
	}
	var files, dirs []string
	for rel, old := range snap {
		now := stamp(c.root, rel)
		if old.same(now) {
			continue
		}
		if old.dir {
			dirs = append(dirs, rel)
			s.collab.restamp(c.tok.ID, rel, now)
			continue
		}
		files = append(files, rel)
		s.collab.unsee(c.tok.ID, rel)
	}
	sort.Strings(files)
	sort.Strings(dirs)
	for _, rel := range files {
		s.collab.push(c.tok.ID, fmt.Sprintf("%s 在你读过之后被改过 (不是经 hxoa 写入: exec, 本机编辑器或 git), 再用之前先重新 cat", rel))
	}
	for _, rel := range dirs {
		s.collab.push(c.tok.ID, fmt.Sprintf("目录 %s 下有文件新增, 删除或改名 (你 ls 过它), 需要时重新 ls", rel))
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
