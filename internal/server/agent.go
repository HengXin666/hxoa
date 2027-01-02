package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// ServerVersion is a var so release builds set it with -ldflags -X
// (scripts/ci-build.sh); scripts/ci-version.sh rewrites this line.
var ServerVersion = "hxoad/2.41.2"

type Server struct {
	Store  *Store
	Tunnel *TunnelManager
	Auth   *Auth // panel login
	Update *Updater
	Events *EventLog  // observability log; nil records nothing
	Conns  *ConnStats // per connection request quality; nil records nothing
	ops    opLog
	remote remoteLimiter
	collab collab
	tasks  pstackTasks
	// activity is what each token and sub-agent is doing, for the panel
	activity  activity
	ovHub     ovHub
	ovExt     ovExt      // rows Hub forwards for agents hxoad cannot see (#1115 P3)
	push      pusher     // heartbeat and token events to an outside receiver
	turns     turnWatch  // polls BotArk for a receiver and calls its webhook on change (watch.go)
	nudges    nudgeState // gateway callbacks the AIOA Worker forwards to poll a watch now (watch_nudge.go)
	pstore    pstore     // plugin derived state for a receiver (pstore.go)
	mailHold  mailHold   // mails the AIOA Worker parks here to batch (mailhold.go)
	audit     tokenAudit // token events kept here for /v1/overview/audit (#108)
	wsync     syncMgr    // workspace sync with a peer hxoad
	remotes   remoteScan
	copies    copyHosts // export replicas for container copies
	copyWatch copyWatch
	recycle   recycler   // reclaims agents' temp connections and worktrees (recycle.go)
	ghd       ghDirect   // GitHub data pulled with the local gh for the browser (ghdirect.go)
	aioa      aioaRelay  // AIOA listen / patrol read replica per hxc token (aioa_relay.go)
	desk      deskState  // the KDE desktop hxoa desk drives, when there is one (desk.go)
	ghApp     ghAppState // the GitHub App commands act as, when set up (ghapp_env.go)
	cloudAg   cloudAgent // the optional BotArk cloud agent plugin (cloud_agent.go)
	// Alert receives a container copy that went quiet with unpushed edits; nil sends nothing
	Alert Alerter
}

func (s *Server) PublicURL() string { return s.Tunnel.URL() }

type opEntry struct {
	At     time.Time `json:"at"`
	Who    string    `json:"who"`
	WS     string    `json:"ws"`
	Op     string    `json:"op"`
	Target string    `json:"target"`
	OK     bool      `json:"ok"`
	Note   string    `json:"note,omitempty"`
}

type opLog struct {
	mu   sync.Mutex
	ring []opEntry
}

func (l *opLog) add(e opEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ring = append(l.ring, e)
	if len(l.ring) > 300 {
		l.ring = l.ring[len(l.ring)-300:]
	}
}

func (l *opLog) list() []opEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]opEntry, len(l.ring))
	for i := range l.ring {
		out[i] = l.ring[len(l.ring)-1-i]
	}
	return out
}

type reqCtx struct {
	homeSync HomeSync // -H requests: the home checkout's last sync
	tok      *Token
	ws       *Workspace
	pstack   PstackLevel // resolved for the connection that owns the session
	root     string
	branch   string
	base     string
	secret   string
	agent    string // sub-agent from X-Hxoa-Agent, "" when none
	sess     string // login session from X-Hxoa-Session, "" before 2.19.0
	client   string // client version from X-Hxoa-Client, "" before 2.18.0
	obs      *obsCtx
	ro       bool        // read only, from the login or the token in use
	scope    []string    // paths of the token in use; empty is the whole workspace
	limited  bool        // the login or the token in use is held to some paths
	mask     *maskSet    // the workspace's desensitization rules; nil maps nothing
	mw       *maskWriter // set with mask: the reply on its way out
	op       string      // the endpoint, as the op log names it
	strict   bool        // strict mode of the login workspace (strict.go)
	opErr    string      // a call that answered but failed (exec's nonzero exit), for cloudSaw
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func statusFor(code string) int {
	switch code {
	case proto.CodeConflict, proto.CodeExists, proto.CodeAmbiguous, proto.CodeNoMatch:
		return http.StatusConflict
	case proto.CodeNotFound:
		return http.StatusNotFound
	case proto.CodeDenied:
		return http.StatusForbidden
	case proto.CodeAuth:
		return http.StatusUnauthorized
	case proto.CodeTooLarge:
		return http.StatusRequestEntityTooLarge
	case proto.CodeBusy:
		return http.StatusServiceUnavailable
	}
	return http.StatusBadRequest
}

func writeErr(w http.ResponseWriter, err error) {
	var he interface {
		HTTPStatus() int
		ErrCode() string
	}
	if errors.As(err, &he) {
		writeJSON(w, he.HTTPStatus(), proto.Error{Error: err.Error(), Code: he.ErrCode()})
		return
	}
	var ae *apiErr
	if errors.As(err, &ae) {
		writeJSON(w, statusFor(ae.code), proto.Error{Error: ae.msg, Code: ae.code, Current: ae.current})
		return
	}
	writeJSON(w, http.StatusBadRequest, proto.Error{Error: err.Error(), Code: proto.CodeBadRequest})
}

func bearer(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return r.Header.Get("X-Hxoa-Token")
}

// AgentHandler is the API exposed through the tunnel.
func (s *Server) AgentHandler() http.Handler {
	jobNotify = s.jobEnded
	s.startHomeSync()
	s.tasks.mu.Lock()
	s.tasks.store = s.Store
	s.tasks.mu.Unlock()
	s.startActivity()
	go s.cloud() // followed cloud replies resume after a restart
	s.startPush()
	s.startWatch()
	s.startSync()
	s.startCopyWatch()
	s.startRecycle()
	s.startGhDirect()
	s.refreshAllRemotes()
	mux := http.NewServeMux()
	h := func(path, op string, fn func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error)) {
		mux.HandleFunc(path, func(rw http.ResponseWriter, r *http.Request) {
			w := &tookWriter{ResponseWriter: rw, start: time.Now()}
			secret := bearer(r)
			tok, ws := s.Store.Auth(secret, clientIP(r))
			if tok == nil {
				if !s.cloudNoAuth(w, r, secret) {
					writeJSON(w, 401, proto.Error{Error: "令牌无效或已被删除", Code: proto.CodeAuth})
				}
				return
			}
			if ws.Mirror != nil && ws.Mirror.State != MirrorReady {
				if !s.mirrorReady(ws.ID, mirrorWait) {
					writeErr(w, &apiErr{code: proto.CodeBusy, msg: mirrorBusy(s.Store.Workspace(ws.ID))})
					return
				}
				if tok, ws = s.Store.Auth(secret, clientIP(r)); tok == nil {
					writeJSON(w, 401, proto.Error{Error: "令牌无效或已被删除", Code: proto.CodeAuth})
					return
				}
			}
			who, whoWS := tok, ws // the login, even when -H switches to its home token
			s.cloudConnected(who.ID)
			defer func() {
				s.Conns.Record(who, whoWS, op, r.UserAgent(), time.Since(w.start), w.status, r.Context().Err() != nil, parseNet(r.Header.Get(proto.NetHeader)))
			}()
			queues := []string{tok.ID, tok.Home}
			owner, lvl := tok.ID, s.pstackLevel(ws, tok)
			if r.Header.Get(proto.HomeHeader) != "" && !ws.HomeLib {
				ht, _, err := s.Store.HomeToken(tok)
				if err != nil || ht == nil {
					writeJSON(w, 400, proto.Error{Error: "这个工作区没有关联 home 库, 去掉 -H", Code: proto.CodeBadRequest})
					return
				}
				if tok, ws = s.Store.Auth(ht.Secret, clientIP(r)); tok == nil {
					writeJSON(w, 401, proto.Error{Error: "home 库的配对令牌已失效", Code: proto.CodeAuth})
					return
				}
				secret = ht.Secret
			}
			strict := s.Store.StrictOn(whoWS)
			m, err := s.Store.MaskSet()
			if err != nil {
				writeErr(w, maskText(strict, op, err))
				return
			}
			c := &reqCtx{tok: tok, ws: ws, secret: secret, pstack: lvl, agent: agentOf(r), sess: sessOf(r), client: r.Header.Get(proto.ClientHeader), mask: m, op: op, strict: strict}
			var out http.ResponseWriter = w
			if m != nil {
				c.mw = newMaskWriter(w, m)
				c.mw.strict = strict
				out = c.mw
				defer c.mw.finish()
			}
			root, branch, base, err := ensureWorker(ws, tok)
			if err != nil {
				writeErr(out, err)
				return
			}
			c.root, c.branch, c.base = root, branch, base
			homeNote := ""
			if r.Header.Get(proto.HomeHeader) != "" && ws.HomeLib && !ws.Workers {
				c.homeSync = homeSyncFresh(ws.Name, ws.Path)
				homeNote = homeSyncNote(c.homeSync)
			}
			if c.sess != "" && op != "bye" {
				s.Store.ByeSession(who.ID, c.sess, false)
			}
			r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
			if m != nil {
				if err := maskRequest(c, r, op); err != nil {
					s.ops.add(opEntry{At: time.Now(), Who: tok.Label, WS: ws.Name, Op: op, Note: err.Error()})
					writeErr(out, c.shown(err))
					return
				}
			}
			s.watch(ws)
			paths := peekPaths(r)
			if err := s.scopeGate(c, who, op, paths); err != nil {
				s.ops.add(opEntry{At: time.Now(), Who: tok.Label, WS: ws.Name, Op: op, Target: strings.Join(paths, " "), Note: err.Error()})
				s.cloudSaw(who.ID, op, strings.Join(paths, " "), err.Error())
				writeErr(out, err)
				return
			}
			gx := newGateCtx(c, peekGate(r, op), time.Now())
			if err := s.pstackGate(c, owner, lvl, gx); err != nil {
				s.ops.add(opEntry{At: time.Now(), Who: tok.Label, WS: ws.Name, Op: op, Target: gx.req.path + gx.req.cmd, Note: err.Error()})
				s.cloudSaw(who.ID, op, gx.req.path+gx.req.cmd, err.Error())
				writeErr(out, err)
				return
			}
			s.rescan(c)
			// one login sees the notices of both its project token and its home token
			var notes []string
			for _, id := range queues {
				if id != "" {
					notes = append(notes, s.collab.drain(id)...)
				}
			}
			if homeNote != "" {
				notes = append(notes, homeNote)
			}
			setNotices(out, notes)
			target, err := fn(out, r, c)
			if err == nil {
				s.tasks.record(taskKey(owner, c), gx.step)
				s.track(c, op, paths)
				s.actOp(c, op, target, paths)
				s.observe(c, op, r, paths)
				s.cloudSaw(who.ID, op, target, c.opErr)
			} else {
				s.conflictEvent(c, op, err, paths)
				s.cloudSaw(who.ID, op, target, err.Error())
			}
			e := opEntry{At: time.Now(), Who: tok.Label, WS: ws.Name, Op: op, Target: target, OK: err == nil}
			if err != nil {
				e.Note = err.Error()
				writeErr(out, c.shown(err))
			}
			if !quietOps[op] || err != nil {
				s.ops.add(e)
			}
		})
	}
	decode := decodeJSON

	h("/v1/hello", "hello", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		s.refreshRemotes(c.ws, false)
		mode := "direct"
		if c.ws.Workers {
			mode = "worker"
		}
		writeJSON(w, 200, proto.Hello{OK: true, Server: ServerVersion, Proto: proto.Version, Workspace: c.ws.Name,
			Identity: c.tok.Label, Root: c.root, Mode: mode, Branch: c.branch, Base: c.base, Exec: c.ws.Exec && !strictNoExec(c), Attach: !c.ws.NoAttach, Home: s.homeName(c.ws), Pstack: pstackShown(c.pstack),
			RO: c.ro, Paths: c.scope, HomeSync: homeSyncLine(c.homeSync), Desk: s.deskOn(c)})
		return "", nil
	})
	// Agent 自己把 worker 分支合进用户当前分支: 与面板的合并相同, 有冲突或用户目录有未提交修改就撤销并报错
	h("/v1/merge", "merge", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		if r.Method != http.MethodPost {
			return "", errf(proto.CodeBadRequest, "用 POST")
		}
		if !c.ws.Workers {
			return "", errf(proto.CodeDenied, "direct 模式直接改用户的目录, 不用合并")
		}
		out, err := mergeWorker(c.ws, c.tok)
		if err != nil {
			return "", errf(proto.CodeBadRequest, err.Error())
		}
		writeJSON(w, 200, map[string]any{"ok": true, "base": c.ws.Branch(), "output": s.disguiseFor(c, "", "").out(out)})
		return c.ws.Branch(), nil
	})
	h("/v1/bye", "bye", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		if c.sess == "" || r.URL.Query().Get("all") != "" {
			s.Store.Bye(c.secret)
		} else {
			s.Store.ByeSession(c.tok.ID, c.sess, true)
		}
		s.deskRest()
		s.tokenEvent("bye", c.tok, c.ws)
		writeJSON(w, 200, map[string]any{"ok": true})
		return "", nil
	})
	h("/v1/ls", "ls", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		q := r.URL.Query()
		depth, _ := strconv.Atoi(q.Get("depth"))
		max, _ := strconv.Atoi(q.Get("max"))
		out, err := doLs(c.root, q.Get("path"), depth, max)
		if err != nil {
			return q.Get("path"), err
		}
		filterLs(c.scope, out)
		writeJSON(w, 200, out)
		return q.Get("path"), nil
	})
	h("/v1/read", "read", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		q := r.URL.Query()
		start, _ := strconv.Atoi(q.Get("start"))
		end, _ := strconv.Atoi(q.Get("end"))
		out, err := doReadV(c.root, q.Get("path"), start, end, c.view())
		if err != nil {
			return q.Get("path"), err
		}
		if abs, err := resolve(c.root, q.Get("path"), false); err == nil && !out.Binary {
			if ds := s.fileSwap().at(abs); len(ds) > 0 {
				out.Content = ds.out(out.Content) // versions stay on the real bytes (git_disguise.go)
			}
		}
		writeJSON(w, 200, out)
		return q.Get("path"), nil
	})
	h("/v1/write", "write", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		var req proto.WriteReq
		if err := decode(r, &req); err != nil {
			return "", err
		}
		if abs, err := resolve(c.root, req.Path, true); err == nil {
			req.Content = string(s.fileSwap().inData(abs, []byte(req.Content)))
		}
		out, err := doWriteR(c.root, &req, s.maskGuard(c), c.view(), c.restorer())
		if err != nil {
			return req.Path, err
		}
		writeJSON(w, 200, out)
		return req.Path, nil
	})
	h("/v1/patch", "patch", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		var req proto.PatchReq
		if err := decode(r, &req); err != nil {
			return "", err
		}
		if abs, err := resolve(c.root, req.Path, true); err == nil {
			if ds := s.fileSwap().at(abs); len(ds) > 0 {
				for i := range req.Edits {
					e := &req.Edits[i]
					e.Old, e.New = ds.in(e.Old), ds.in(e.New)
					for k := range e.Lines {
						e.Lines[k] = ds.in(e.Lines[k])
					}
				}
			}
		}
		out, err := doPatchM(c.root, &req, s.maskGuard(c), c.view(), c.mask)
		if err != nil {
			return req.Path, err
		}
		writeJSON(w, 200, out)
		return req.Path, nil
	})
	h("/v1/rm", "rm", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		var req proto.RmReq
		if err := decode(r, &req); err != nil {
			return "", err
		}
		if err := doRmG(c.root, &req, s.maskGuard(c), c.view()); err != nil {
			return req.Path, err
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return req.Path, nil
	})
	h("/v1/mv", "mv", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		var req proto.MvReq
		if err := decode(r, &req); err != nil {
			return "", err
		}
		if err := doMvV(c.root, &req, c.view()); err != nil {
			return req.From, err
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return req.From + " -> " + req.To, nil
	})
	h("/v1/mkdir", "mkdir", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		var req proto.MkdirReq
		if err := decode(r, &req); err != nil {
			return "", err
		}
		created, err := doMkdir(c.root, &req)
		if err != nil {
			return req.Path, err
		}
		writeJSON(w, 200, map[string]any{"ok": true, "created": created})
		return req.Path, nil
	})
	h("/v1/grep", "grep", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		var req proto.GrepReq
		if err := decode(r, &req); err != nil {
			return "", err
		}
		var out *proto.TextReply
		var err error
		fs := s.fileSwap().near(c.root)
		shown := req.Pattern
		if abs, err := resolve(c.root, req.Path, false); err == nil {
			if ds := fs.at(abs); len(ds) > 0 {
				req.Pattern = ds.in(req.Pattern) // searched wholly inside a disguised path
			}
		}
		if c.strict && c.mask != nil {
			out, err = c.mask.strictGrep(c.root, c.scope, &req)
			if err == nil {
				out.Text = fs.grepText(c.root, out.Text)
			}
		} else {
			out, err = scopedGrep(c.root, c.scope, &req, fs.grepView(c.root, c.mask.grepView()))
		}
		req.Pattern = shown
		if err != nil {
			return req.Pattern, err
		}
		writeJSON(w, 200, out)
		return req.Pattern, nil
	})
	h("/v1/exec", "exec", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		if !c.ws.Exec {
			return "", errf(proto.CodeDenied, "这个工作区没有开启命令执行")
		}
		var req proto.ExecReq
		if err := decode(r, &req); err != nil {
			return "", err
		}
		ds, sw := s.disguiseRun(c, req.Dir, req.Cmd) // a disguised repository: fakes become real going in, real become fakes going out (git_disguise.go)
		req.Cmd, req.Stdin = ds.in(req.Cmd), ds.in(req.Stdin)
		var box *execBox
		if c.strict {
			b, err := s.strictBox(c, &req)
			if err != nil {
				return req.Cmd, err
			}
			box = b
		}
		c.obs = &obsCtx{cmd: req.Cmd, stdin: req.Stdin, dir: req.Dir}
		cmd := req.Cmd
		if err := buildGuard(&req); err != nil {
			return cmd, err
		}
		if err := s.branchGuard(c, &req); err != nil {
			return cmd, err
		}
		done := s.gate(c, &req)
		gated := done != nil
		done = s.commitHook(c, done)
		done, failed := s.actExec(c, cmd, req.Dir, req.Bg, done)
		tokID := c.tok.ID
		detached := func(j *job) { s.jobEnded(tokID, j) }
		app := s.ghAppRunFor(runDir(c.root, req.Dir), req.Cmd, req.GhRole)
		run := req
		if box == nil {
			run.Cmd = sw.wrap(run.Cmd) // the directories it works in at run time (git_disguise.go)
			if sw != nil {
				prev := done
				done = func(j *job) {
					sw.close()
					if prev != nil {
						prev(j)
					}
				}
			}
		} else {
			sw.close()
		}
		out, err := doExecIn(c.root, tokID, &run, box, app, done, detached)
		if err != nil {
			sw.close()
			failed()
			return req.Cmd, err
		}
		out.Gated = gated
		out.Stderr = app.notice() + out.Stderr
		rememberJobDisguise(out.Job, sw)
		sw.set().mapReply(&out.Stdout, &out.Stderr)
		c.mask.maskRunEnd(out)
		if !out.Running && (out.Code != 0 || out.TimedOut) {
			c.opErr = fmt.Sprintf("退出码 %d: %s", out.Code, clip(lastLine(out.Stderr), 160))
			if out.TimedOut {
				c.opErr = "超时, " + c.opErr
			}
		}
		writeJSON(w, 200, out)
		return req.Cmd, nil
	})
	h("/v1/ckpt", "ckpt", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		if r.Method != http.MethodPost {
			return "", errf(proto.CodeBadRequest, "用 POST")
		}
		var req proto.CkptReq
		if err := decode(r, &req); err != nil {
			return "", err
		}
		if strings.TrimSpace(req.Phase) == "" || strings.TrimSpace(req.Decision) == "" {
			return "", errf(proto.CodeBadRequest, "phase 和 decision 不能为空")
		}
		if strings.TrimSpace(req.Phase) == "plan" {
			s.refreshRemotes(c.ws, false)
		}
		warn, err := titleGate(c, &req)
		if err != nil {
			return "", err
		}
		at, err := s.ckptEvent(c, &req)
		if err != nil {
			return "", err
		}
		s.cloudCkpt(c, &req)
		if strings.TrimSpace(req.Phase) == "plan" && req.Plan != nil && c.ws.Workers {
			warn = append(warn, onPlanBranch(c.root, workerBranch(c.tok), req.Plan.Issue)...)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "ts": at, "logged": s.Events != nil, "plan": s.activity.planVersion(s.actWhoOf(c).key()), "warn": warn})
		return req.Phase, nil
	})
	h("/v1/job", "job", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		q := r.URL.Query()
		wait, _ := strconv.Atoi(q.Get("wait"))
		out, err := jobStatus(c.tok.ID, q.Get("id"), wait, q.Get("kill") == "1")
		if err != nil {
			return q.Get("id"), err
		}
		jobDisguiseOf(q.Get("id")).mapReply(&out.Stdout, &out.Stderr)
		c.mask.maskRunEnd(out)
		writeJSON(w, 200, out)
		return q.Get("id"), nil
	})
	h("/v1/tar", "tar", func(w http.ResponseWriter, r *http.Request, c *reqCtx) (string, error) {
		q := r.URL.Query()
		if _, err := resolve(c.root, q.Get("path"), false); err != nil {
			return q.Get("path"), err
		}
		w.Header().Set("Content-Type", "application/gzip")
		return q.Get("path"), s.maskedTar(c, q.Get("path"), w, q.Get("all") != "1")
	})
	s.overviewRoutes(mux)   // read-only bot overview, its own token (#1115)
	s.ghDirectRoutes(mux)   // read-only GitHub data, overview token (#109)
	s.aioaRelayRoutes(mux)  // AIOA listen / patrol read replica, hxc token (HX-AIOA #1409)
	s.watchNudgeRoutes(mux) // gateway callback forwarded by the AIOA Worker, signed with the watch's hook secret (HX-AIOA #1882)
	h("/v1/gh/attach", "gh-attach", s.ghAttach)
	h("/v1/desk/shot", "desk-shot", s.deskShot) // KDE Plasma only; elsewhere answers as an unknown path (desk.go)
	h("/v1/desk/act", "desk-act", s.deskAct)
	h("/v1/ws/pull", "ws-pull", s.wsPull)
	h("/v1/ws/push", "ws-push", s.wsPush)
	h("/v1/ws/run", "ws-run", s.wsRun)
	h("/v1/ws/beat", "ws-beat", s.wsBeat)
	s.cloudAgentRoutes(h) // BotArk cloud agents, 404 while the plugin is off (cloud_agent_api.go)
	admin := s.RemoteAdminHandler()
	mux.Handle(adminPrefix, s.maskAdmin(admin))
	mux.Handle(adminPrefixOld, s.maskAdmin(admin))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, unknownPath)
	})
	return mux
}

// jobEnded tells the token that started a background job how it ended, on its next call.
func (s *Server) jobEnded(tokID string, j *job) {
	msg := fmt.Sprintf("后台 job %s 已结束: 退出码 %d, 用时 %ds", j.id, j.code, int(j.ended.Sub(j.started).Seconds()))
	if j.timedOut {
		msg = fmt.Sprintf("后台 job %s 超时被终止 (%ds)", j.id, int(j.ended.Sub(j.started).Seconds()))
	}
	s.collab.push(tokID, msg+"; hxoa job "+j.id+" 看输出")
}
