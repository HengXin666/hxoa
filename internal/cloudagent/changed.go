package cloudagent

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// Changed reads the reply from the cache until it, or the session's
// dispatched agent's progress, differs from fp, the reply is done, or d
// passes; tok's notices about it are not queued meanwhile.
func (s *Service) Changed(ctx context.Context, tok string, t Target, mid, fp string, d time.Duration) (proto.CloudReply, error) {
	s.pend.mu.Lock()
	s.pend.waiting[tok]++
	s.pend.mu.Unlock()
	defer func() {
		s.pend.mu.Lock()
		s.pend.waiting[tok]--
		s.pend.mu.Unlock()
	}()
	h := s.hubFor(t.Gateway)
	deadline := time.Now().Add(d)
	for {
		h.mu.Lock()
		ch := h.changed
		h.mu.Unlock()
		s.pend.mu.Lock()
		pch := s.pend.changed
		s.pend.mu.Unlock()
		o, err := s.Reply(ctx, t, mid)
		if err != nil {
			return proto.CloudReply{}, err
		}
		w := o.Wire()
		w.Progress = s.progressOf(t.Gateway.ID, t.key())
		w.FP = fingerprint(w)
		left := time.Until(deadline)
		if w.FP != fp || !w.Pending || left <= 0 {
			return w, nil
		}
		select {
		case <-ctx.Done():
			return w, ctx.Err()
		case <-ch:
		case <-pch:
		case <-time.After(min(PollEvery, left)):
		}
	}
}

// fingerprint names a reply and progress state; the stall flag and the
// time of the last hxoa call alone do not make it new.
func fingerprint(r proto.CloudReply) string {
	r.FP = ""
	if r.Progress != nil {
		p := *r.Progress
		p.LastAt, p.Stalled = 0, false
		r.Progress = &p
	}
	b, _ := json.Marshal(r)
	sum := sha1.Sum(b)
	return hex.EncodeToString(sum[:8])
}
