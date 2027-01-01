package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

// promptRoutes serve the prompt template editor in the panel.
func (s *Server) promptRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/prompts", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.promptState())
	})
	mux.HandleFunc("POST /api/prompts/preview", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Sections map[string]string `json:"sections"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		writeJSON(w, 200, map[string]any{"ok": true, "previews": s.promptPreviews(in.Sections)})
	})
	mux.HandleFunc("PUT /api/prompts", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Sections map[string]string `json:"sections"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if err := s.savePromptTemplates(in.Sections); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		dir, _ := s.promptStore()
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "prompt", Target: dir, OK: true})
		writeJSON(w, 200, s.promptState())
	})
}

type promptSectionView struct {
	PromptSection
	Text    string `json:"text"`
	Shipped string `json:"shipped"`
}

type promptPreview struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Text  string `json:"text"`
}

func (s *Server) promptState() map[string]any {
	dir, mode := s.promptStore()
	cur := s.promptTemplates()
	secs := []promptSectionView{}
	for _, p := range promptSections {
		secs = append(secs, promptSectionView{PromptSection: p, Text: cur[p.Name], Shipped: shippedPrompt(p.Name)})
	}
	store := map[string]any{"mode": mode, "dir": dir}
	if mode == "source" {
		repo := filepath.Dir(dir)
		if out, err := git(repo, "status", "--porcelain", "--", "prompts"); err == nil && strings.TrimSpace(out) != "" {
			store["dirty"] = strings.Split(strings.TrimSpace(out), "\n")
		}
	}
	return map[string]any{"ok": true, "sections": secs, "vars": promptVars, "store": store}
}

// promptPreviews composes the combinations from sample values.
func (s *Server) promptPreviews(t map[string]string) []promptPreview {
	cur := s.promptTemplates()
	for k, v := range t {
		cur[k] = v
	}
	vars := map[string]string{}
	for _, v := range promptVars {
		vars[v.Key] = v.Sample
	}
	if u := s.PublicURL(); u != "" {
		vars["public_url"] = u
	}
	out := []promptPreview{}
	for _, c := range []struct {
		key, label string
		mix        promptMix
	}{
		{"solo", "单独", promptMix{copy: true}},
		{"solo-parallel", "单独 + 并行", promptMix{copy: true, parallel: true}},
		{"home", "home", promptMix{copy: true, home: true}},
		{"home-parallel", "home + 并行", promptMix{copy: true, home: true, parallel: true}},
		{"home-pstack", "home + pstack", promptMix{copy: true, home: true, pstack: true}},
		{"home-pstack-parallel", "home + pstack + 并行", promptMix{copy: true, home: true, pstack: true, parallel: true}},
		{"home-nocopy", "home, 不提示容器副本", promptMix{home: true}},
	} {
		out = append(out, promptPreview{c.key, c.label, composePrompt(cur, vars, c.mix)})
	}
	out = append(out, promptPreview{"cloud", "云 Agent 初始化", cloudPrompt(cur["cloud"], vars)})
	return out
}
