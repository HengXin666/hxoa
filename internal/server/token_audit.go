package server

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Token event audit (HX-AIOA #1355, hxoa #108): every token event that goes
// out with push is also appended to token-audit.jsonl in the data dir, so the
// owner's browser reads it straight from this host (GET /v1/overview/audit)
// and the Hub keeps no table of it. Only events of a host with push on are
// kept, as before when the Hub stored what it was pushed.

const (
	auditFile    = "token-audit.jsonl"
	auditKeep    = 500 // per connection (conn)
	auditPageDef = 50
	auditPageMax = 100
)

// auditRec is one line of token-audit.jsonl. Conn is the connection id in
// the push URL (/api/v1/hxoa/{id}/push) when the event happened.
type auditRec struct {
	ID     int64  `json:"id"`
	Conn   string `json:"conn"`
	At     int64  `json:"at"` // unix ms
	Event  string `json:"event"`
	Tok    string `json:"tok"`
	Label  string `json:"label"`
	WS     string `json:"ws,omitempty"`
	WSName string `json:"ws_name,omitempty"`
	IP     string `json:"ip,omitempty"`
}

// AuditEvent is what /v1/overview/audit returns, the same shape as
// HX-AIOA's HxoaAuditEvent.
type AuditEvent struct {
	ID     int64  `json:"id"`
	At     int64  `json:"at"`
	Got    int64  `json:"got"`
	Event  string `json:"event"`
	Tok    string `json:"tok"`
	Label  string `json:"label"`
	WS     string `json:"ws,omitempty"`
	WSName string `json:"wsName,omitempty"`
	IP     string `json:"ip,omitempty"`
}

type tokenAudit struct {
	mu     sync.Mutex
	dir    string
	loaded bool
	last   int64                 // largest id ever written
	byConn map[string][]auditRec // oldest first, at most auditKeep each
	kept   int
	lines  int // lines in the file
}

var pushConnRe = regexp.MustCompile(`/api/v1/hxoa/([^/?#]+)/push(?:$|[/?#])`)

func pushConn(url string) string {
	if m := pushConnRe.FindStringSubmatch(url); m != nil {
		return m[1]
	}
	return ""
}

// load reads the file once; a torn last line is skipped.
func (a *tokenAudit) load(dir string) {
	if a.loaded && a.dir == dir {
		return
	}
	a.dir, a.loaded, a.last, a.kept, a.lines = dir, true, 0, 0, 0
	a.byConn = map[string][]auditRec{}
	f, err := os.Open(filepath.Join(dir, auditFile))
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var r auditRec
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID <= 0 || r.Conn == "" {
			continue
		}
		a.lines++
		a.last = max(a.last, r.ID)
		a.keep(r)
	}
}

func (a *tokenAudit) keep(r auditRec) {
	l := append(a.byConn[r.Conn], r)
	if len(l) > auditKeep {
		l = slices.Delete(l, 0, len(l)-auditKeep)
	} else {
		a.kept++
	}
	a.byConn[r.Conn] = l
}

// add appends one event; it rewrites the file once it holds over twice what
// is kept.
func (a *tokenAudit) add(dir, conn, event string, t *Token, ws *Workspace, at time.Time) {
	if conn == "" || t == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load(dir)
	a.last++
	r := auditRec{ID: a.last, Conn: conn, At: at.UnixMilli(), Event: event, Tok: t.ID, Label: t.Label, IP: t.LastIP}
	if ws != nil {
		r.WS, r.WSName = ws.ID, ws.Name
	}
	a.keep(r)
	if b, err := json.Marshal(r); err == nil {
		if f, err := os.OpenFile(filepath.Join(dir, auditFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			f.Write(append(b, '\n'))
			f.Close()
			a.lines++
		}
	}
	if a.lines > 2*a.kept {
		a.compact()
	}
}

func (a *tokenAudit) compact() {
	var all []auditRec
	for _, l := range a.byConn {
		all = append(all, l...)
	}
	slices.SortFunc(all, func(x, y auditRec) int { return int(x.ID - y.ID) })
	var sb strings.Builder
	for _, r := range all {
		b, _ := json.Marshal(r)
		sb.Write(b)
		sb.WriteByte('\n')
	}
	path := filepath.Join(a.dir, auditFile)
	if os.WriteFile(path+".tmp", []byte(sb.String()), 0o600) == nil && os.Rename(path+".tmp", path) == nil {
		a.lines = len(all)
	}
}

// page returns conn's events older than before (0: from the newest), newest
// first.
func (a *tokenAudit) page(dir, conn string, before int64, limit int) ([]AuditEvent, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load(dir)
	l := a.byConn[conn]
	out := []AuditEvent{}
	for i := len(l) - 1; i >= 0; i-- {
		r := l[i]
		if before > 0 && r.ID >= before {
			continue
		}
		if len(out) == limit {
			return out, true
		}
		out = append(out, AuditEvent{ID: r.ID, At: r.At, Got: r.At, Event: r.Event, Tok: r.Tok, Label: r.Label, WS: r.WS, WSName: r.WSName, IP: r.IP})
	}
	return out, false
}

// overviewAudit: GET /v1/overview/audit?conn=&before=&limit=. Same token as
// /v1/overview, and its audit claim has to name conn; agent tokens never.
func (s *Server) overviewAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodOptions {
		w.WriteHeader(405)
		return
	}
	c, ok := s.overviewAuth(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	conn := q.Get("conn")
	if conn == "" || strings.HasPrefix(c.Acct, "ctx:") || !slices.Contains(c.Audit, conn) {
		writeJSON(w, 403, map[string]any{"ok": false, "error": "这个令牌不能看这条接入的审计", "code": "audit_denied"})
		return
	}
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil || limit <= 0 {
		limit = auditPageDef
	}
	limit = min(limit, auditPageMax)
	events, more := s.audit.page(s.Store.DataDir(), conn, before, limit)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"events": events, "more": more})
}
