package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// hxoad keeps each home library's own checkout on the remote main: every
// homeSyncEvery, and before a -H read once that long has passed, it fetches
// and, on branch main with no rebase or merge in progress, runs
// git pull --rebase --autostash. A conflict is aborted with the user's
// changes kept and reported; it never pushes or resets.

const homeSyncEvery = 5 * time.Minute

// HomeSync is where one home checkout stands after its last sync attempt.
type HomeSync struct {
	Repo   string    `json:"repo"`
	Name   string    `json:"name"`
	At     time.Time `json:"at"`
	Branch string    `json:"branch,omitempty"`
	Ahead  int       `json:"ahead"`
	Behind int       `json:"behind"`
	Error  string    `json:"error,omitempty"` // a failed pull: red on the panel and in -H notices
	Skip   string    `json:"skip,omitempty"`  // not synced on purpose (not on main, a rebase in progress)
}

var homeSyncs = struct {
	sync.Mutex
	m    map[string]*HomeSync
	busy map[string]*sync.Mutex
}{m: map[string]*HomeSync{}, busy: map[string]*sync.Mutex{}}

// homeSyncStatus lists the last state of every synced home checkout.
func homeSyncStatus() []HomeSync {
	homeSyncs.Lock()
	defer homeSyncs.Unlock()
	out := make([]HomeSync, 0, len(homeSyncs.m))
	for _, v := range homeSyncs.m {
		out = append(out, *v)
	}
	return out
}

// homeSyncFresh syncs repo unless it was synced within homeSyncEvery; it returns the state.
func homeSyncFresh(name, repo string) HomeSync {
	homeSyncs.Lock()
	mu := homeSyncs.busy[repo]
	if mu == nil {
		mu = &sync.Mutex{}
		homeSyncs.busy[repo] = mu
	}
	homeSyncs.Unlock()
	mu.Lock()
	defer mu.Unlock()
	homeSyncs.Lock()
	last := homeSyncs.m[repo]
	homeSyncs.Unlock()
	if last != nil && time.Since(last.At) < homeSyncEvery {
		return *last
	}
	st := syncHome(repo)
	st.Name = name
	homeSyncs.Lock()
	homeSyncs.m[repo] = &st
	homeSyncs.Unlock()
	return st
}

// syncHome brings the checkout at repo up to origin/main without losing anything.
func syncHome(repo string) HomeSync {
	st := HomeSync{Repo: repo, At: time.Now()}
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		st.Skip = "不是 git 仓库"
		return st
	}
	if out, err := git(repo, "fetch", "-q", "origin"); err != nil {
		st.Error = "git fetch 失败: " + clip(out, 200)
		return st
	}
	st.Branch, _ = git(repo, "symbolic-ref", "--short", "-q", "HEAD")
	if busy := midOperation(repo); busy != "" {
		st.Skip = busy + " 进行中, 没有同步"
	} else if st.Branch != "main" {
		st.Skip = "当前分支是 " + firstOf(st.Branch, "(分离 HEAD)") + ", 只在 main 上同步"
	} else if both := dirtyOverlap(repo); len(both) > 0 {
		st.Error = "本地未提交的改动和远端改了同一文件 (" + clip(strings.Join(both, ", "), 200) + "), 没有同步; 先提交或收起这些改动"
	} else if out, err := git(repo, "-c", "rebase.autoStash=true", "pull", "--rebase", "--autostash", "-q", "origin", "main"); err != nil {
		st.Error = "git pull --rebase 冲突或失败, 已中止并保留本地改动: " + clip(out, 300)
		if midOperation(repo) != "" {
			git(repo, "rebase", "--abort")
		}
		if strings.Contains(out, "stash") {
			st.Error += " (本地改动若没回到工作区, 在 git stash list 里)"
		}
	}
	if c, err := git(repo, "rev-list", "--left-right", "--count", "HEAD...origin/main"); err == nil {
		if f := strings.Fields(c); len(f) == 2 {
			st.Ahead, _ = strconv.Atoi(f[0])
			st.Behind, _ = strconv.Atoi(f[1])
		}
	}
	return st
}

// dirtyOverlap lists files with uncommitted changes that origin/main also
// changed: autostash would put conflict markers into them.
func dirtyOverlap(repo string) []string {
	in, err := git(repo, "diff", "--name-only", "HEAD...origin/main")
	if err != nil || in == "" {
		return nil
	}
	theirs := map[string]bool{}
	for _, f := range strings.Split(in, "\n") {
		theirs[f] = true
	}
	mine, _ := git(repo, "diff", "--name-only", "HEAD")
	var out []string
	for _, f := range strings.Split(mine, "\n") {
		if f != "" && theirs[f] {
			out = append(out, f)
		}
	}
	return out
}

// midOperation names a rebase, merge or cherry-pick the checkout is in the middle of.
func midOperation(repo string) string {
	for _, x := range [][2]string{{"rebase-merge", "rebase"}, {"rebase-apply", "rebase"}, {"MERGE_HEAD", "merge"}, {"CHERRY_PICK_HEAD", "cherry-pick"}} {
		p, err := git(repo, "rev-parse", "--git-path", x[0])
		if err != nil {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(repo, p)
		}
		if _, err := os.Stat(p); err == nil {
			return x[1]
		}
	}
	return ""
}

// homeSyncLine is the state as hxoa -H status prints it.
func homeSyncLine(st HomeSync) string {
	if st.At.IsZero() {
		return ""
	}
	line := fmt.Sprintf("HX-Home 主检出 %s: 领先 origin/main %d, 落后 %d, 上次同步 %s", firstOf(st.Branch, "?"), st.Ahead, st.Behind, st.At.Format("15:04:05"))
	switch {
	case st.Error != "":
		line += "; 同步失败: " + st.Error
	case st.Skip != "":
		line += "; " + st.Skip
	}
	return line
}

// homeSyncNote is the -H notice for a failed sync, "" when fine.
func homeSyncNote(st HomeSync) string {
	if st.Error == "" {
		return ""
	}
	return "HX-Home 主线同步失败: " + st.Error
}

// startHomeSync syncs every home library on a timer.
func (s *Server) startHomeSync() {
	if s.Store == nil {
		return
	}
	go func() {
		for {
			ws, _ := s.Store.Snapshot()
			for _, w := range ws {
				if w.HomeLib {
					homeSyncFresh(w.Name, w.Path)
				}
			}
			time.Sleep(homeSyncEvery + 5*time.Second)
		}
	}()
}
