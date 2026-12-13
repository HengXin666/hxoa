package proto

// GHAttachReq uploads files as GitHub attachments with the web session of a
// browser on the hxoad machine. A file is read from the workspace (Path) or
// sent inline (Data, base64 in JSON).
type GHAttachReq struct {
	Repo        string       `json:"repo"`
	Issue       int          `json:"issue,omitempty"`
	Files       []AttachFile `json:"files"`
	Body        string       `json:"body,omitempty"` // post a comment; {{name}} becomes that image
	EditComment int64        `json:"edit_comment,omitempty"`
	Browser     string       `json:"browser,omitempty"` // auto, firefox, chrome, chromium, edge, brave
	Profile     string       `json:"profile,omitempty"` // profile dir or cookie file on the hxoad machine
}

type AttachFile struct {
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
	Data []byte `json:"data,omitempty"`
}

type GHAttachReply struct {
	OK      bool         `json:"ok"`
	Uploads []AttachLink `json:"uploads"`
	Browser string       `json:"browser"`
	Profile string       `json:"profile"`
	Login   string       `json:"login"`
	Comment string       `json:"comment_url,omitempty"`
	Missing []string     `json:"missing,omitempty"` // uploaded names the body has no {{name}} for
	// Error is set when some files went up but a later step failed.
	Error string `json:"error,omitempty"`
}

type AttachLink struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Markdown string `json:"markdown"`
}
