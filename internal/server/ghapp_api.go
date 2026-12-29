package server

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/ghapp"
)

// ghAppView is the panel's GitHub App card. It never carries the token or the key, only the key's path
type ghAppView struct {
	Configured bool        `json:"configured"`
	Path       string      `json:"path"`     // github-app.json
	DataDir    string      `json:"data_dir"` // for the hxoad gh-app set hint
	App        *ghAppInfo  `json:"app,omitempty"`
	Token      *ghAppToken `json:"token,omitempty"`
	Error      string      `json:"error,omitempty"` // why the config or a new token cannot be had
	// Coauthors are who the bot's commits and squash merges credit now; CoauthorsDefault says they come from the owner's gh login
	Coauthors        []string `json:"coauthors"`
	CoauthorsDefault bool     `json:"coauthors_default"`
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
	v.Coauthors, v.CoauthorsDefault = s.coauthors(cfg, s.Store.DataDir()), cfg.Coauthors == nil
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
	// the same as hxoad gh-app coauthor: a list of "name <email>", [] for nobody, null for the owner
	mux.HandleFunc("PUT /api/gh-app/coauthors", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Coauthors *[]string `json:"coauthors"`
		}
		err := json.NewDecoder(r.Body).Decode(&body)
		if err == nil {
			err = ghapp.SetCoauthors(s.ghAppSource().Path, body.Coauthors)
		}
		note := "机主"
		if body.Coauthors != nil {
			note = strings.Join(*body.Coauthors, ", ")
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "gh-app", Target: "合作者: " + note, OK: err == nil, Note: errText(err)})
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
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
