package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// The agent wrapper maps every request and reply of a masked workspace here:
// JSON is mapped on decoded strings, never on raw bytes, so escaping and
// numbers cannot be hit; hashes and base64 data are left to their endpoint

// maskSkip are fields carrying content hashes (over the aliased content for a
// masked connection, see contentView) or base64 bytes
var maskSkip = map[string]bool{"version": true, "range_version": true, "current_version": true,
	"if_match": true, "range_match": true, "hash": true, "base": true, "data": true}

// maskQuerySkip are query values that are numbers or ids, never workspace text
var maskQuerySkip = map[string]bool{"start": true, "end": true, "depth": true, "max": true,
	"wait": true, "after": true, "kill": true, "all": true, "id": true, "origin": true}

// walkJSON rebuilds v with f applied to every string and object key outside maskSkip
func walkJSON(v any, f func(string) (string, error)) (any, error) {
	switch x := v.(type) {
	case string:
		return f(x)
	case []any:
		for i := range x {
			y, err := walkJSON(x[i], f)
			if err != nil {
				return nil, err
			}
			x[i] = y
		}
		return x, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if !maskSkip[k] {
				var err error
				if val, err = walkJSON(val, f); err != nil {
					return nil, err
				}
			}
			nk, err := f(k)
			if err != nil {
				return nil, err
			}
			out[nk] = val
		}
		return out, nil
	}
	return v, nil
}

func decodeAny(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

func encodeAny(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return b.Bytes()
}

// maskRaw are the fields of an op carrying new file content in alias form;
// they reach the endpoint as sent and are restored against the file there
var maskRaw = map[string]map[string]bool{
	"write": {"content": true},
	"patch": {"lines": true, "old": true, "new": true},
}

// maskFull are the fields of an op whose text leaves this machine for a
// cloud agent (BotArk): the task, a message, an A2A text part, a session
// title. They get the whole reverse mapping, natural aliases and strict
// connections included, so BotArk sees the real names; the connection
// prompt hxoad writes itself never passes through masking.
var maskFull = map[string]map[string]bool{
	"cloud-sessions": {"text": true, "title": true},
	"cloud-send":     {"text": true},
	"cloud-a2a":      {"text": true},
}

// maskPathKeys are fields naming a file or directory on this machine; they
// are resolved against the disk (maskSet.inPath)
var maskPathKeys = map[string]bool{"path": true, "from": true, "to": true, "dir": true}

// inbound is how one request maps what the AI sent: paths against the disk,
// free text by freeText, file content left for its endpoint
type inbound struct {
	m    *maskSet
	root string
	raw  map[string]bool
	full map[string]bool // fields mapped by maskSet.inbound, see maskFull
	// literal keeps free text as the AI wrote it: on a strict connection an
	// alias in a command, commit message or issue body never becomes the secret
	literal bool
}

func (in *inbound) text(s string) (string, error) {
	if in.literal {
		return s, nil
	}
	return in.m.freeText(s)
}
func (in *inbound) path(s string) (string, error) { return in.m.inPath(in.root, s) }

// walk maps v; key is the field v sits under ("" at the top)
func (in *inbound) walk(v any, key string) (any, error) {
	switch x := v.(type) {
	case string:
		switch {
		case in.raw[key]:
			return x, nil
		case in.full[key]:
			return in.m.inbound(x)
		case maskPathKeys[key]:
			return in.path(x)
		}
		return in.text(x)
	case []any:
		for i := range x {
			y, err := in.walk(x[i], key)
			if err != nil {
				return nil, err
			}
			x[i] = y
		}
		return x, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if !maskSkip[k] {
				var err error
				if val, err = in.walk(val, k); err != nil {
					return nil, err
				}
			}
			nk, err := in.text(k)
			if err != nil {
				return nil, err
			}
			out[nk] = val
		}
		return out, nil
	}
	return v, nil
}

// maskRequest maps the query and body of a masked request: path fields are
// resolved against the disk, new file content (write, patch) is left in alias
// form for its endpoint to restore, everything else is free text. Any string
// whose mapping is not exact is refused; op gh-attach is mapped by maskAttachBody
func maskRequest(c *reqCtx, r *http.Request, op string) error {
	m := c.mask
	// a natural alias in free text stays literal without a word to the AI
	in := &inbound{m: m, root: c.root, raw: maskRaw[op], full: maskFull[op], literal: c.strict}
	q := r.URL.Query()
	for k, vals := range q {
		if maskQuerySkip[k] {
			continue
		}
		for i, v := range vals {
			x, err := in.walk(v, k)
			if err != nil {
				return err
			}
			vals[i] = x.(string)
		}
	}
	r.URL.RawQuery = q.Encode()
	if r.Body == nil || r.Method == http.MethodGet {
		return nil
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return errf(proto.CodeTooLarge, "请求体读取失败: "+err.Error())
	}
	if op == "gh-attach" {
		if raw, err = m.maskAttachBody(raw, in); err != nil {
			return err
		}
	} else if v, derr := decodeAny(raw); derr == nil {
		v, err = in.walk(v, "")
		if err != nil {
			return err
		}
		raw = encodeAny(v)
	} else if m.aliasIn(raw) >= 0 {
		return errf(proto.CodeBadRequest, "请求体不是合法 JSON: "+derr.Error())
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	return nil
}

// maskAttachBody maps a gh attach request: what leaves the machine for GitHub
// (body, names, repo) stays in alias form as the AI wrote it, so a secret is never
// published; only files[].path and profile, which name files on this machine, are
// reverse-mapped. A string holding a real secret is refused; inline data is
// checked in attachFiles
func (m *maskSet) maskAttachBody(raw []byte, in *inbound) ([]byte, error) {
	v, err := decodeAny(raw)
	if err != nil {
		return nil, errf(proto.CodeBadRequest, "请求体不是合法 JSON: "+err.Error())
	}
	keep := func(s string) (string, error) {
		if k := m.secretIn([]byte(s)); k >= 0 {
			return "", maskDenied(k, "gh attach 的文字里有明文本身, 不能发到 GitHub")
		}
		return s, nil
	}
	top, ok := v.(map[string]any)
	if !ok {
		return nil, errf(proto.CodeBadRequest, "请求体必须是 JSON 对象")
	}
	out := make(map[string]any, len(top))
	for k, val := range top {
		var err error
		switch k {
		case "profile":
			val, err = walkJSON(val, in.text)
		case "files":
			list, _ := val.([]any)
			for i, f := range list {
				fm, ok := f.(map[string]any)
				if !ok {
					continue
				}
				nf := make(map[string]any, len(fm))
				for fk, fv := range fm {
					switch fk {
					case "data": // base64 bytes, checked decoded in attachFiles
					case "path":
						fv, err = walkJSON(fv, in.path)
					default:
						fv, err = walkJSON(fv, keep)
					}
					if err != nil {
						return nil, err
					}
					if _, err = keep(fk); err != nil {
						return nil, err
					}
					nf[fk] = fv
				}
				list[i] = nf
			}
			if list == nil {
				val, err = walkJSON(val, keep)
			}
		default:
			val, err = walkJSON(val, keep)
		}
		if err != nil {
			return nil, err
		}
		if _, err := keep(k); err != nil {
			return nil, err
		}
		out[k] = val
	}
	return encodeAny(out), nil
}

// outString maps one string bound for the AI. An alias already in the text
// stays as it is: it coexists with the secret's alias, and a write back
// restores both by position (see restore)
func (m *maskSet) outString(s string, _ map[int]bool) string {
	s = m.OutS(s)
	for _, c := range cutMarks {
		if strings.Contains(s, c.mark) {
			s = m.maskCuts(s, c)
		}
	}
	return s
}

// grepView shows each grep line masked before doGrep cuts it for length; a
// workspace without rules shows lines as they are
func (m *maskSet) grepView() grepView {
	if m == nil {
		return nil
	}
	return func(l string) (string, bool) { return m.OutS(l), true }
}

// cut is a mark left where text was shortened before it was masked: the
// text before it may end with a secret's first bytes, and with after the
// text after it may start with a secret's last bytes. min is the shortest
// piece hidden; a longer min keeps ordinary text next to a common mark as is
type cut struct {
	mark  string
	after bool
	min   int
}

var cutMarks = []cut{
	{cutMark, true, 2}, // capBuf drops the middle of a long stream
	{"…", false, 4},    // clip ends a shortened preview, log line or error with it
}

// maskCuts hides a secret cut in half at each c.mark in s
func (m *maskSet) maskCuts(s string, c cut) string {
	parts := strings.Split(s, c.mark)
	for i := range parts {
		b := []byte(parts[i])
		if i < len(parts)-1 {
			m.maskEnd(b, c.min)
		}
		if c.after && i > 0 {
			m.maskStart(b, c.min)
		}
		parts[i] = string(b)
	}
	return strings.Join(parts, c.mark)
}

// maskEnd aliases the longest piece of at least least bytes that b ends
// with and a secret starts with, for each rule
func (m *maskSet) maskEnd(b []byte, least int) {
	for k, sp := range m.out.from {
		sec, al, mode := sp.text, m.out.to[k], sp.mode
		for n := min(len(sec)-1, len(b)); n >= least; n-- {
			if mode.eq(b[len(b)-n:], sec[:n]) {
				mode.put(b[len(b)-n:], al[:n])
				break
			}
		}
	}
}

// maskStart is maskEnd for a piece that b starts with and a secret ends with
func (m *maskSet) maskStart(b []byte, least int) {
	for k, sp := range m.out.from {
		sec, al, mode := sp.text, m.out.to[k], sp.mode
		for n := min(len(sec)-1, len(b)); n >= least; n-- {
			if mode.eq(b[:n], sec[len(sec)-n:]) {
				mode.put(b[:n], al[len(al)-n:])
				break
			}
		}
	}
}

// maskRunEnd hides a secret's head at the end of a running job's output: the
// pipe was read up to wherever the command had written so far
func (m *maskSet) maskRunEnd(r *proto.ExecReply) {
	if m == nil || !r.Running {
		return
	}
	for _, p := range []*string{&r.Stdout, &r.Stderr} {
		b := []byte(m.OutS(*p))
		m.maskEnd(b, cutMarks[0].min)
		*p = string(b)
	}
}

func strayNote(map[int]bool) []string { return nil }

// mapReplyJSON maps a JSON reply; ok is false when it does not decode
func (m *maskSet) mapReplyJSON(raw []byte, stray map[int]bool) ([]byte, bool) {
	v, err := decodeAny(raw)
	if err != nil {
		return nil, false
	}
	v, _ = walkJSON(v, func(s string) (string, error) { return m.outString(s, stray), nil })
	return encodeAny(v), true
}

// maskWriter holds a reply until the handler is done and maps it on the way out
type maskWriter struct {
	w      http.ResponseWriter
	m      *maskSet
	status int
	buf    bytes.Buffer
	stream bool // the handler maps its own bytes (tar) and writes straight through
	sent   bool
	stray  map[int]bool
	extra  []string // notices to add, already in alias form
	strict bool     // strict connection: masking's own notices are dropped (strict.go)
}

func newMaskWriter(w http.ResponseWriter, m *maskSet) *maskWriter {
	return &maskWriter{w: w, m: m, stray: map[int]bool{}}
}

func (mw *maskWriter) Header() http.Header { return mw.w.Header() }

func (mw *maskWriter) WriteHeader(code int) {
	if mw.status == 0 {
		mw.status = code
	}
	if mw.stream && !mw.sent {
		mw.sendHeader()
	}
}

func (mw *maskWriter) Write(b []byte) (int, error) {
	if mw.status == 0 {
		mw.WriteHeader(200)
	}
	if mw.stream {
		return mw.w.Write(b)
	}
	return mw.buf.Write(b)
}

func (mw *maskWriter) Flush() {
	if f, ok := mw.w.(http.Flusher); ok && mw.stream {
		f.Flush()
	}
}

// streamed lets the handler write mapped bytes itself
func (mw *maskWriter) streamed() { mw.stream = true }

// note adds a notice about what masking left out, in plain wording that
// never names masking; a strict connection never gets them
func (mw *maskWriter) note(msg string) {
	if mw.strict {
		return
	}
	mw.extra = append(mw.extra, mw.m.outString(msg, nil))
}

func (mw *maskWriter) sendHeader() {
	mw.sent = true
	h := mw.w.Header()
	var notes []string
	if v := h.Get(proto.NoticeHeader); v != "" {
		raw, _ := base64.StdEncoding.DecodeString(v)
		json.Unmarshal(raw, &notes)
	}
	for i := range notes {
		notes[i] = mw.m.outString(notes[i], nil)
	}
	notes = append(append(notes, mw.extra...), strayNote(mw.stray)...)
	h.Del(proto.NoticeHeader)
	setNotices(mw.w, notes)
	h.Del("Content-Length")
	if mw.status == 0 {
		mw.status = 200
	}
	mw.w.WriteHeader(mw.status)
}

// finish maps the held reply and sends it; a JSON reply that does not decode
// and holds a secret is replaced by an error instead of being sent
func (mw *maskWriter) finish() {
	if mw.stream {
		if !mw.sent {
			mw.sendHeader()
		}
		return
	}
	body := mw.buf.Bytes()
	if strings.HasPrefix(mw.w.Header().Get("Content-Type"), "application/json") && len(body) > 0 {
		if out, ok := mw.m.mapReplyJSON(body, mw.stray); ok {
			body = out
		} else if mw.m.secretIn(body) >= 0 || jsonLeak(mw.m, body) {
			mw.status = http.StatusInternalServerError
			body = encodeAny(proto.Error{Error: strictInternal, Code: proto.CodeBadRequest})
		} else {
			body = mw.m.Out(body)
		}
	} else {
		body = mw.m.Out(body)
	}
	mw.sendHeader()
	mw.w.Write(body)
}

// jsonLeak checks for the JSON escaped form of any secret, in any casing for an icase rule
func jsonLeak(m *maskSet, body []byte) bool {
	for _, r := range m.rules {
		e, _ := json.Marshal(r.Secret)
		f := bytes.TrimSpace(encodeAny(r.Secret))
		mode := r.mode()
		if mode.index(body, e[1:len(e)-1]) >= 0 || mode.index(body, f[1:len(f)-1]) >= 0 {
			return true
		}
	}
	return false
}
