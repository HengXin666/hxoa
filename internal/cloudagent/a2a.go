package cloudagent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// A2A serves the Agent2Agent 0.3 JSON-RPC binding, one endpoint per cloud agent.
type A2A struct {
	Svc   *Service
	tasks taskMap
	once  sync.Once
}

// StreamMax bounds one message/stream.
var StreamMax = 30 * time.Minute

// JSON-RPC and A2A error codes.
const (
	rpcParse        = -32700
	rpcInvalid      = -32600
	rpcNoMethod     = -32601
	rpcParams       = -32602
	rpcInternal     = -32603
	rpcTaskNotFound = -32001
	rpcNoCancel     = -32002
)

// Call is one request to an agent's endpoint, with what the caller supplies.
type Call struct {
	Gateway string
	Agent   string
	Tok     string                               // the caller's hxoa token id; tasks answer only it
	URL     string                               // the endpoint's public address, for the card
	Init    func(ws proto.WorkspaceSel) InitFunc // the init prompt for a new session
	MayNew  func() error                         // nil, or refuses a new context (dispatch depth)
	MayUse  func(gw, session string) error       // nil, or refuses a context the caller did not make
	Stream  func()                               // called before an SSE reply, so the writer passes bytes through
	Out     func([]byte) []byte
}

// CardPath is the agent card's path below an endpoint.
const CardPath = "/.well-known/agent-card.json"

// Card answers the agent card.
func (a *A2A) Card(ctx context.Context, c Call) (any, error) {
	g, err := a.Svc.Store.Lookup(c.Gateway)
	if err != nil {
		return nil, err
	}
	ag, err := a.Svc.agent(ctx, g, c.Agent)
	if err != nil {
		return nil, err
	}
	desc := "BotArk 上的云 Agent " + ag.Name
	if ag.Platform != "" {
		desc += " (" + ag.Platform + ")"
	}
	return map[string]any{
		"name":               ag.Name,
		"description":        desc + ", 经 hxoad 转发",
		"url":                c.URL,
		"version":            "1.0.0",
		"protocolVersion":    "0.3.0",
		"preferredTransport": "JSONRPC",
		"capabilities":       map[string]any{"streaming": true, "pushNotifications": true},
		"defaultInputModes":  []string{"text/plain"},
		"defaultOutputModes": []string{"text/plain"},
		"skills":             []map[string]any{{"id": "chat", "name": "对话", "description": "和云 Agent 对话", "tags": []string{"chat"}}},
		"securitySchemes":    map[string]any{"bearer": map[string]any{"type": "http", "scheme": "bearer"}},
		"security":           []map[string][]string{{"bearer": {}}},
	}, nil
}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func rpcErr(code int, msg string) *rpcError { return &rpcError{Code: code, Message: msg} }

// fromErr maps a service error: BotArk's own become -32603 with its status.
func fromErr(err error) *rpcError {
	var e *Error
	if errors.As(err, &e) {
		if e.Code == proto.CodeCloudAgent {
			return &rpcError{Code: rpcInternal, Message: e.Msg, Data: map[string]any{"status": e.Status}}
		}
		if e.Code == proto.CodeBadRequest || e.Code == proto.CodeNotFound {
			return rpcErr(rpcParams, e.Msg)
		}
	}
	return rpcErr(rpcInternal, err.Error())
}

func writeRPC(w http.ResponseWriter, id json.RawMessage, result any, e *rpcError) {
	if id == nil {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(rpcResp{JSONRPC: "2.0", ID: id, Result: result, Error: e})
}

// Serve answers one JSON-RPC request; the transport (auth, the switch) is the caller's.
func (a *A2A) Serve(w http.ResponseWriter, r *http.Request, c Call) {
	var req rpcReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRPC(w, nil, nil, rpcErr(rpcParse, "请求不是合法 JSON"))
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		writeRPC(w, req.ID, nil, rpcErr(rpcInvalid, "不是 JSON-RPC 2.0 请求"))
		return
	}
	ctx := r.Context()
	a.once.Do(func() { a.Svc.onChange(a.changed) })
	switch req.Method {
	case "message/send":
		res, e := a.send(ctx, c, req.Params)
		writeRPC(w, req.ID, res, e)
	case "message/stream":
		a.stream(w, r, c, req)
	case "tasks/get":
		res, e := a.get(ctx, c, req.Params)
		writeRPC(w, req.ID, res, e)
	case "tasks/cancel":
		res, e := a.cancel(ctx, c, req.Params)
		writeRPC(w, req.ID, res, e)
	case "tasks/pushNotificationConfig/set":
		res, e := a.pushSet(ctx, c, req.Params)
		writeRPC(w, req.ID, res, e)
	case "tasks/pushNotificationConfig/get":
		res, e := a.pushGet(ctx, c, req.Params)
		writeRPC(w, req.ID, res, e)
	case "tasks/resubscribe":
		a.resubscribe(w, r, c, req)
	default:
		writeRPC(w, req.ID, nil, rpcErr(rpcNoMethod, "不支持的方法 "+req.Method))
	}
}

type sendParams struct {
	Message struct {
		Parts []struct {
			Kind string `json:"kind"`
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"parts"`
		ContextID string  `json:"contextId"`
		Metadata  a2aMeta `json:"metadata"`
	} `json:"message"`
	Configuration struct {
		Blocking bool        `json:"blocking"`
		Push     *pushConfig `json:"pushNotificationConfig"`
	} `json:"configuration"`
	Metadata a2aMeta `json:"metadata"`
}

// a2aMeta is the metadata hxoad reads: the workspace a new context's agent gets a token for.
type a2aMeta struct {
	Workspace proto.WorkspaceSel `json:"workspace"`
}

// start sends the message and records its task.
func (a *A2A) start(ctx context.Context, c Call, raw json.RawMessage) (task, bool, *rpcError) {
	var p sendParams
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil {
		return task{}, false, rpcErr(rpcParams, "params 要有 message")
	}
	var texts []string
	for _, part := range p.Message.Parts {
		if (part.Kind == "text" || part.Type == "text") && part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	text := strings.TrimSpace(strings.Join(texts, "\n"))
	if text == "" {
		return task{}, false, rpcErr(rpcParams, "message.parts 里没有文本")
	}
	g, ag, e := a.endpoint(ctx, c)
	if e != nil {
		return task{}, false, e
	}
	push := p.Configuration.Push
	if push != nil {
		if e := push.check(); e != nil {
			return task{}, false, e
		}
	}
	var sent proto.CloudSent
	var err error
	if p.Message.ContextID == "" {
		if c.MayNew != nil {
			err = c.MayNew()
		}
		ws := proto.WorkspaceSel(firstOf(string(p.Message.Metadata.Workspace), string(p.Metadata.Workspace))).Effective(false, true)
		if err == nil {
			sent, err = a.Svc.NewSession(ctx, proto.CloudNewReq{Gateway: g.ID, Agent: ag.ID, Text: text, Workspace: ws}, c.Init(ws), c.Tok)
		}
	} else {
		if c.MayUse != nil {
			err = c.MayUse(g.ID, p.Message.ContextID)
		}
		if err == nil {
			sent, err = a.Svc.Send(ctx, proto.CloudSendReq{Gateway: g.ID, Agent: ag.ID, Session: p.Message.ContextID, Text: text}, c.Tok)
		}
	}
	if err != nil {
		return task{}, false, fromErr(err)
	}
	if sent.MessageID == "" {
		return task{}, false, rpcErr(rpcInternal, "云端没有返回 message_id, 没法跟踪这次回复")
	}
	t := task{id: sent.MessageID, target: Target{Gateway: g, Account: sent.Account, Session: sent.Session}, state: TaskWorking, at: time.Now(), push: push, owner: c.Tok, agent: ag.ID}
	a.tasks.put(t)
	a.changed(g.ID, t.target.key())
	t, _ = a.tasks.get(t.id)
	return t, p.Configuration.Blocking, nil
}

func (a *A2A) send(ctx context.Context, c Call, raw json.RawMessage) (any, *rpcError) {
	t, blocking, e := a.start(ctx, c, raw)
	if e != nil {
		return nil, e
	}
	if !blocking {
		return t.wire(), nil
	}
	o, err := a.Svc.Wait(ctx, t.target, t.id, WaitFor(proto.CloudWaitMax), false)
	if err != nil {
		return nil, fromErr(err)
	}
	t, _ = a.tasks.update(t.id, func(x *task) { x.apply(o) })
	return t.wire(), nil
}

type idParams struct {
	ID string `json:"id"`
}

// endpoint resolves the gateway and agent of the path.
func (a *A2A) endpoint(ctx context.Context, c Call) (Gateway, proto.CloudAgent, *rpcError) {
	g, err := a.Svc.Store.Lookup(c.Gateway)
	if err != nil {
		return Gateway{}, proto.CloudAgent{}, fromErr(err)
	}
	ag, err := a.Svc.agent(ctx, g, c.Agent)
	if err != nil {
		return Gateway{}, proto.CloudAgent{}, fromErr(err)
	}
	return g, ag, nil
}

func (a *A2A) lookup(ctx context.Context, c Call, raw json.RawMessage) (task, *rpcError) {
	var p idParams
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil || p.ID == "" {
		return task{}, rpcErr(rpcParams, "params 要有 id")
	}
	return a.mine(ctx, c, p.ID)
}

// mine is task id when the caller made it at this endpoint; others' are not found.
func (a *A2A) mine(ctx context.Context, c Call, id string) (task, *rpcError) {
	t, ok := a.tasks.get(id)
	if !ok || t.owner != c.Tok {
		return task{}, rpcErr(rpcTaskNotFound, "Task not found: "+id)
	}
	g, ag, e := a.endpoint(ctx, c)
	if e != nil || g.ID != t.target.Gateway.ID || ag.ID != t.agent {
		return task{}, rpcErr(rpcTaskNotFound, "Task not found: "+id+" (不是这个端点的任务)")
	}
	return t, nil
}

func (a *A2A) get(ctx context.Context, c Call, raw json.RawMessage) (any, *rpcError) {
	t, e := a.lookup(ctx, c, raw)
	if e != nil {
		return nil, e
	}
	if !t.state.Terminal() {
		o, err := a.Svc.Reply(ctx, t.target, t.id)
		if err != nil {
			return nil, fromErr(err)
		}
		t, _ = a.tasks.update(t.id, func(x *task) { x.apply(o) })
	}
	return t.wire(), nil
}

func (a *A2A) cancel(ctx context.Context, c Call, raw json.RawMessage) (any, *rpcError) {
	t, e := a.lookup(ctx, c, raw)
	if e != nil {
		return nil, e
	}
	if t.state.Terminal() {
		return nil, rpcErr(rpcNoCancel, "Task cannot be canceled: 已经是 "+string(t.state))
	}
	st, err := a.Svc.Stop(ctx, t.target)
	if err != nil {
		return nil, fromErr(err)
	}
	if !st.OK {
		return nil, rpcErr(rpcNoCancel, "Task cannot be canceled: 云端不支持停止")
	}
	t, _ = a.tasks.update(t.id, func(x *task) { x.state, x.at = TaskCanceled, time.Now() })
	return t.wire(), nil
}
