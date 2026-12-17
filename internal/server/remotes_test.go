package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestParseRemotes(t *testing.T) {
	out := `upstream	git@gitlab.com:grp/sub/proj.git (fetch)
upstream	git@gitlab.com:grp/sub/proj.git (push)
origin	https://tok@github.com/HengXin666/hxoa.git (fetch)
origin	https://tok@github.com/HengXin666/hxoa.git (push)
fork	ssh://git@github.com/someone/hxoa (fetch)
local	/srv/git/x.git (fetch)
`
	got := parseRemotes(out)
	want := []Remote{
		{Name: "origin", URL: "https://github.com/HengXin666/hxoa.git", Host: "github.com", Path: "HengXin666/hxoa", Repo: "HengXin666/hxoa", Web: "https://github.com/HengXin666/hxoa"},
		{Name: "fork", URL: "ssh://git@github.com/someone/hxoa", Host: "github.com", Path: "someone/hxoa", Repo: "someone/hxoa", Web: "https://github.com/someone/hxoa"},
		{Name: "local", URL: "/srv/git/x.git", Path: "/srv/git/x"},
		{Name: "upstream", URL: "git@gitlab.com:grp/sub/proj.git", Host: "gitlab.com", Path: "grp/sub/proj"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if len(parseRemotes("")) != 0 {
		t.Fatal("empty output has no remotes")
	}
}

func TestRefreshRemotesStores(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "ws")
	os.MkdirAll(root, 0o755)
	for _, a := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "git@github.com:o/r.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, a...)...).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	st, err := OpenStore(filepath.Join(dir, "state"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := st.AddWorkspace("ws", root, false, false)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st}
	s.refreshRemotes(w, false)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if rs := spaceRemotes(st)["ws"]; len(rs) == 1 && rs[0].Web == "https://github.com/o/r" {
			// throttled: a second call within remoteEvery does nothing
			s.refreshRemotes(w, false)
			if !st.Workspace(w.ID).RemotesAt.IsZero() {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("remotes not stored: %+v", st.Workspace(w.ID).Remotes)
}
