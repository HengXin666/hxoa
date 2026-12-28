package server

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"sort"
	"time"
)

// ghAppView is the panel's GitHub App card. It never carries the token or the key, only the key's path
type ghAppView struct {
	Configured bool        `json:"configured"`
	Path       string      `json:"path"`     // github-app.json
	DataDir    string      `json:"data_dir"` // for the hxoad gh-app set hint
	App        *ghAppInfo  `json:"app,omitempty"`
	Token      *ghAppToken `json:"token,omitempty"`
	Error      string      `json:"error,omitempty"` // why the config or a new token cannot be had
}

type ghAppInfo struct {
	AppID          int64  `json:"app_id"`
	Slug           string `json:"slug"`
	InstallationID int64  `json:"installation_id"`
	Account        string `json:"account"`
	Bot            string `json:"bot"`
	BotEmail       string `json:"bot_email"`
	KeyPath        string `json:"key_path"`
}

type ghAppToken struct {
	Expires time.Time `json:"expires"`
	All     bool      `json:"all"`
	Repos   []string  `json:"repos,omitempty"` // owner/name, lower case, when not all
}

// ghAppStatus reads the App through the Source exec uses, so the panel shows the token commands get
func (s *Server) ghAppStatus(r *http.Request) ghAppView {
	src := s.ghAppSource()
	v := ghAppView{Path: src.Path, DataDir: s.Store.DataDir()}
	cfg, tok, err := src.Get(r.Context())
	if err != nil {
		v.Error = err.Error()
	}
	// no file is nil, nil, nil; a file that cannot be read comes back as the error alone
	v.Configured = cfg != nil || err != nil
	if cfg == nil {
		return v
	}
	v.App = &ghAppInfo{AppID: cfg.AppID, Slug: cfg.Slug, InstallationID: cfg.InstallationID, Account: cfg.Account,
		Bot: cfg.BotName(), BotEmail: cfg.BotEmail(), KeyPath: cfg.KeyPath}
	if tok != nil {
		v.Token = &ghAppToken{Expires: tok.Expires, All: tok.All}
		for repo := range tok.Repos {
			v.Token.Repos = append(v.Token.Repos, repo)
		}
		sort.Strings(v.Token.Repos)
	}
	return v
}

// ghAppRoutes is panel only: the App's identity is the owner's to see and to turn off
func (s *Server) ghAppRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/gh-app", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "gh_app": s.ghAppStatus(r)})
	})
	// the same as hxoad gh-app off: commands go back to the owner's own gh login from the next one
	mux.HandleFunc("DELETE /api/gh-app", func(w http.ResponseWriter, r *http.Request) {
		err := os.Remove(s.ghAppSource().Path)
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "gh-app", Target: "关闭 GitHub App", OK: err == nil, Note: errText(err)})
		if err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "gh_app": s.ghAppStatus(r)})
	})
}
