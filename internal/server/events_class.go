package server

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// layout is what the classifier knows about HX-Home style home repos: the
// home root, its area directories (a subdirectory with its own AGENTS.md)
// and the repositories linked under each area, all as real paths.
type layout struct {
	homes map[string]bool
	areas map[string]string // area dir -> area name
	repos map[string]RepoRef
}

type layoutCache struct {
	store *Store
	mu    sync.Mutex
	at    time.Time
	cur   *layout
}

const layoutTTL = 30 * time.Second

func (c *layoutCache) get() *layout {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur == nil || time.Since(c.at) > layoutTTL {
		var roots []string
		if c.store != nil {
			ws, _ := c.store.Snapshot()
			for _, w := range ws {
				if w.HomeLib || exists(filepath.Join(w.Path, "repos.tsv")) {
					roots = append(roots, w.Path)
				}
			}
		}
		c.cur, c.at = buildLayout(roots), time.Now()
	}
	return c.cur
}

func buildLayout(homes []string) *layout {
	l := &layout{homes: map[string]bool{}, areas: map[string]string{}, repos: map[string]RepoRef{}}
	for _, h := range homes {
		home := realPath(h)
		l.homes[home] = true
		l.repos[home] = RepoRef{Area: "home", Name: filepath.Base(home), Root: home, Home: home}
		top, _ := os.ReadDir(home)
		for _, a := range top {
			dir := filepath.Join(home, a.Name())
			if strings.HasPrefix(a.Name(), ".") || !isDir(dir) || !exists(filepath.Join(dir, "AGENTS.md")) {
				continue
			}
			l.areas[dir] = a.Name()
			list, _ := os.ReadDir(dir)
			for _, r := range list {
				p := filepath.Join(dir, r.Name())
				if strings.HasPrefix(r.Name(), ".") || !isDir(p) {
					continue
				}
				real := realPath(p)
				l.repos[real] = RepoRef{Area: a.Name(), Name: r.Name(), Root: real, Home: home}
			}
		}
	}
	return l
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func isDir(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

// realPath resolves symlinks; for a path that does not exist (yet, or any
// more) it resolves the parent and keeps the name.
func realPath(abs string) string {
	abs = filepath.Clean(abs)
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	if r, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Join(r, filepath.Base(abs))
	}
	return abs
}

// repoOf finds the repository a real path is in: the nearest listed repo or
// git root above it. home is the workspace's paired home repo (real path),
// whose root and area layers then apply to an unlisted repo too.
func (l *layout) repoOf(real, wsRoot, home string) RepoRef {
	for d := filepath.Dir(real); ; d = filepath.Dir(d) {
		if r, ok := l.repos[d]; ok {
			return r
		}
		if exists(filepath.Join(d, ".git")) {
			return RepoRef{Area: "ws", Name: filepath.Base(d), Root: d, Home: home}
		}
		if d == "/" || d == "." || d == filepath.Dir(d) {
			break
		}
	}
	return RepoRef{Area: "ws", Name: filepath.Base(wsRoot), Root: wsRoot, Home: home}
}

// classify says what a real path is; repo is the repo it is in.
func (l *layout) classify(real string, repo RepoRef) Class {
	p := filepath.ToSlash(real)
	base := filepath.Base(p)
	if base == "AGENTS.md" {
		dir := filepath.Dir(real)
		switch {
		case l.homes[dir]:
			return Class{Kind: "agents_md", Layer: "home"}
		case l.areas[dir] != "":
			return Class{Kind: "agents_md", Layer: "area"}
		case dir == repo.Root:
			return Class{Kind: "agents_md", Layer: "repo"}
		}
		return Class{Kind: "agents_md", Layer: "sub"}
	}
	// .agents/pstack/skills holds the pstack skills HX-Home keeps out of the skill list; reading one is still using it.
	for _, mark := range []string{"/.agents/skills/", "/.codex/skills/", "/.agents/pstack/skills/"} {
		i := strings.Index(p, mark)
		if i < 0 {
			continue
		}
		parts := strings.Split(p[i+len(mark):], "/")
		if len(parts) < 2 || parts[0] == "" {
			return Class{Kind: "other"}
		}
		role := "reference"
		switch {
		case len(parts) == 2 && parts[1] == "SKILL.md":
			role = "skill_md"
		case parts[1] == "scripts" || parts[1] == "bin":
			role = "script"
		}
		return Class{Kind: "skill", Skill: parts[0], Role: role, Scope: p[:i]}
	}
	if strings.HasSuffix(p, "/.agents/rules.md") {
		return Class{Kind: "rules", Scope: strings.TrimSuffix(p, "/.agents/rules.md")}
	}
	if strings.HasSuffix(p, ".md") {
		for h := range l.homes {
			if strings.HasPrefix(p, filepath.ToSlash(h)+"/wiki/") {
				return Class{Kind: "wiki"}
			}
		}
	}
	return Class{Kind: "other"}
}

// needs lists the AGENTS.md files that exist on a file's chain: the home
// root, the area, the repo root and every directory between the repo root
// and the file.
func needs(real string, repo RepoRef) []Need {
	var out []Need
	add := func(layer, p string) {
		if exists(p) {
			out = append(out, Need{Layer: layer, Real: p})
		}
	}
	if repo.Home != "" {
		add("home", filepath.Join(repo.Home, "AGENTS.md"))
		if repo.Area != "home" && repo.Area != "ws" {
			add("area", filepath.Join(repo.Home, repo.Area, "AGENTS.md"))
		}
	}
	if repo.Root != repo.Home {
		add("repo", filepath.Join(repo.Root, "AGENTS.md"))
	}
	rel, err := filepath.Rel(repo.Root, filepath.Dir(real))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return out
	}
	cur := repo.Root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		if real == filepath.Join(cur, "AGENTS.md") {
			break
		}
		add("sub", filepath.Join(cur, "AGENTS.md"))
	}
	return out
}
