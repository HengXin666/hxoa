package server

import (
	"os"
	"path/filepath"
	"testing"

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
