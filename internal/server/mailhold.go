package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Mail hold (HX-AIOA #2021): the AIOA Worker parks each received mail here
// instead of waking its main Durable Object once per mail. The first mail opens
// a window; when it closes (or an urgent mail arrives, or the batch is full) the
// whole batch is handed to the first request still waiting (the leader), which
// takes it into the Durable Object in one call and reports back how many made
// it. The other requests are then told "ok" or "fallback" (deliver it yourself).
// Only one batch is out at a time, so batches reach the Durable Object in order.
// Nothing is written to disk: a mail lives here only as long as its request.

const (
	mailHoldMaxItems   = 32
	mailHoldMaxBytes   = 8 << 20
	mailHoldBodyMax    = 6 << 20
	mailHoldWindowMax  = 10 * time.Second
	mailHoldKeyMax     = 128
	mailHoldDoneWait   = 10 * time.Second // how long the leader has to report
	mailHoldRequestMax = 60 * time.Second // hard cap on one parked request
)

type mailHoldItem struct {
	Key   string          `json:"key"`
	Input json.RawMessage `json:"input"`
}

type mailHeld struct {
	item mailHoldItem
	gone func() bool // the request has ended (client gave up)
	out  chan any    // buffered 1: the one reply this request gets
}

type mailBatch struct {
	id    string
	held  []*mailHeld
	size  int
	timer *time.Timer
}

type mailHold struct {
	mu       sync.Mutex
	seq      int
	open     *mailBatch   // collecting
	ready    []*mailBatch // closed, waiting for the one in flight
	busy     *mailBatch   // handed to its leader, waiting for done
	doneWait time.Duration
	after    func(time.Duration, func()) *time.Timer
}

func (h *mailHold) init() {
	if h.after == nil {
		h.after = time.AfterFunc
	}
	if h.doneWait == 0 {
		h.doneWait = mailHoldDoneWait
	}
}

// add parks one mail; urgent closes the batch at once.
func (h *mailHold) add(m *mailHeld, window time.Duration, urgent bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.init()
	if h.open == nil {
		h.seq++
		b := &mailBatch{id: strconv.Itoa(h.seq)}
		h.open = b
		b.timer = h.after(window, func() { h.close(b) })
	}
	b := h.open
	b.held = append(b.held, m)
	b.size += len(m.item.Input)
	if urgent || len(b.held) >= mailHoldMaxItems || b.size >= mailHoldMaxBytes {
		h.closeLocked(b)
	}
}

func (h *mailHold) close(b *mailBatch) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeLocked(b)
}

func (h *mailHold) closeLocked(b *mailBatch) {
	if h.open != b {
		return
	}
	h.open = nil
	b.timer.Stop()
	h.ready = append(h.ready, b)
	h.dispatchLocked()
}

// dispatchLocked hands the next ready batch to its leader when none is out.
func (h *mailHold) dispatchLocked() {
	for h.busy == nil && len(h.ready) > 0 {
		b := h.ready[0]
		h.ready = h.ready[1:]
		live := b.held[:0]
		for _, m := range b.held {
			if !m.gone() { // gave up already: it delivers itself
				live = append(live, m)
			}
		}
		if len(live) == 0 {
			continue
		}
		b.held = live
		items := make([]mailHoldItem, len(live))
		for i, m := range live {
			items[i] = m.item
		}
		h.busy = b
		live[0].out <- map[string]any{"lead": b.id, "items": items}
		b.timer = h.after(h.doneWait, func() { h.done(b.id, 0) })
	}
}

// done: the leader reports the first n mails of batch id reached the Durable Object.
func (h *mailHold) done(id string, n int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	b := h.busy
	if b == nil || b.id != id {
		return false
	}
	b.timer.Stop()
	for i, m := range b.held[1:] {
		if i+1 < n {
			m.out <- map[string]any{"ok": true}
		} else {
			m.out <- map[string]any{"fallback": true}
		}
	}
	h.busy = nil
	h.dispatchLocked()
	return true
}

func (s *Server) mailHoldRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/mailhold", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			mailHoldItem
			Now      bool `json:"now"`
			WindowMs int  `json:"window_ms"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, mailHoldBodyMax)).Decode(&in); err != nil {
			writeJSON(w, 400, map[string]any{"error": "body must be JSON of at most 6 MiB"})
			return
		}
		window := time.Duration(in.WindowMs) * time.Millisecond
		if in.Key == "" || len(in.Key) > mailHoldKeyMax || len(in.Input) < 2 || in.Input[0] != '{' || window < 0 || window > mailHoldWindowMax {
			writeJSON(w, 400, map[string]any{"error": "need key (1 to 128 bytes), input object and window_ms 0 to 10000"})
			return
		}
		// park before answering: headers back means the mail is in its batch, so a mail
		// parked after another's headers arrived is never batched ahead of it.
		ctx := r.Context()
		m := &mailHeld{item: in.mailHoldItem, gone: func() bool { return ctx.Err() != nil }, out: make(chan any, 1)}
		s.mailHold.add(m, window, in.Now)
		// answer now: the Worker reads the headers as "the VPS is here", the reply comes when the batch is decided.
		// The WAF / reverse proxy in front (nginx-like) passes headers on only with body bytes and may buffer:
		// send one byte of JSON whitespace with the headers and ask it not to buffer (HX-AIOA #2021).
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(200)
		w.Write([]byte("\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		var reply any = map[string]any{"fallback": true}
		select {
		case reply = <-m.out:
		case <-ctx.Done():
			return
		case <-time.After(mailHoldRequestMax):
		}
		json.NewEncoder(w).Encode(reply)
	})
	mux.HandleFunc("POST /api/mailhold/done", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID string `json:"id"`
			N  int    `json:"n"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil || in.ID == "" || in.N < 0 {
			writeJSON(w, 400, map[string]any{"error": "need id and n >= 0"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": s.mailHold.done(in.ID, in.N)})
	})
}
