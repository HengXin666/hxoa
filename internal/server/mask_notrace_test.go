package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BileCig518/hxoa/internal/proto"
	"github.com/BileCig518/hxoa/internal/wsync"
)

// hasMaskWord says text names masking (strictWords) or carries a rule number
func hasMaskWord(text string) bool {
	low := strings.ToLower(text)
	for _, wd := range strictWords {
		if strings.Contains(low, strings.ToLower(wd)) {
			return true
		}
	}
	return strings.Contains(text, "#1") || strings.Contains(text, "#2")
}

// opsNote says the owner's op list has an entry whose note holds want
func opsNote(s *Server, want string) bool {
	for _, e := range s.ops.list() {
		if strings.Contains(e.Note, want) {
			return true
		}
	}
	return false
}

// Every masking scenario on a connection that is not strict: no reply byte
// (body, headers, notices) names masking or a rule, refusals read like any
// permission problem, and the owner's op list keeps the real reason
func TestPlainNoTrace(t *testing.T) {
	s, ws, tok := maskWS(t)
	on := true
	if _, err := s.Store.PatchWorkspace(ws.ID, WorkspacePatch{Exec: &on}); err != nil {
		t.Fatal(err)
	}
	// a natural alias, which used to earn a notice on free text
	os.WriteFile(filepath.Join(ws.Path, "notes.txt"), []byte("see "+maskA1+"\n"), 0o644)
	if _, err := s.Store.SetMask(s.Store.MaskRules()); err != nil {
		t.Fatal(err)
	}
	m, _ := s.Store.MaskSet()
	v := proto.Hash(m.Out([]byte(maskConfig)))
	patch, _ := json.Marshal(proto.PatchReq{Path: "config.env", IfMatch: v, Edits: []proto.Edit{{Op: "replace", Old: "KEY=" + maskA1 + "\n", New: ""}}})
	secretWrite, _ := json.Marshal(proto.WriteReq{Path: "x.txt", Content: maskS1, IfMatch: "new"})
	attach, _ := json.Marshal(proto.GHAttachReq{Repo: "o/r", Files: []proto.AttachFile{{Name: "a.png", Data: []byte("x" + maskS1)}}})
	attachBin, _ := json.Marshal(proto.GHAttachReq{Repo: "o/r", Files: []proto.AttachFile{{Path: "bin.dat"}}})
	cases := []struct {
		path, body string
		want       string // the plain refusal, "" when the call is not refused
	}{
		{"/v1/patch", string(patch), strictWriteOff},
		{"/v1/write", `{"path":"config.env","content":"gone\n","if_match":"*"}`, strictWriteOff},
		{"/v1/rm", `{"path":"config.env","if_match":"*"}`, strictWriteOff},
		{"/v1/write", string(secretWrite), strictWriteOff},
		{"/v1/mv", `{"from":"keys/` + maskS1 + `.txt","to":"k.txt"}`, strictWriteOff},
		{"/v1/exec", execBody("echo " + maskS1), plainExecDenied},
		{"/v1/grep", `{"pattern":"` + maskS1 + `","fixed":true}`, plainDenied},
		{"/v1/gh/attach", string(attach), plainAttachOff},
		{"/v1/gh/attach", string(attachBin), plainAttachOff},
		{"/v1/exec", execBody("cat notes.txt; echo " + maskA1), ""},
		{"/v1/grep", `{"pattern":"` + maskA1 + `","fixed":true}`, ""},
		{"/v1/read?path=config.env", "", ""},
		{"/v1/ls?path=keys", "", ""},
		{"/v1/hello", "", ""},
	}
	for i, c := range cases {
		code, body, h := strictCall(t, s, tok, false, c.path, c.body)
		noTrace(t, c.path, body, h)
		if c.want == "" {
			if code != 200 {
				t.Fatalf("case %d %s: %d %s", i, c.path, code, body)
			}
			continue
		}
		var e proto.Error
		json.Unmarshal([]byte(body), &e)
		if code != 403 || e.Code != proto.CodeDenied || e.Error != c.want {
			t.Fatalf("case %d %s: want %q, got %d %s", i, c.path, c.want, code, body)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "config.env")); string(b) != maskConfig {
		t.Fatalf("a refused write touched the file: %q", b)
	}
	// tar skips the binary; the next call only hears that it was skipped
	if code, _, h := strictCall(t, s, tok, false, "/v1/tar?path=", ""); code != 200 {
		t.Fatalf("tar: %d", code)
	} else {
		noTrace(t, "tar", "", h)
	}
	_, body, h := strictCall(t, s, tok, false, "/v1/hello", "")
	noTrace(t, "hello after tar", body, h)
	if !strings.Contains(decodedNotices(h), "bin.dat") {
		t.Fatalf("tar skip not mentioned: %v", h)
	}
	// container copy: pull skips plainly, a dropping push is refused plainly
	_, body, h = strictCall(t, s, tok, false, "/v1/ws/pull?origin="+testCopy, "")
	noTrace(t, "pull", body, h)
	var pr wsync.PullReply
	json.Unmarshal([]byte(body), &pr)
	got := ""
	for _, o := range pr.Ops {
		if o.Path == "config.env" {
			got = string(o.Data)
		}
	}
	drop := strings.Replace(got, "KEY="+maskA1+"\n", "", 1)
	_, body, h = strictCall(t, s, tok, false, "/v1/ws/push", pushBody(writeOp("config.env", sha(got), drop)))
	noTrace(t, "push", body, h)
	if r := pushed(t, body); len(r) != 1 || r[0].Status != wsync.Refused || r[0].Error != strictWriteOff {
		t.Fatalf("dropping push: %s", body)
	}
	if !opsNote(s, "脱敏规则 #1") || !opsNote(s, "二进制文件里有脱敏明文") {
		t.Fatal("the op list lost the real reason")
	}
}

func decodedNotices(h http.Header) string {
	var notes []string
	for _, v := range h.Values(proto.NoticeHeader) {
		var n []string
		raw, _ := base64.StdEncoding.DecodeString(v)
		json.Unmarshal(raw, &n)
		notes = append(notes, n...)
	}
	return strings.Join(notes, "\n")
}
