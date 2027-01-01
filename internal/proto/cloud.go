package proto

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
}

// CloudSession is one session (BotArk project) of an account.
type CloudSession struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Status string `json:"status,omitempty"`
}

// CloudNewReq opens a session; Init is true when absent.
type CloudNewReq struct {
	Gateway   string `json:"gw,omitempty"`
	Agent     string `json:"agent,omitempty"`
	Account   string `json:"account,omitempty"`
	Title     string `json:"title,omitempty"`
	Workspace bool   `json:"workspace,omitempty"`
	Init      *bool  `json:"init,omitempty"`
	Text      string `json:"text,omitempty"`
	Wait      int    `json:"wait,omitempty"`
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
	Pending bool          `json:"pending"`
	Reply   *CloudMessage `json:"reply,omitempty"`
}

// CloudSent answers a send or a new session.
type CloudSent struct {
	Account   string `json:"account"`
	Session   string `json:"session"`
	MessageID string `json:"message_id"`
	TokenID   string `json:"token_id,omitempty"`
	CloudReply
}

// CloudStopped answers a stop.
type CloudStopped struct {
	OK          bool `json:"ok"`
	Unsupported bool `json:"unsupported,omitempty"`
}
