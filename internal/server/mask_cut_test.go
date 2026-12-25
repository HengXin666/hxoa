package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// noPiece fails when out holds the first or last n bytes of a secret: what is
// left of it when output is cut inside it
func noPiece(t *testing.T, what, out string, n int) {
	t.Helper()
	for _, sec := range []string{maskS1, maskS2} {
		if strings.Contains(out, sec[:n]) || strings.Contains(out, sec[len(sec)-n:]) {
			t.Fatalf("%s leaks a piece of a secret: %s", what, out)
		}
	}
}

// A line cut for length where a secret crosses the cut shows no piece of it,
// on a plain and on a strict connection
func TestGrepLongLineCutInSecret(t *testing.T) {
	for _, strict := range []bool{false, true} {
		s, ws, tok := maskWS(t)
		if strict {
			s, ws, tok = strictWS(t)
		}
		line := strings.Repeat("a", 295) + maskS1 + strings.Repeat("z", 40)
		os.WriteFile(filepath.Join(ws.Path, "long.txt"), []byte(line+"\n"+strings.Repeat("b", 400)+maskS1+"\n"), 0o644)
		_, body, _ := maskCall(t, s, tok, "/v1/grep", `{"pattern":"aaaa"}`)
		var r proto.TextReply
		json.Unmarshal([]byte(body), &r)
		if !strings.HasPrefix(r.Text, "long.txt:1:aaaa") {
			t.Fatalf("strict=%v grep: %s", strict, body)
		}
		noPiece(t, "grep", r.Text, 5)
		if strict {
			// the secret past the cut is no match for itself either
			_, body, _ = maskCall(t, s, tok, "/v1/grep", `{"pattern":"`+maskS1+`","fixed":true}`)
			json.Unmarshal([]byte(body), &r)
			if r.Text != "" {
				t.Fatalf("strict grep finds the secret past the cut: %s", body)
			}
		}
	}
}

// clip ends a cut with …; the secret's head before it is hidden too
func TestMaskClipEllipsis(t *testing.T) {
	m := mustMask(t, MaskRule{Secret: maskS1, Alias: maskA1})
	s := "fail: echo " + maskS1[:11] + "…"
	if got := m.outString(s, map[int]bool{}); strings.Contains(got, maskS1[:5]) || len(got) != len(s) {
		t.Fatalf("clip: %q", got)
	}
	// a notice carries the same cut
	w := httptest.NewRecorder()
	mw := newMaskWriter(w, m)
	setNotices(mw, []string{"同步失败: " + maskS1[:9] + "…"})
	mw.finish()
	raw, _ := base64.StdEncoding.DecodeString(w.Header().Get(proto.NoticeHeader))
	if strings.Contains(string(raw), maskS1[:5]) {
		t.Fatalf("notice: %s", raw)
	}
}

// A running job's output ends where the pipe was last read, maybe inside a secret
func TestJobRunningCutInSecret(t *testing.T) {
	s, ws, tok := maskWS(t)
	os.WriteFile(filepath.Join(ws.Path, "part.txt"), []byte("x "+maskS1[:12]), 0o644)
	_, body, _ := maskCall(t, s, tok, "/v1/exec", `{"cmd":"cat part.txt; sleep 30","bg":true}`)
	var er proto.ExecReply
	json.Unmarshal([]byte(body), &er)
	defer agentCall(t, s, tok, "/v1/job?id="+er.Job+"&kill=1", "")
	_, body, _ = maskCall(t, s, tok, "/v1/job?id="+er.Job+"&wait=2", "")
	json.Unmarshal([]byte(body), &er)
	if !er.Running || !strings.HasPrefix(er.Stdout, "x ") {
		t.Fatalf("job: %s", body)
	}
	noPiece(t, "running job", er.Stdout, 5)
}
