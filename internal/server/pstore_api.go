package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

type pstorePut struct {
	Records []PRecord `json:"records"`
	TTL     *int64    `json:"ttl_s"`
}

func (in *pstorePut) check() error {
	if n := len(in.Records); n < 1 || n > pstoreBatchMax {
		return errors.New("records must hold 1 to 500 records")
	}
	if in.TTL != nil && *in.TTL != 0 && (*in.TTL < pstoreTTLMin || *in.TTL > pstoreTTLMax) {
		return errors.New("ttl_s must be 0 (permanent) or 3600 to 7776000")
	}
	for i, r := range in.Records {
		switch {
		case len(r.Key) < 1 || len(r.Key) > pstoreKeyMax:
			return errors.New("records[" + strconv.Itoa(i) + "].key must be 1 to 512 bytes")
		case r.At < 0:
			return errors.New("records[" + strconv.Itoa(i) + "].at must be unix ms > 0 or omitted")
		case r.Rev < 0:
			return errors.New("records[" + strconv.Itoa(i) + "].rev must be > 0 or omitted")
		case len(r.Value) > pstoreValueMax:
			return errors.New("records[" + strconv.Itoa(i) + "].value is over 64 KiB")
		}
	}
	return nil
}

func pstoreErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

// pstoreRoutes: PUT / GET / DELETE /api/pstore/{ns} 与 POST /api/pstore/{ns}/get,
// reachable remotely as /v1/admin/pstore/{ns} with an admin token.
func (s *Server) pstoreRoutes(mux *http.ServeMux) {
	ns := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		name := r.PathValue("ns")
		if !pstoreNSRe.MatchString(name) {
			pstoreErr(w, 400, "bad namespace")
			return "", false
		}
		return name, true
	}
	mux.HandleFunc("PUT /api/pstore/{ns}", func(w http.ResponseWriter, r *http.Request) {
		name, ok := ns(w, r)
		if !ok {
			return
		}
		var in pstorePut
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, pstoreBodyMax)).Decode(&in); err != nil {
			pstoreErr(w, 400, "body must be JSON of at most 4 MiB")
			return
		}
		if err := in.check(); err != nil {
			pstoreErr(w, 400, err.Error())
			return
		}
		now := pstoreNow()
		for i := range in.Records {
			if in.Records[i].At == 0 {
				in.Records[i].At = now.UnixMilli() // 不带 at 取现在
			}
		}
		normValue(in.Records)
		p := s.startPstore()
		p.mu.Lock()
		defer p.mu.Unlock()
		n := p.getLocked(name)
		perm := n.perm || (in.TTL != nil && *in.TTL == 0)
		if n.perm && in.TTL != nil && *in.TTL != 0 {
			pstoreErr(w, 409, "namespace is permanent; ttl_s must be 0 or omitted")
			return
		}
		if perm && !n.fits(in.Records) {
			pstoreErr(w, 507, "permanent namespace is full; nothing written")
			return
		}
		if perm && !n.perm {
			n.perm, n.dirty = true, true
		} else if !perm && in.TTL != nil && *in.TTL != n.ttl {
			n.ttl = *in.TTL
			n.dirty = true
		}
		revs := n.issueRevs(in.Records, now.UnixMilli())
		for _, rec := range in.Records {
			n.set(rec)
		}
		n.prune(now)
		n.evict()
		p.changedLocked()
		writeJSON(w, 200, map[string]any{"ok": true, "n": len(in.Records), "revs": revs})
	})
	mux.HandleFunc("GET /api/pstore/{ns}", func(w http.ResponseWriter, r *http.Request) {
		name, ok := ns(w, r)
		if !ok {
			return
		}
		q := r.URL.Query()
		var since int64
		limit := pstoreLimitDef
		if v := q.Get("since"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				pstoreErr(w, 400, "since must be unix ms")
				return
			}
			since = n
		}
		if v := q.Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				pstoreErr(w, 400, "limit must be a positive integer")
				return
			}
			limit = min(n, pstoreLimitMax)
		}
		prefix := q.Get("prefix")
		byRev := q.Get("order") == "rev"
		if v := q.Get("order"); v != "" && !byRev {
			pstoreErr(w, 400, "order must be rev")
			return
		}
		p := s.startPstore()
		p.mu.Lock()
		n := p.getLocked(name)
		n.prune(pstoreNow())
		if n.dirty {
			p.changedLocked()
		}
		if q.Has("key") {
			rec, found := n.recs[q.Get("key")]
			p.mu.Unlock()
			if !found {
				pstoreErr(w, 404, "not found")
				return
			}
			writeJSON(w, 200, map[string]any{"record": rec})
			return
		}
		if byRev {
			recs, more := n.byRev(since, q.Get("seg"), prefix, limit)
			p.mu.Unlock()
			writeJSON(w, 200, map[string]any{"records": recs, "more": more})
			return
		}
		out := []PRecord{}
		for _, rec := range n.sorted() {
			if len(out) >= limit {
				break
			}
			if rec.At >= since && strings.HasPrefix(rec.Key, prefix) {
				out = append(out, rec)
			}
		}
		p.mu.Unlock()
		writeJSON(w, 200, map[string]any{"records": out})
	})
	mux.HandleFunc("DELETE /api/pstore/{ns}", func(w http.ResponseWriter, r *http.Request) {
		name, ok := ns(w, r)
		if !ok {
			return
		}
		q := r.URL.Query()
		key, prefix, seg := q.Get("key"), q.Get("prefix"), q.Get("seg")
		if key == "" && prefix == "" && seg == "" {
			pstoreErr(w, 400, "prefix, seg or key required")
			return
		}
		p := s.startPstore()
		p.mu.Lock()
		n := p.getLocked(name)
		deleted := 0
		if key != "" {
			if n.drop(key) {
				deleted = 1
			}
		} else if seg != "" {
			for k := range n.recs {
				if segMatch(k, seg) && n.drop(k) {
					deleted++
				}
			}
		} else {
			for k := range n.recs {
				if strings.HasPrefix(k, prefix) && n.drop(k) {
					deleted++
				}
			}
		}
		if n.dirty {
			p.changedLocked()
		}
		p.mu.Unlock()
		writeJSON(w, 200, map[string]any{"ok": true, "n": deleted})
	})
	mux.HandleFunc("POST /api/pstore/{ns}/get", func(w http.ResponseWriter, r *http.Request) {
		name, ok := ns(w, r)
		if !ok {
			return
		}
		var in struct {
			Keys []string `json:"keys"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, pstoreBodyMax)).Decode(&in); err != nil {
			pstoreErr(w, 400, "body must be JSON of at most 4 MiB")
			return
		}
		if len(in.Keys) < 1 || len(in.Keys) > pstoreBatchMax {
			pstoreErr(w, 400, "keys must hold 1 to 500 keys")
			return
		}
		p := s.startPstore()
		p.mu.Lock()
		n := p.getLocked(name)
		n.prune(pstoreNow())
		if n.dirty {
			p.changedLocked()
		}
		out, seen := []PRecord{}, map[string]bool{}
		for _, k := range in.Keys {
			if rec, found := n.recs[k]; found && !seen[k] {
				seen[k] = true
				out = append(out, rec)
			}
		}
		p.mu.Unlock()
		writeJSON(w, 200, map[string]any{"records": out})
	})
}
