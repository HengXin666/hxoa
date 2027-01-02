package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/HengXin666/hxoa/internal/cloudagent"
	"github.com/HengXin666/hxoa/internal/proto"
)

// The cloud agent's reports to HX-AIOA's global ledger ride on the push AIOA
// registered (PushConfig, push.go): the same address, the same signing
// secret, X-Hxoa-Event "dispatch" alone or "batch" (HX-AIOA
// docs/api/ledger-report.md). No address or token of its own.

var aioaClient = &http.Client{Timeout: pushTimeout}

// aioaBatch is a push of several reports, shaped like PushMsg's batch.
type aioaBatch struct {
	Type      string               `json:"type"` // batch
	At        time.Time            `json:"at"`
	Server    string               `json:"server"`
	PublicURL string               `json:"public_url"`
	Msgs      []proto.AioaDispatch `json:"msgs"`
}

func (s *Server) aioaTransport() cloudagent.AioaTransport {
	cloudagent.Version = ServerVersion
	return cloudagent.AioaTransport{
		Target: func() string { return s.Store.Push().URL },
		Post:   s.aioaPost,
	}
}

// aioaPost sends msgs as one signed push; a receiver that refuses the batch
// (400) gets them one by one. It returns the verdicts the answers carry.
func (s *Server) aioaPost(msgs []proto.AioaDispatch) ([]proto.AioaReview, error) {
	cfg := s.Store.Push()
	if cfg.URL == "" {
		return nil, cloudagent.ErrNoTarget
	}
	if len(msgs) == 1 {
		return s.aioaPost1(cfg, "dispatch", msgs[0])
	}
	out, err := s.aioaPost1(cfg, pushTypeBatch, aioaBatch{Type: pushTypeBatch, At: time.Now(), Server: ServerVersion, PublicURL: s.PublicURL(), Msgs: msgs})
	var he *pushHTTPError
	if !errors.As(err, &he) || he.code != http.StatusBadRequest {
		return out, err
	}
	for _, m := range msgs {
		r, err := s.aioaPost1(cfg, "dispatch", m)
		if err != nil {
			return out, err
		}
		out = append(out, r...)
	}
	return out, nil
}

func (s *Server) aioaPost1(cfg PushConfig, typ string, v any) ([]proto.AioaReview, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if mk := s.Store.unionMask(); mk != nil { // the receiver is outside this machine
		if out, ok := mk.mapReplyJSON(body, map[int]bool{}); ok {
			body = out
		}
	}
	req, err := http.NewRequest("POST", cfg.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ServerVersion)
	req.Header.Set(PushTypeHeader, typ)
	req.Header.Set(PushSigHeader, PushSign(cfg.Secret, body))
	resp, err := aioaClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, &pushHTTPError{code: resp.StatusCode, status: resp.Status}
	}
	var ans struct {
		Reviews []proto.AioaReview `json:"reviews"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	json.Unmarshal(b, &ans)
	return ans.Reviews, nil
}

// aioaSyncRoutes serve the panel's "同步到 HX-AIOA" switch and status.
func (s *Server) aioaSyncRoutes(mux *http.ServeMux, fail func(http.ResponseWriter, error)) {
	mux.HandleFunc("GET /api/cloud-agent/aioa-sync", func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloud()
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "sync": svc.Aioa.View()})
	})
	mux.HandleFunc("PUT /api/cloud-agent/aioa-sync", func(w http.ResponseWriter, r *http.Request) {
		svc, _, err := s.cloud()
		if err != nil {
			fail(w, err)
			return
		}
		var in proto.AioaSyncSet
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Enabled == nil {
			fail(w, errf(proto.CodeBadRequest, `要给 {"enabled": true|false}`))
			return
		}
		v := svc.Aioa.Set(in)
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "cloud-agent", Target: "aioa-sync enabled=" + strconv.FormatBool(v.Enabled), OK: true})
		writeJSON(w, 200, map[string]any{"ok": true, "sync": v})
	})
}
