package proto

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// The cloud agent endpoints (/v1/cloud/*) drive BotArk's cloud agents through
// a gateway hxoad keeps; see docs/CLOUD_AGENT.md.

// CodeCloudAgent marks an error BotArk answered, passed through as is.
const CodeCloudAgent = "cloud_agent"

// CloudWaitMax is the longest one request waits for a reply, in seconds.
const CloudWaitMax = 50

// CloudTool is one tool call inside a reply.
type CloudTool struct {
	Name    string `json:"name"`
	Status  string `json:"status"` // running, done or error
	Summary string `json:"summary,omitempty"`
}

// CloudMessage is one message of a cloud session.
type CloudMessage struct {
	ID        string      `json:"id"`
	Role      string      `json:"role"` // user or assistant
	Text      string      `json:"text"`
	Tools     []CloudTool `json:"tools,omitempty"`
	CreatedAt int64       `json:"created_at,omitempty"` // unix ms
}

// CloudGateway is a gateway as agents see it.
type CloudGateway struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Base string `json:"base"`
}

// CloudAgent is one BotArk bot.
type CloudAgent struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Platform     string `json:"platform"`
	Account      string `json:"account"`
	Session      string `json:"session,omitempty"`
	SessionTitle string `json:"session_title,omitempty"`
	Status       string `json:"status,omitempty"`
	Group        string `json:"group,omitempty"`       // its BotArk group's name
	SessionNew   bool   `json:"session_new,omitempty"` // Session is one hxoad just made, newer than BotArk's active one
	Gateway      string `json:"gw,omitempty"`          // set when agents of every gateway are listed
	GatewayName  string `json:"gw_name,omitempty"`
}

// CloudSession is one session (BotArk project) of an account.
type CloudSession struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Status string `json:"status,omitempty"`
}

// CloudNewReq opens a session; Init is true when absent.
type CloudNewReq struct {
	Gateway     string       `json:"gw,omitempty"`
	Agent       string       `json:"agent,omitempty"`
	Account     string       `json:"account,omitempty"`
	Title       string       `json:"title,omitempty"`
	Workspace   WorkspaceSel `json:"workspace,omitempty"` // "" is the caller's own, see Effective
	NoWorkspace bool         `json:"no_workspace,omitempty"`
	Init        *bool        `json:"init,omitempty"`
	Text        string       `json:"text,omitempty"`
	Wait        int          `json:"wait,omitempty"`
}

// WorkspaceSel names the workspace a new session's token is for: "" the
// default, "." the caller's own, WorkspaceNone none, else a workspace name or
// id; JSON true means "." and false none.
type WorkspaceSel string

// WorkspaceNone is no workspace: the agent gets no token.
const WorkspaceNone WorkspaceSel = "-"

// Effective is the workspace a new session gets: the caller's own unless
// none was asked for, or the session has no init prompt to carry the token.
func (w WorkspaceSel) Effective(none, init bool) WorkspaceSel {
	switch {
	case none || w == WorkspaceNone:
		return ""
	case w == "" && init:
		return "."
	}
	return w
}

func (w *WorkspaceSel) UnmarshalJSON(b []byte) error {
	var on bool
	if json.Unmarshal(b, &on) == nil {
		*w = WorkspaceNone
		if on {
			*w = "."
		}
		return nil
	}
	var s string
	err := json.Unmarshal(b, &s)
	*w = WorkspaceSel(s)
	return err
}

// CloudSendReq sends one message; without Session it goes to the agent's current one.
type CloudSendReq struct {
	Gateway string `json:"gw,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Account string `json:"account,omitempty"`
	Session string `json:"session,omitempty"`
	Text    string `json:"text"`
	Wait    int    `json:"wait,omitempty"`
}

// CloudStopReq stops the running turn of a session.
type CloudStopReq struct {
	Gateway string `json:"gw,omitempty"`
	Account string `json:"account"`
	Session string `json:"session"`
}

// CloudReply is the reply to one sent message so far.
type CloudReply struct {
	Pending  bool           `json:"pending"`
	Reply    *CloudMessage  `json:"reply,omitempty"`
	Error    string         `json:"error,omitempty"`    // BotArk's error on a failed turn
	Progress *CloudProgress `json:"progress,omitempty"` // the dispatched agent's, on a changed read
	FP       string         `json:"fp,omitempty"`       // fingerprint of reply and progress, for changed=
	// MessageID is the task message's id when it was asked for by the id a
	// new session answered with before its task went out (see CloudItem.Connecting).
	MessageID  string `json:"message_id,omitempty"`
	Connecting int64  `json:"connecting,omitempty"` // the task waits for the agent to connect, since (unix ms)
}

// CloudSent answers a send or a new session.
type CloudSent struct {
	Account   string `json:"account"`
	Session   string `json:"session"`
	MessageID string `json:"message_id"`
	TokenID   string `json:"token_id,omitempty"`
	Warning   string `json:"warning,omitempty"`
	CloudReply
}

// CloudStopped answers a stop.
type CloudStopped struct {
	OK          bool `json:"ok"`
	Unsupported bool `json:"unsupported,omitempty"`
}

// CloudReconnectReq re-sends a session's connection prompt: an agent, or an account and a session.
type CloudReconnectReq struct {
	Gateway string `json:"gw,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Account string `json:"account,omitempty"`
	Session string `json:"session,omitempty"`
}

// CloudReconnected answers a reconnect. TaskID is the stand-in of the
// resume message that goes out once the token connects, "" with nothing pending.
type CloudReconnected struct {
	Account     string `json:"account"`
	Session     string `json:"session"`
	MessageID   string `json:"message_id"` // the connection prompt
	TaskID      string `json:"task_id,omitempty"`
	ResumeOf    string `json:"resume_of,omitempty"` // the message the resume names
	ResumeTitle string `json:"resume_title,omitempty"`
	TokenID     string `json:"token_id"`
	Reissued    bool   `json:"reissued,omitempty"` // the old token was gone, TokenID is a new one
	Waiting     bool   `json:"waiting,omitempty"`  // a reconnect already waited; nothing was posted
	// Answered is the pending messages an upstream read showed answered; no resume for them
	Answered []string `json:"answered,omitempty"`
}

// Line says in one line what the reconnect did.
func (r CloudReconnected) Line() string {
	resume := r.ResumeOf
	if r.ResumeTitle != "" {
		resume += " 「" + r.ResumeTitle + "」"
	}
	if r.Waiting {
		return "上一次的连接提示 " + r.MessageID + " 还在等令牌 " + r.TokenID + " 连上, 没有再发; 连上后接着做 " + firstNonEmpty(resume, r.TaskID)
	}
	tok := "原令牌 " + r.TokenID
	if r.Reissued {
		tok = "原令牌已失效, 新颁 " + r.TokenID
	}
	out := "重发了连接提示 " + r.MessageID + " (" + tok + ")"
	if r.TaskID == "" && len(r.Answered) > 0 {
		return out + "; 上游显示 " + strings.Join(r.Answered, " ") + " 已回复, 不接着做, 只重发了连接提示"
	}
	if r.TaskID == "" {
		return out + "; 没有待回的消息, 只重发了连接提示"
	}
	return out + "; 令牌连上后接着做 " + resume + " (跟踪 " + r.TaskID + ")"
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// CloudWaitReq waits for sent messages of the caller to settle; no ids means all of them.
type CloudWaitReq struct {
	IDs  []string `json:"ids,omitempty"`
	Wait int      `json:"wait,omitempty"`
}

// CloudStep is one item of a cloud agent's hxoa plan.
type CloudStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status,omitempty"` // start, done or blocked
}

// CloudProgress is what the cloud agent did through hxoa with the token it got.
type CloudProgress struct {
	Plan    []CloudStep `json:"plan,omitempty"`
	Current string      `json:"current,omitempty"` // the started item
	LastOp  string      `json:"last_op,omitempty"`
	LastAt  int64       `json:"last_at,omitempty"` // unix ms
	Stalled bool        `json:"stalled,omitempty"`
	// AutoReconnects counts prompts hxoad re-sent on its own after the agent went quiet
	AutoReconnects int `json:"auto_reconnects,omitempty"`
	// Corrections counts poteto-mode corrections hxoad sent after a turn stopped at an error
	Corrections int `json:"corrections,omitempty"`
}

// CloudItem is one sent message hxoad follows for its sender.
type CloudItem struct {
	MessageID string         `json:"message_id"`
	Gateway   string         `json:"gw"`
	Account   string         `json:"account"`
	Session   string         `json:"session"`
	Agent     string         `json:"agent,omitempty"`
	State     string         `json:"state"` // pending, replied, failed or expired
	At        int64          `json:"at"`    // unix ms
	SettledAt int64          `json:"settled_at,omitempty"`
	Reply     string         `json:"reply,omitempty"` // the reply's start
	Error     string         `json:"error,omitempty"`
	TokenID   string         `json:"token_id,omitempty"`
	Progress  *CloudProgress `json:"progress,omitempty"`
	Unmatched bool           `json:"unmatched,omitempty"` // pending, though an assistant message follows it (claimed by an earlier send)
	Children  []CloudChild   `json:"children,omitempty"`  // agents the dispatched agent dispatched in turn
	// Connecting is set while a new session's task waits for its agent to
	// connect with the minted token (since, unix ms); MessageID is then a
	// stand-in id that keeps working once the task has gone out.
	Connecting int64 `json:"connecting,omitempty"`
	// SettledBy says how a settled item settled when it was not its own reply
	// seen on the stream: answered, covered (by CoveredBy's reply) or forgotten
	SettledBy string `json:"settled_by,omitempty"`
	CoveredBy string `json:"covered_by,omitempty"`
	// Corrections counts corrections sent on it; Blocked is set when the
	// agent still gave up after the last one: a real blocker
	Corrections int    `json:"corrections,omitempty"`
	Blocked     string `json:"blocked,omitempty"`
}

// Settle reasons of CloudItem.SettledBy.
const (
	SettledAnswered  = "answered"  // an upstream read showed the reply the event stream missed
	SettledCovered   = "covered"   // a later message of the sender in the session was answered
	SettledForgotten = "forgotten" // the sender gave up on it with hxoa cloud forget
)

// SettledLine is the settle reason in words, "" for none.
func (it CloudItem) SettledLine() string {
	switch it.SettledBy {
	case SettledAnswered:
		return "已结清: 上游已回复"
	case SettledCovered:
		return "已覆盖: 被 " + it.CoveredBy + " 的回复覆盖"
	case SettledForgotten:
		return "手动 forget"
	}
	return ""
}

// CloudForgetReq settles one of the caller's followed messages by hand.
type CloudForgetReq struct {
	MessageID string `json:"message_id"`
}

// CloudChild is one agent a dispatched agent dispatched, in one line.
type CloudChild struct {
	Agent   string `json:"agent"`
	Session string `json:"session"` // account/session
	State   string `json:"state,omitempty"`
	Line    string `json:"line,omitempty"` // its progress
}

// CloudWaited answers a wait: the items asked for and whether all settled.
type CloudWaited struct {
	Items []CloudItem `json:"items"`
	Done  bool        `json:"done"`
}

// CloudAccount is one BotArk account as the event stream reports it.
type CloudAccount struct {
	ID         string       `json:"id"`
	Name       string       `json:"name,omitempty"`
	Platform   string       `json:"platform,omitempty"`
	Status     string       `json:"status,omitempty"`
	Locked     bool         `json:"locked,omitempty"` // locked for local use, remote sends refused
	Quota      []CloudMeter `json:"quota,omitempty"`
	QuotaError string       `json:"quota_error,omitempty"`
	QuotaAt    int64        `json:"quota_at,omitempty"` // unix seconds the quota was read; older than a minute while it is read again
}

// CloudMeter is one quota reading of an account.
type CloudMeter struct {
	ID      string  `json:"id"`
	Label   string  `json:"label"`
	Used    float64 `json:"used"`
	Limit   float64 `json:"limit"`
	Unit    string  `json:"unit"` // token, count or percent
	Percent int     `json:"percent"`
	ResetAt int64   `json:"reset_at,omitempty"` // unix seconds
}

// CloudDesync is the last time the event stream was found to have missed something.
type CloudDesync struct {
	At     int64  `json:"at"`
	Detail string `json:"detail"`
	Count  int    `json:"count"`
}

// CloudCache counts how reads were served.
type CloudCache struct {
	Hits       int64            `json:"hits"`
	Misses     int64            `json:"misses"`
	Shared     int64            `json:"shared"` // waited on another read's upstream call
	Upstream   map[string]int64 `json:"upstream"`
	Events     int64            `json:"events"`
	Reconnects int64            `json:"reconnects"`
	Sessions   int              `json:"sessions"`
}

// CloudHealth is a gateway's stream and accounts.
type CloudHealth struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Stream    string         `json:"stream"` // idle, connecting, up or down
	Since     int64          `json:"since,omitempty"`
	LastEvent int64          `json:"last_event,omitempty"`
	Version   string         `json:"version,omitempty"`
	Error     string         `json:"error,omitempty"`
	Silent    bool           `json:"silent,omitempty"` // no event for long while replies are pending
	Desync    *CloudDesync   `json:"desync,omitempty"`
	Accounts  []CloudAccount `json:"accounts,omitempty"`
	// OtherAccounts counts the gateway's accounts status leaves out: those
	// this token has not used, and those outside the allowed groups.
	OtherAccounts int        `json:"other_accounts,omitempty"`
	Cache         CloudCache `json:"cache"`
}

// CloudStatus answers GET /v1/cloud/status.
type CloudStatus struct {
	Gateways []CloudHealth `json:"gateways"`
	Items    []CloudItem   `json:"items"`
}

// CloudWorkspace is a workspace a cloud agent can be given a token for.
type CloudWorkspace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mode string `json:"mode"` // what the minted token gets: ro or rw, exec, strict
	Home string `json:"home,omitempty"`
	Own  bool   `json:"own,omitempty"`
}

// Line is the plan with ✓ ▶ ✗ marks, then the last hxoa call and how long ago.
func (p CloudProgress) Line(now time.Time) string {
	var parts []string
	for _, st := range p.Plan {
		mark := "·"
		switch {
		case st.Status == "done":
			mark = "✓"
		case st.ID == p.Current || st.Status == "start":
			mark = "▶"
		case st.Status == "blocked":
			mark = "✗"
		}
		parts = append(parts, mark+st.ID+" "+st.Title)
	}
	out := strings.Join(parts, "  ")
	if p.LastAt > 0 {
		if out != "" {
			out += "; "
		}
		last := p.LastOp
		if last == "" {
			last = "-"
		}
		out += "最后 " + last + " (" + now.Sub(time.UnixMilli(p.LastAt)).Round(time.Second).String() + " 前)"
	}
	if p.Stalled {
		out += "; 可能卡住"
	}
	if p.AutoReconnects > 0 {
		out += "; 已自动重接 " + strconv.Itoa(p.AutoReconnects) + " 次"
	}
	if p.Corrections > 0 {
		out += "; 已纠正 " + strconv.Itoa(p.Corrections) + " 次"
	}
	return out
}
