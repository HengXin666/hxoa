package main

import (
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/server"
	"github.com/HengXin666/hxoa/internal/wsync"
)

// copyHost is a real hxoad agent API over a git workspace, and a client config for it.
func copyHost(t *testing.T) (*config, string) {
	t.Helper()
	store, err := server.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := exec.Command("git", "-C", root, "init", "-q").Run(); err != nil {
		t.Skip("git 不可用")
	}
	for p, s := range map[string]string{".gitignore": "bin/\n", "a.go": "package a\n", "doc/b.md": "b\n", "bin/tool": "ignored"} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(s), 0o644)
	}
	ws, err := store.AddWorkspace("proj", root, false, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := store.AddToken(ws.ID, "hark")
	if err != nil {
		t.Fatal(err)
	}
	s := &server.Server{Store: store, Tunnel: server.NewTunnelManager(store, "127.0.0.1:0", "https://hx.example", "")}
	ts := httptest.NewServer(s.AgentHandler())
	t.Cleanup(func() {
		ts.Close()
		for i := 0; i < 100; i++ { // the sync loop's first write must land before the data dir goes
			if _, err := os.Stat(wsync.SettingsPath(store.DataDir())); err == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	return &config{Base: ts.URL, Token: tok.Secret}, root
}

func catFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		return "<none>"
	}
	return string(b)
}

// The round trip of issue #67 from the client's side: pull into an empty
// directory, edit with plain file tools, run a command, push back; a file
// both sides changed stops the push with exit 3 until it is resolved.
func TestCopyRoundTrip(t *testing.T) {
	c, root := copyHost(t)
	dir := filepath.Join(t.TempDir(), "copy")
	if err := cmdCopyPull(c, dir); err != nil {
		t.Fatal(err)
	}
	if catFile(t, filepath.Join(dir, "a.go")) != "package a\n" || catFile(t, filepath.Join(dir, "bin/tool")) != "<none>" {
		t.Fatal("快照内容不对 (忽略的文件不该来)")
	}
	old, _ := os.Getwd()
	os.Chdir(filepath.Join(dir, "doc"))
	t.Cleanup(func() { os.Chdir(old) })
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a // edited\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "c.go"), []byte("package c\n"), 0o644)
	os.Remove(filepath.Join(dir, "doc/b.md"))
	if err := cmdRun(c, []string{"--", "test -f ../a.go"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	var ee *exitErr
	if err := cmdRun(c, []string{"exit 7"}); !errors.As(err, &ee) || ee.code != 7 {
		t.Fatalf("run 应原样返回退出码: %v", err)
	}
	if err := cmdCopyPush(c, nil); err != nil {
		t.Fatal(err)
	}
	if catFile(t, filepath.Join(root, "a.go")) != "package a // edited\n" || catFile(t, filepath.Join(root, "c.go")) != "package c\n" || catFile(t, filepath.Join(root, "doc/b.md")) != "<none>" {
		t.Fatal("本机工作区没看到副本的改动")
	}
	os.WriteFile(filepath.Join(root, "a.go"), []byte("package a // host\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a // copy\n"), 0o644)
	if err := cmdCopyPush(c, nil); !errors.As(err, &ee) || ee.code != 3 {
		t.Fatalf("两边都改应以冲突退出: %v", err)
	}
	if catFile(t, filepath.Join(root, "a.go")) != "package a // host\n" {
		t.Fatal("冲突覆盖了本机")
	}
	if catFile(t, filepath.Join(dir, ".hxoa/copy/theirs/a.go")) != "package a // host\n" {
		t.Fatal("本机版本应放进 theirs/")
	}
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a // merged\n"), 0o644)
	if err := cmdCopyPush(c, []string{"--resolved", "a.go"}); err != nil {
		t.Fatal(err)
	}
	if catFile(t, filepath.Join(root, "a.go")) != "package a // merged\n" {
		t.Fatal("合并结果没到本机")
	}
	os.WriteFile(filepath.Join(root, "d.go"), []byte("package d\n"), 0o644)
	if err := cmdSync(c, nil); err != nil {
		t.Fatal(err)
	}
	if catFile(t, filepath.Join(dir, "d.go")) != "package d\n" {
		t.Fatal("sync 没拉到本机的新文件")
	}
	if err := cmdCopyPull(c, filepath.Join(dir, "doc")); err == nil {
		t.Fatal("副本里的子目录不能再建副本")
	}
}
