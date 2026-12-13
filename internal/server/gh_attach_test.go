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
	fs, err := attachFiles(root, []proto.AttachFile{{Path: "shot.png"}, {Name: "inline.png", Data: []byte("X")}})
	if err != nil || len(fs) != 2 || fs[0].Name != "shot.png" || string(fs[0].Data) != "PNG" || fs[1].Name != "inline.png" {
		t.Fatalf("got %+v %v", fs, err)
	}
	if _, err := attachFiles(root, []proto.AttachFile{{Path: "../etc/passwd"}}); err == nil {
		t.Fatal("a path out of the workspace must be refused")
	}
	if _, err := attachFiles(root, []proto.AttachFile{{Path: "missing.png"}}); err == nil {
		t.Fatal("a missing file must be an error")
	}
}
