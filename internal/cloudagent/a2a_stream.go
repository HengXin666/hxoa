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

// stream is message/stream: the Task, a working update per change of the
// reply, then the artifact and a final completed or failed. When StreamMax
// passes first, the last event is a final working update; tasks/get goes on.
func (a *A2A) stream(w http.ResponseWriter, r *http.Request, c Call, req rpcReq) {
	t, _, e := a.start(r.Context(), c, req.Params)
	if c.Stream != nil {
		c.Stream()
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	out := sse{w: w, id: req.ID, out: c.Out}
	if e != nil {
		out.event(nil, e)
		return
	}
	out.event(t.wire(), nil)
	quiet := 0
	o, err := a.Svc.watch(r.Context(), t.target, t.id, StreamMax, false, func(o Outcome, changed bool) {
		if !changed {
			if quiet++; quiet%pingEvery == 0 {
				out.raw([]byte(": ping\n\n"))
			}
			return
		}
		if o.Pending {
			cur, _ := a.tasks.update(t.id, func(x *task) { x.apply(o) })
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
