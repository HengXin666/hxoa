package proto

// A container copy (hxoa pull <dir>) reports to the host: the commands it
// ran (hxoa run) and, while hxoa sync --watch runs, a heartbeat with how
// many edits it has not pushed yet. Pull and push carry wsync types.

// CopyRunReq is POST /v1/ws/run: one command that ran in the copy.
type CopyRunReq struct {
	Origin string `json:"origin"`
	Cmd    string `json:"cmd"`
	Dir    string `json:"dir,omitempty"` // relative to the copy root
	Code   int    `json:"code"`
	MS     int64  `json:"ms"`
	Tail   string `json:"tail,omitempty"` // last lines of its output
}

// CopyBeat is POST /v1/ws/beat. Watch marks the beat of hxoa sync --watch,
// the only one whose silence the host reports.
type CopyBeat struct {
	Origin  string `json:"origin"`
	Dir     string `json:"dir"`
	Pending int    `json:"pending"`
	Watch   bool   `json:"watch,omitempty"`
}
