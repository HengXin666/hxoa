package cloudagent

import (
	"encoding/json"
	"net/http"
)

// pingEvery is how many unchanged reads pass between keepalive comments.
const pingEvery = 5

// sse writes JSON-RPC responses as server-sent events.
type sse struct {
	w   http.ResponseWriter
	id  json.RawMessage
	out func([]byte) []byte
}

func (s sse) raw(b []byte) {
	s.w.Write(b)
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s sse) event(result any, e *rpcError) {
	id := s.id
	if id == nil {
		id = json.RawMessage("null")
	}
	b, _ := json.Marshal(rpcResp{JSONRPC: "2.0", ID: id, Result: result, Error: e})
	if s.out != nil {
		b = s.out(b)
	}
	s.raw(append(append([]byte("data: "), b...), '\n', '\n'))
}

// stream is message/stream: the Task, then follow.
func (a *A2A) stream(w http.ResponseWriter, r *http.Request, c Call, req rpcReq) {
	t, _, e := a.start(r.Context(), c, req.Params)
	out := a.open(w, c, req)
	if e != nil {
		out.event(nil, e)
		return
	}
	out.event(t.wire(), nil)
	a.follow(r, out, t)
}

// resubscribe is tasks/resubscribe: the task as it stands, then follow.
func (a *A2A) resubscribe(w http.ResponseWriter, r *http.Request, c Call, req rpcReq) {
	t, e := a.lookup(r.Context(), c, req.Params)
	out := a.open(w, c, req)
	if e != nil {
		out.event(nil, e)
		return
	}
	out.event(t.wire(), nil)
	if t.state.Terminal() {
		out.event(t.statusUpdate(true), nil)
		return
	}
	a.follow(r, out, t)
}

func (a *A2A) open(w http.ResponseWriter, c Call, req rpcReq) sse {
	if c.Stream != nil {
		c.Stream()
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	return sse{w: w, id: req.ID, out: c.Out}
}

// follow sends a working update per change of the reply or of the agent's
// progress, then the artifact and a final completed or failed. When
// StreamMax passes first, the last event is a final working update.
func (a *A2A) follow(r *http.Request, out sse, t task) {
	quiet := 0
	note := t.note
	o, err := a.Svc.watchReply(r.Context(), t.target, t.id, StreamMax, func(o Outcome, changed bool) {
		n := a.Svc.progressText(t.target.Gateway.ID, t.target.key())
		if !changed && n == note {
			if quiet++; quiet%pingEvery == 0 {
				out.raw([]byte(": ping\n\n"))
			}
			return
		}
		note = n
		if o.Pending {
			cur, _ := a.tasks.update(t.id, func(x *task) { x.apply(o); x.note = n })
			out.event(cur.statusUpdate(false), nil)
		}
	})
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		out.event(nil, fromErr(err))
		return
	}
	cur, _ := a.tasks.update(t.id, func(x *task) { x.apply(o) })
	if cur.state == TaskCompleted {
		out.event(cur.artifactUpdate(), nil)
	}
	out.event(cur.statusUpdate(true), nil)
}
