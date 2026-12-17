package server

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// homeViewOps are the reads HXOA_HOME_VIEW=origin serves from the origin view.
var homeViewOps = map[string]bool{"ls": true, "read": true, "grep": true, "tar": true}

// homeViews remembers when each repo's origin view was last fetched.
var homeViews = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

// originView is <repo>/.wt/hxoa-origin, a detached worktree hxoad keeps at
// the origin default branch (fetched at most once a minute), so reads skip
// whatever is uncommitted in the user's own checkout.
func originView(repo string) (string, error) {
	dir := filepath.Join(repo, ".wt", "hxoa-origin")
	homeViews.Lock()
	defer homeViews.Unlock()
	if time.Since(homeViews.at[repo]) < time.Minute && isDir(dir) {
		return dir, nil
	}
	git(repo, "fetch", "-q", "origin")
	ref := "origin/main"
	if h, err := git(repo, "symbolic-ref", "--short", "-q", "refs/remotes/origin/HEAD"); err == nil && strings.HasPrefix(h, "origin/") {
		ref = h
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if _, err := git(repo, "worktree", "add", "-q", "--detach", dir, ref); err != nil {
			return "", err
		}
	} else if _, err := git(dir, "reset", "-q", "--hard", ref); err != nil {
		return "", err
	}
	homeViews.at[repo] = time.Now()
	return dir, nil
}
