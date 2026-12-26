package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BileCig518/hxoa/internal/ghattach"
	"github.com/HengXin666/hxoa/internal/proto"
)

func TestAttachFilesStayInWorkspace(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "shot.png"), []byte("PNG"), 0o644)
	fs, err := attachFiles(root, nil, []proto.AttachFile{{Path: "shot.png"}, {Name: "inline.png", Data: []byte("X")}}, nil)
	if err != nil || len(fs) != 2 || fs[0].Name != "shot.png" || string(fs[0].Data) != "PNG" || fs[1].Name != "inline.png" {
		t.Fatalf("got %+v %v", fs, err)
	}
	if _, err := attachFiles(root, nil, []proto.AttachFile{{Path: "../etc/passwd"}}, nil); err == nil {
		t.Fatal("a path out of the workspace must be refused")
	}
	if _, err := attachFiles(root, nil, []proto.AttachFile{{Path: "missing.png"}}, nil); err == nil {
		t.Fatal("a missing file must be an error")
	}
}

func TestAttachFilesKeepTokenScope(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "docs"), 0o755)
	os.WriteFile(filepath.Join(root, "docs", "a.svg"), []byte("<svg/>"), 0o644)
	os.WriteFile(filepath.Join(root, "secret.png"), []byte("PNG"), 0o644)
	if _, err := attachFiles(root, []string{"docs"}, []proto.AttachFile{{Path: "docs/a.svg"}}, nil); err != nil {
		t.Fatalf("file in scope refused: %v", err)
	}
	if _, err := attachFiles(root, []string{"docs"}, []proto.AttachFile{{Path: "secret.png"}}, nil); err == nil {
		t.Fatal("file out of the token's paths must be refused")
	}
}

// A hidden owner/repo reaches GitHub in its real form, and the links come
// back in alias form
func TestAttachRestoresMaskedRepo(t *testing.T) {
	s, ws, tok := pstackWS(t, false)
	quiesce(t, s)
	if _, err := s.Store.SetMask([]MaskRule{{Secret: "BileCig518", Alias: "zukadow518", ICase: true}, {Secret: "hxoa", Alias: "qzwx", ICase: true}}); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(ws.Path, "shot.png"), []byte("PNG"), 0o644)
	var got ghattach.Options
	old := ghAttachRun
	ghAttachRun = func(_ context.Context, o ghattach.Options) (*ghattach.Result, error) {
		got = o
		return &ghattach.Result{Uploads: []ghattach.Upload{{Name: "shot.png", URL: "https://github.com/BileCig518/hxoa-assets/blob/abc/shot.png?raw=true"}}}, nil
	}
	defer func() { ghAttachRun = old }()
	code, body, _ := agentCall(t, s, tok, "/v1/gh/attach", `{"repo":"zukadow518/qzwx","issue":3,"body":"see {{shot.png}} in zukadow518/qzwx","files":[{"path":"shot.png"}]}`)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if !strings.EqualFold(got.Repo, "BileCig518/hxoa") { // icase rules: GitHub names ignore case
		t.Fatalf("gh got repo %q", got.Repo)
	}
	if got.Body != "see {{shot.png}} in zukadow518/qzwx" {
		t.Fatalf("the published body must stay in alias form: %q", got.Body)
	}
	var out proto.GHAttachReply
	json.Unmarshal([]byte(body), &out)
	if len(out.Uploads) != 1 || out.Uploads[0].URL != "https://github.com/ZukaDow518/qzwx-assets/blob/abc/shot.png?raw=true" ||
		!strings.Contains(out.Uploads[0].Markdown, "ZukaDow518/qzwx-assets") || strings.Contains(strings.ToLower(body), "bilecig518") {
		t.Fatalf("reply %s", body)
	}
}
