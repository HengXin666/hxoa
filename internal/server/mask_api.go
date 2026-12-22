package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// maskRoutes are the panel's desensitization settings; panel only, so neither the
// remote admin API nor any agent can read or change the rules. Replies show a
// secret only as maskedView, never its text

type maskRuleView struct {
	N      int    `json:"n"` // 1-based, as errors name it
	Secret string `json:"secret"`
	Alias  string `json:"alias"`
	Bytes  int    `json:"bytes"`
	ICase  bool   `json:"icase"` // matched in any ASCII casing, casing carried over
}

func maskViews(rules []MaskRule) []maskRuleView {
	out := []maskRuleView{}
	for i, r := range rules {
		out = append(out, maskRuleView{N: i + 1, Secret: maskedView(r.Secret), Alias: r.Alias, Bytes: len(r.Secret), ICase: r.ICase})
	}
	return out
}

func (s *Server) maskRoutes(mux *http.ServeMux) {
	fail := func(w http.ResponseWriter, code int, msg string) {
		writeJSON(w, code, map[string]any{"ok": false, "error": msg})
	}
	save := func(w http.ResponseWriter, r *http.Request, rules []MaskRule) {
		prep, err := s.Store.SetMask(rules)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		s.ops.add(opEntry{At: time.Now(), Who: actor(r), Op: "mask", Target: strconv.Itoa(len(prep.Rules)) + " 条脱敏规则 (全局)", OK: true})
		writeJSON(w, 200, map[string]any{"ok": true, "rules": maskViews(prep.Rules), "found": foundList(prep), "found_partial": prep.Partial})
	}
	mux.HandleFunc("GET /api/mask", func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"ok": true, "rules": maskViews(s.Store.MaskRules())}
		if _, err := s.Store.MaskSet(); err != nil {
			out["error"] = err.Error()
		}
		writeJSON(w, 200, out)
	})
	// replace the whole set; a rule with no alias gets a generated one
	mux.HandleFunc("PUT /api/mask", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Rules []MaskRule `json:"rules"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, 400, "请求格式不对")
			return
		}
		save(w, r, in.Rules)
	})
	mux.HandleFunc("POST /api/mask/rules", func(w http.ResponseWriter, r *http.Request) {
		var in MaskRule
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, 400, "请求格式不对")
			return
		}
		save(w, r, append(s.Store.MaskRules(), in))
	})
	mux.HandleFunc("DELETE /api/mask/rules/{n}", func(w http.ResponseWriter, r *http.Request) {
		rules := s.Store.MaskRules()
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil || n < 1 || n > len(rules) {
			fail(w, 400, "没有这条规则")
			return
		}
		save(w, r, append(rules[:n-1], rules[n:]...))
	})
	// check a set without saving it; append checks it after the stored rules
	mux.HandleFunc("POST /api/mask/check", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Rules  []MaskRule `json:"rules"`
			Append bool       `json:"append"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, 400, "请求格式不对")
			return
		}
		rules := in.Rules
		if in.Append {
			rules = append(s.Store.MaskRules(), rules...)
		}
		prep, err := PrepareMask(s.Store.maskRoots(), rules)
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": true, "valid": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "valid": true, "rules": maskViews(prep.Rules), "found": foundList(prep), "found_partial": prep.Partial})
	})
}

// foundList is where the aliases already occur, never nil so the panel gets []
func foundList(p *MaskPrep) []MaskFound {
	if p.Found == nil {
		return []MaskFound{}
	}
	return p.Found
}
