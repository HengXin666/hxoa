package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// On a strict connection grep searches what the AI sees: an alias finds the
// lines cat shows it on, the secret itself (or a piece of it) finds nothing
func TestStrictGrepAliasView(t *testing.T) {
	s, _, tok := strictWS(t)
	grep := func(req proto.GrepReq) string {
		t.Helper()
		b, _ := json.Marshal(req)
		code, body, h := strictCall(t, s, tok, false, "/v1/grep", string(b))
		noTrace(t, "grep "+req.Pattern, body, h)
		var r proto.TextReply
		if code != 200 || json.Unmarshal([]byte(body), &r) != nil {
			t.Fatalf("grep %q: %d %s", req.Pattern, code, body)
		}
		return r.Text
	}
	hit := "config.env:2:KEY=" + maskA1
	for _, req := range []proto.GrepReq{
		{Pattern: maskA1},
		{Pattern: maskA1, Fixed: true},
		{Pattern: strings.ToLower(maskA1), Icase: true},
		{Pattern: strings.ToLower(maskA1), Icase: true, Fixed: true},
		{Pattern: "KEY=" + maskA1[:8] + "0+$"},
		{Pattern: "^KEY=(" + maskA1 + "|nothing)"},
	} {
		if got := grep(req); !strings.Contains(got, hit) {
			t.Fatalf("grep %+v: %q", req, got)
		}
	}
	for _, req := range []proto.GrepReq{
		{Pattern: maskS1},
		{Pattern: maskS1, Fixed: true},
		{Pattern: "sk-live-123", Fixed: true},
		{Pattern: "SK-LIVE", Icase: true},
		{Pattern: "KEY=sk-.*"},
	} {
		if got := grep(req); got != "" {
			t.Fatalf("grep %+v finds the secret: %q", req, got)
		}
	}
	// lines without a secret, and a secret only in the path, are as before
	if got := grep(proto.GrepReq{Pattern: "B=2"}); got != "config.env:4:B=2\n" {
		t.Fatalf("plain grep: %q", got)
	}
	if got := grep(proto.GrepReq{Pattern: "hello", Fixed: true}); got != "keys/"+maskA1+".txt:1:hello\n" {
		t.Fatalf("secret in path: %q", got)
	}
}
