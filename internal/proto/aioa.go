package proto

// AioaDispatch is one state of a message hxoad dispatched to a cloud agent,
// as HX-AIOA's global ledger takes it on hxoad's signed push (HX-AIOA
// docs/api/ledger-report.md, #2622): a push message of type "dispatch".
// AIOA keys the row by (connection, ID) and keeps the state with the latest
// At, so a retry or a replay changes nothing.
type AioaDispatch struct {
	Type   string `json:"type"`   // always "dispatch"
	At     int64  `json:"at"`     // when this state happened, unix ms
	Server string `json:"server"` // hxoad's version, as in the heartbeat
	// ID is the idempotency key: the dispatched task's message id (its
	// stand-in for a new session, which stays once the task is out); a
	// reconnect's resume reports under the id of the task it resumes.
	ID      string    `json:"id"`
	State   string    `json:"state"`          // AioaState*
	Text    string    `json:"text,omitempty"` // the task as sent, cut to AioaTextMax runes
	Agent   string    `json:"agent,omitempty"`
	Title   string    `json:"title,omitempty"`   // cut to AioaTitleMax runes
	Session string    `json:"session,omitempty"` // account/session upstream
	Repo    string    `json:"repo,omitempty"`    // owner/name of PR
	PR      int       `json:"pr,omitempty"`
	Step    *AioaStep `json:"step,omitempty"`
	Note    string    `json:"note,omitempty"` // why, for stalled and reconnected; cut to AioaNoteMax runes
}

// AioaStep is how far the agent's plan got.
type AioaStep struct {
	Done  int    `json:"done"`
	Total int    `json:"total"`
	Title string `json:"title,omitempty"`
}

// AioaReview is the owner's verdict on a reported row, handed back in the
// push's answer: {"reviews": [...]}.
type AioaReview struct {
	ID      string `json:"id"`
	Verdict string `json:"verdict"` // pass or reject
	Note    string `json:"note,omitempty"`
	At      int64  `json:"at,omitempty"`
}

// Limits of the ledger report.
const (
	AioaTextMax  = 2000
	AioaTitleMax = 80
	AioaNoteMax  = 200
)

// AioaDispatch states (ledger-report.md).
const (
	AioaStateSent        = "sent"        // the task's first message went out
	AioaStateConnected   = "connected"   // the agent connected, the task is out
	AioaStateProgress    = "progress"    // plan items move (with Step)
	AioaStateReplied     = "replied"     // the agent answered this turn
	AioaStateStalled     = "stalled"     // maybe stuck, or failed (with Note)
	AioaStateReconnected = "reconnected" // reconnected and going on
	AioaStatePR          = "pr"          // a pull request is open (with PR)
)

// AioaSyncView is the panel's view of the sync.
type AioaSyncView struct {
	Enabled bool   `json:"enabled"`
	Target  string `json:"target"`            // the registered push address the reports ride on; "" before AIOA registered
	Queued  int    `json:"queued"`            // reports waiting to go out
	LastOK  int64  `json:"last_ok,omitempty"` // last accepted push, unix ms
	LastTry int64  `json:"last_try,omitempty"`
	Error   string `json:"error,omitempty"` // the last push's failure, "" after a success
	Pushed  int64  `json:"pushed"`          // reports AIOA took since hxoad started
}

// AioaSyncSet switches the sync from the panel.
type AioaSyncSet struct {
	Enabled *bool `json:"enabled,omitempty"`
}
