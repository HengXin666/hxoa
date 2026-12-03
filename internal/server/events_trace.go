package server

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Trace is the per-event text log of sessions, for an agent to read when the
// pstack flow looks wrong: every event with the stage it maps to, so the
// steps between two stages stay visible.

const traceMax = 600 // events per session, the middle is elided

// WriteTrace writes one block per session: a header, then one line per event.
func WriteTrace(b *strings.Builder, ss []Session, loc *time.Location) {
	for _, s := range ss {
		flags := "-"
		if s.Flow != nil && len(s.Flow.Flags) > 0 {
			flags = strings.Join(s.Flow.Flags, ",")
		}
		fmt.Fprintf(b, "## %s %s %s ~ %s ws=%s flags=%s\n", s.ID, s.Label,
			s.Start.In(loc).Format("01-02 15:04:05"), s.End.In(loc).Format("15:04:05"), strings.Join(s.Workspaces, ","), flags)
		if s.Flow != nil {
			var path []string
			for _, st := range s.Flow.Steps {
				path = append(path, st.Stage)
			}
			fmt.Fprintf(b, "path: %s\n", strings.Join(path, " > "))
		}
		evs := s.Events
		skipFrom, skipTo := len(evs), len(evs)
		if len(evs) > traceMax {
			skipFrom, skipTo = traceMax/2, len(evs)-traceMax/2
		}
		prev := ""
		for i := range evs {
			if i == skipFrom {
				fmt.Fprintf(b, "... %d events elided ...\n", skipTo-skipFrom)
			}
			if i >= skipFrom && i < skipTo {
				continue
			}
			for k, ep := range s.Episodes {
				if ep.From == i {
					fmt.Fprintf(b, "### task %d %s [%s] problems=%d\n", k+1, ep.Title, ep.Outcome, len(ep.Problems))
				}
			}
			e := &evs[i]
			st, _ := stageOf(e)
			mark := "  "
			if st != "" && st != prev {
				mark = "> "
				prev = st
			}
			if st == "" {
				st = "-"
			}
			fmt.Fprintf(b, "%s%s %-8s %s\n", mark, e.TS.In(loc).Format("15:04:05"), st, traceWhat(e))
		}
		b.WriteString("\n")
	}
}

func traceWhat(e *Event) string {
	w := e.Op
	if e.Act != "" {
		w += "/" + e.Act
	}
	if e.Via != "" {
		w += "(" + e.Via + ")"
	}
	if e.Path != "" {
		w += " " + e.Path
	}
	if e.Class != nil && e.Class.Skill != "" {
		w += " [skill " + e.Class.Skill + "]"
	}
	if e.Ckpt != nil {
		w += fmt.Sprintf(" %s: %s", e.Ckpt.Phase, e.Ckpt.Decision)
		if e.Ckpt.Result != "" {
			w += " => " + e.Ckpt.Result
		}
	}
	if e.Cmd != "" && e.Op != "exec" {
		w += " $ " + clip(e.Cmd, 160)
	}
	if e.Code != nil {
		w += fmt.Sprintf(" code=%d", *e.Code)
	}
	if e.SHA != "" {
		w += " " + e.SHA[:min(7, len(e.SHA))]
	}
	if e.OK != nil {
		w += fmt.Sprintf(" ok=%v %s", *e.OK, strings.Join(e.Failed, ","))
	}
	return w
}

// traceRoute: GET /api/observe/trace?since=<duration>&session=<id>&label=<label>&all=1, text/plain.
func (s *Server) traceRoute(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/observe/trace", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if s.Events == nil {
			fmt.Fprintln(w, "观测日志没有开启")
			return
		}
		s.Events.Flush()
		q := r.URL.Query()
		var out []Session
		for _, ss := range Sessionize(ReadEvents(s.Events.Dir(), s.observeSince(r, 24*time.Hour)), SessionGap) {
			if (q.Get("session") == "" || ss.ID == q.Get("session")) && (q.Get("label") == "" || ss.Label == q.Get("label")) {
				out = append(out, ss)
			}
		}
		var b strings.Builder
		WriteTrace(&b, out, time.Local)
		fmt.Fprint(w, b.String())
	})
}
