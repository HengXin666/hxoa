package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Watch takes polling off the receiver (HX-AIOA #1407): it hands hxoad a
// BotArk messages URL and a signed webhook, hxoad polls the URL and calls
// the webhook only when the conversation changes (or once after a quiet
// spell), signed the way BotArk's gateway signs its own callbacks. State,
// tokens and secrets included, lives in watches.json (0600) next to the
// store, so a restart resumes the watches. Nothing here logs a token, a
// secret or a URL.

const (
	watchFile     = "watches.json"
	watchTimeout  = 10 * time.Second
	watchEveryDef = 10
	watchEveryMin = 5
	watchEveryMax = 60
	watchQuietDef = 120
	// watchMergeDef / watchMergeMax (HX-AIOA #23241): after a callback the
	// next one for the same watch waits at least this long, so changes that
	// land within the window reach the receiver as one callback carrying the
	// latest messages, and the receiver's Durable Object gets quiet spells
	// long enough to sleep. The first change after a quiet spell still goes
	// at once; lost and the receiver's stop are never held.
	watchMergeDef = 10
	watchMergeMax = 10
	// watchProgressMerge (HX-AIOA #23111): a change that only moves tool
	// calls (no new message, status, error or attachment) waits this long
	// after the last callback; it only refreshes the turn card's live line
	watchProgressMerge = 60
	watchMaxSpan       = 6 * time.Hour
	watchMaxFails      = 5
	watchIDMax         = 200
	watchSecretMin     = 16
	watchBodyMax       = 8 << 20
	watchHookRespMx    = 64 << 10
	// watchCarryMax caps the messages a callback carries (HX-AIOA #1427):
	// a bigger page is left out and the receiver fetches it itself.
	watchCarryMax = 1 << 20
)

type WatchHook struct {
	URL    string `json:"url"`
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

// WatchSpec is what PUT /v1/admin/watch carries. Quiet is a pointer so a
// missing quiet_s (default 120) differs from 0 (off).
type WatchSpec struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Token string `json:"token"`
	Every int    `json:"every_s"`
	Quiet *int   `json:"quiet_s"`
	// Merge is merge_s: nil means the default 10, 0 sends every change at once.
	Merge *int            `json:"merge_s,omitempty"`
	Until int64           `json:"until"` // unix ms
	Hook  WatchHook       `json:"hook"`
	Body  json.RawMessage `json:"body,omitempty"`
}

// watchEntry is one watch with its polling state; the exported fields are
// what watches.json keeps.
type watchEntry struct {
	Spec       WatchSpec `json:"spec"`
	LastFP     string    `json:"last_fp,omitempty"`
	LastMile   string    `json:"last_mile,omitempty"`   // fingerprint without tool calls
	Progress   bool      `json:"progress,omitempty"`    // what is pending only moved tool calls
	LastChange int64     `json:"last_change,omitempty"` // unix ms of the last fingerprint change (or first poll)
	QuietSent  bool      `json:"quiet_sent,omitempty"`
	Pending    bool      `json:"pending,omitempty"`
	LastSent   int64     `json:"last_sent,omitempty"` // unix ms of the last delivered callback
	Fails      int       `json:"fails,omitempty"`
	LastPoll   int64     `json:"last_poll,omitempty"` // unix ms

	busy     bool
	nextPoll time.Time
}

type turnWatch struct {
	once sync.Once
	// tickEvery is the scheduler's tick and unit scales every_s / quiet_s;
	// both are 1s in production and set small by tests before start.
	tickEvery time.Duration
	unit      time.Duration
	client    *http.Client
	path      string

	mu sync.Mutex
	m  map[string]*watchEntry
}

// startWatch loads watches.json and starts the scheduler once.
func (s *Server) startWatch() {
	s.turns.once.Do(func() {
		w := &s.turns
		if w.tickEvery <= 0 {
			w.tickEvery = time.Second
		}
		if w.unit <= 0 {
			w.unit = time.Second
		}
		if w.client == nil {
			w.client = &http.Client{Timeout: watchTimeout}
		}
		w.path = filepath.Join(s.Store.DataDir(), watchFile)
		w.m = map[string]*watchEntry{}
		w.load()
		go w.loop()
	})
}

func (w *turnWatch) loop() {
	t := time.NewTicker(w.tickEvery)
	defer t.Stop()
	for range t.C {
		w.tick(time.Now())
	}
}

func (w *turnWatch) load() {
	raw, err := os.ReadFile(w.path)
	if err != nil {
		return
	}
	var f struct {
		Watches []*watchEntry `json:"watches"`
	}
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	for _, e := range f.Watches {
		if e != nil && e.Spec.ID != "" {
			w.m[e.Spec.ID] = e
		}
	}
}

// saveLocked writes watches.json atomically with mode 0600.
func (w *turnWatch) saveLocked() error {
	f := struct {
		Watches []*watchEntry `json:"watches"`
	}{Watches: []*watchEntry{}}
	for _, e := range w.m {
		f.Watches = append(f.Watches, e)
	}
	sort.Slice(f.Watches, func(i, j int) bool { return f.Watches[i].Spec.ID < f.Watches[j].Spec.ID })
	raw, _ := json.MarshalIndent(f, "", "  ")
	tmp := w.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	os.Chmod(tmp, 0o600) // WriteFile keeps the mode of a file left over
	return os.Rename(tmp, w.path)
}

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// normalize checks a spec and fills the defaults.
func (sp *WatchSpec) normalize(now time.Time) error {
	if n := len(sp.ID); n < 1 || n > watchIDMax {
		return errors.New("id 要 1 到 200 个字符")
	}
	if !httpURL(sp.URL) {
		return errors.New("url 要是绝对 http(s) 地址")
	}
	if !httpURL(sp.Hook.URL) {
		return errors.New("hook.url 要是绝对 http(s) 地址")
	}
	if len(sp.Hook.Secret) < watchSecretMin {
		return errors.New("hook.secret 至少 16 个字符")
	}
	nowMs := now.UnixMilli()
	if sp.Until <= nowMs {
		return errors.New("until 要是将来的 unix 毫秒")
	}
	if max := now.Add(watchMaxSpan).UnixMilli(); sp.Until > max {
		sp.Until = max
	}
	switch {
	case sp.Every == 0:
		sp.Every = watchEveryDef
	case sp.Every < watchEveryMin:
		sp.Every = watchEveryMin
	case sp.Every > watchEveryMax:
		sp.Every = watchEveryMax
	}
	q := watchQuietDef
	if sp.Quiet != nil {
		q = *sp.Quiet
	}
	if q < 0 {
		return errors.New("quiet_s 不能是负数")
	}
	sp.Quiet = &q
	m := watchMergeDef
	if sp.Merge != nil {
		m = *sp.Merge
	}
	if m < 0 {
		return errors.New("merge_s 不能是负数")
	}
	if m > watchMergeMax {
		m = watchMergeMax
	}
	sp.Merge = &m
	if len(bytes.TrimSpace(sp.Body)) == 0 {
		sp.Body = json.RawMessage(`{}`)
	}
	var obj map[string]any
	if err := json.Unmarshal(sp.Body, &obj); err != nil || obj == nil {
		return errors.New("body 要是 JSON 对象")
	}
	return nil
}

func (w *turnWatch) put(sp WatchSpec, now time.Time) (WatchSpec, error) {
	if err := sp.normalize(now); err != nil {
		return sp, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.m[sp.ID] = &watchEntry{Spec: sp}
	return sp, w.saveLocked()
}

func (w *turnWatch) del(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.m[id]; !ok {
		return nil
	}
	delete(w.m, id)
	return w.saveLocked()
}

// WatchPublic is what GET shows: no token, secret or URL.
type WatchPublic struct {
	ID       string `json:"id"`
	Until    int64  `json:"until"`
	LastPoll int64  `json:"last_poll"`
	Fails    int    `json:"fails"`
}

func (w *turnWatch) list() []WatchPublic {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := []WatchPublic{}
	for _, e := range w.m {
		out = append(out, WatchPublic{ID: e.Spec.ID, Until: e.Spec.Until, LastPoll: e.LastPoll, Fails: e.Fails})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// tick runs every due watch, each on its own goroutine, and returns when
// they are all done.
func (w *turnWatch) tick(now time.Time) {
	w.mu.Lock()
	var due []*watchEntry
	changed := false
	for id, e := range w.m {
		if now.UnixMilli() >= e.Spec.Until {
			delete(w.m, id)
			changed = true
			continue
		}
		if e.busy || now.Before(e.nextPoll) {
			continue
		}
		e.busy = true
		e.nextPoll = now.Add(time.Duration(e.Spec.Every) * w.unit)
		due = append(due, e)
	}
	if changed {
		w.saveLocked()
	}
	w.mu.Unlock()
	var wg sync.WaitGroup
	for _, e := range due {
		wg.Add(1)
		go func(e *watchEntry) {
			defer wg.Done()
			w.step(e, now)
		}(e)
	}
	wg.Wait()
}

// mergeDue is when the next callback may go: the last one plus merge_s, or
// plus watchProgressMerge when what is pending only moved tool calls.
func (w *turnWatch) mergeDue(e *watchEntry) time.Time {
	m := watchMergeDef
	if e.Spec.Merge != nil {
		m = *e.Spec.Merge
	}
	if e.LastSent == 0 || m <= 0 {
		return time.Time{}
	}
	if e.Progress && m < watchProgressMerge {
		m = watchProgressMerge
	}
	return time.UnixMilli(e.LastSent).Add(time.Duration(m) * w.unit)
}

// step polls one watch and sends a callback when one is due.
func (w *turnWatch) step(e *watchEntry, now time.Time) {
	w.mu.Lock()
	sp := e.Spec
	w.mu.Unlock()
	fp, mile, msgs, perr := w.poll(sp)

	w.mu.Lock()
	if w.m[sp.ID] != e { // deleted or replaced meanwhile
		w.mu.Unlock()
		return
	}
	e.busy = false
	e.LastPoll = now.UnixMilli()
	dirty := false
	lost := false
	if perr != nil {
		e.Fails++
		dirty = true
		lost = e.Fails >= watchMaxFails
	} else {
		if e.Fails != 0 {
			e.Fails, dirty = 0, true
		}
		switch {
		case e.LastFP == "": // first look only records
			e.LastFP, e.LastMile, e.LastChange, e.QuietSent, dirty = fp, mile, now.UnixMilli(), false, true
		case fp != e.LastFP:
			e.Progress = mile == e.LastMile && (!e.Pending || e.Progress)
			e.LastFP, e.LastMile, e.LastChange, e.QuietSent, e.Pending, dirty = fp, mile, now.UnixMilli(), false, true, true
		case *sp.Quiet > 0 && !e.QuietSent && now.Sub(time.UnixMilli(e.LastChange)) >= time.Duration(*sp.Quiet)*w.unit:
			e.QuietSent, e.Pending, e.Progress, dirty = true, true, false, true
		}
	}
	send := e.Pending || lost
	if send && !lost {
		// merge window (HX-AIOA #23241): hold until it ends; the poll at or
		// after that sends the newest messages, so nothing is lost or reordered
		if due := w.mergeDue(e); now.Before(due) {
			send = false
			if e.nextPoll.After(due) {
				e.nextPoll = due
			}
		}
	}
	if lost {
		delete(w.m, sp.ID) // one lost callback whatever it answers
		dirty = true
	}
	if dirty {
		w.saveLocked()
	}
	w.mu.Unlock()
	if !send {
		return
	}

	if lost {
		msgs = nil
	}
	stop, cerr := w.callback(sp, lost, msgs)
	if lost {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m[sp.ID] != e {
		return
	}
	if cerr != nil { // stays pending, the next poll tries again
		return
	}
	e.Pending, e.Progress = false, false
	e.LastSent = now.UnixMilli()
	if stop {
		delete(w.m, sp.ID)
	}
	w.saveLocked()
}

// poll GETs the messages and returns their fingerprints and the messages
// array as polled, which the callback carries (HX-AIOA #1427).
func (w *turnWatch) poll(sp WatchSpec) (string, string, json.RawMessage, error) {
	req, err := http.NewRequest("GET", sp.URL, nil)
	if err != nil {
		return "", "", nil, errors.New("bad url")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", ServerVersion)
	if sp.Token != "" {
		req.Header.Set("Authorization", "Bearer "+sp.Token)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return "", "", nil, errors.New("poll failed") // the error text carries the URL
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", "", nil, errors.New("poll status " + strconv.Itoa(resp.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, watchBodyMax))
	if err != nil {
		return "", "", nil, errors.New("poll read failed")
	}
	fp, msgs, err := watchFingerprint(raw)
	if err != nil {
		return "", "", nil, err
	}
	return fp, mileFingerprint(msgs), msgs, nil
}

// watchFingerprint hashes what marks a turn's progress in each message: id,
// role, jobStatus, whether error is set, each tool call's name and status,
// and the media + artifacts count. Text is left out so streaming does not
// count as a change.
func watchFingerprint(raw []byte) (string, json.RawMessage, error) {
	arr := json.RawMessage(raw)
	var msgs []map[string]any
	if err := json.Unmarshal(raw, &msgs); err != nil {
		var obj struct {
			Messages json.RawMessage `json:"messages"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil || json.Unmarshal(obj.Messages, &msgs) != nil || msgs == nil {
			return "", nil, errors.New("no messages array")
		}
		arr = obj.Messages
	}
	h := sha256.New()
	for _, m := range msgs {
		fmt.Fprintf(h, "%s\x1f%s\x1f%s\x1f%t\x1f", scalar(m["id"]), scalar(m["role"]), scalar(m["jobStatus"]), nonEmpty(m["error"]))
		if tcs, ok := m["toolCalls"].([]any); ok {
			for _, tc := range tcs {
				t, _ := tc.(map[string]any)
				fmt.Fprintf(h, "%s:%s,", scalar(t["name"]), scalar(t["status"]))
			}
		}
		n := 0
		if a, ok := m["media"].([]any); ok {
			n += len(a)
		}
		if a, ok := m["artifacts"].([]any); ok {
			n += len(a)
		}
		fmt.Fprintf(h, "\x1f%d\x1e", n)
	}
	return hex.EncodeToString(h.Sum(nil)), arr, nil
}

func scalar(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

func nonEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return true
	}
}

// WatchSign is X-Webhook-Signature for a body sent at unix second ts: the
// same scheme as BotArk's gateway callbacks.
func WatchSign(secret, ts string, raw []byte) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(ts))
	h.Write([]byte("."))
	h.Write(raw)
	return "sha256=" + hex.EncodeToString(h.Sum(nil))
}

func randUUID() string {
	b := randHex(16)
	return b[0:8] + "-" + b[8:12] + "-4" + b[13:16] + "-" + "8" + b[17:20] + "-" + b[20:32]
}

// callback POSTs the signed body; stop is the receiver's "watching": false.
// msgs is the messages array this poll got; it rides along as "messages"
// so the receiver need not fetch the conversation again (HX-AIOA #1427),
// unless it is over watchCarryMax.
func (w *turnWatch) callback(sp WatchSpec, lost bool, msgs json.RawMessage) (stop bool, err error) {
	body := map[string]any{}
	json.Unmarshal(sp.Body, &body)
	now := time.Now().Unix()
	body["id"] = randUUID()
	body["createdAt"] = now
	body["via"] = "hxoad"
	if lost {
		body["watch"] = "lost"
	} else if len(msgs) > 0 && len(msgs) <= watchCarryMax {
		body["messages"] = msgs
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return false, err
	}
	ts := strconv.FormatInt(now, 10)
	req, err := http.NewRequest("POST", sp.Hook.URL, bytes.NewReader(raw))
	if err != nil {
		return false, errors.New("bad hook url")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ServerVersion)
	req.Header.Set("X-Webhook-Id", sp.Hook.ID)
	req.Header.Set("X-Webhook-Timestamp", ts)
	req.Header.Set("X-Webhook-Delivery", randUUID())
	req.Header.Set("X-Webhook-Signature", WatchSign(sp.Hook.Secret, ts, raw))
	resp, err := w.client.Do(req)
	if err != nil {
		return false, errors.New("hook unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return false, errors.New("hook status " + strconv.Itoa(resp.StatusCode))
	}
	var out struct {
		Watching *bool `json:"watching"`
	}
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, watchHookRespMx))
	if json.Unmarshal(rb, &out) == nil && out.Watching != nil && !*out.Watching {
		return true, nil
	}
	return false, nil
}

// watchRoutes: PUT / GET /api/watch and DELETE /api/watch/{id}, reachable
// remotely as /v1/admin/watch with an admin token.
func (s *Server) watchRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/watch", func(w http.ResponseWriter, r *http.Request) {
		s.startWatch()
		var in WatchSpec
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "body 要是 JSON"})
			return
		}
		sp, err := s.turns.put(in, time.Now())
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "watch", Target: sp.ID, OK: true})
		writeJSON(w, 200, map[string]any{"ok": true, "watch": map[string]any{"id": sp.ID, "until": sp.Until}})
	})
	mux.HandleFunc("GET /api/watch", func(w http.ResponseWriter, r *http.Request) {
		s.startWatch()
		writeJSON(w, 200, map[string]any{"ok": true, "watches": s.turns.list(), "nudge": s.nudges.snapshot()})
	})
	mux.HandleFunc("DELETE /api/watch/{id...}", func(w http.ResponseWriter, r *http.Request) {
		s.startWatch()
		id := r.PathValue("id")
		if err := s.turns.del(id); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": "保存失败"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
}
