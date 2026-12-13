package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// workspaceDir checks that path can be a workspace root and returns it absolute.
func (s *Store) workspaceDir(path string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		return "", errors.New("目录不存在: " + abs)
	}
	if abs == "/" {
		return "", errors.New("不能把根目录 / 当作工作区")
	}
	if dd, _ := filepath.Abs(filepath.Dir(s.path)); dd == abs || strings.HasPrefix(dd, abs+string(os.PathSeparator)) {
		return "", errors.New("工作区不能包含 hxoad 的数据目录 " + dd + " (里面有令牌)")
	}
	return abs, nil
}

// takenLocked names the workspace other than id already at abs; the caller holds s.mu.
func (s *Store) takenLocked(abs, id string) string {
	for _, w := range s.ws {
		if w.Path == abs && w.ID != id {
			return w.Name
		}
	}
	return ""
}

// repairWorkers points the worker worktrees under root back at the
// repository after the workspace moved, so git keeps finding both sides.
func repairWorkers(root string) {
	dirs, _ := filepath.Glob(filepath.Join(root, ".hxoa", "workers", "*"))
	if len(dirs) == 0 || !isGitRepo(root) {
		return
	}
	git(root, append([]string{"worktree", "repair"}, dirs...)...)
}

// rootLocked is the root w gets from a patch's path; the caller holds s.mu.
func (s *Store) rootLocked(w *Workspace, path *string) (string, error) {
	if path == nil {
		return w.Path, nil
	}
	abs, err := s.workspaceDir(*path)
	if err != nil {
		return "", err
	}
	if n := s.takenLocked(abs, w.ID); n != "" {
		return "", errors.New("这个目录已经是工作区: " + n)
	}
	return abs, nil
}
