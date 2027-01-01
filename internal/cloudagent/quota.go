package cloudagent

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Meter is one quota reading of an account, normalized like HX-AIOA's
// server/src/cloud-agent/quota.ts.
type Meter struct {
	ID      string  `json:"id"`
	Label   string  `json:"label"`
	Used    float64 `json:"used"`
	Limit   float64 `json:"limit"`
	Unit    string  `json:"unit"` // token, count or percent
	Percent int     `json:"percent"`
	ResetAt int64   `json:"reset_at,omitempty"` // unix seconds
}

var quotaPairs = []struct{ used, limit, id, label, unit string }{
	{"dailyUsed", "dailyLimit", "daily", "今日额度", "token"},
	{"poolUsed", "poolLimit", "pool", "周期额度", "token"},
	{"usedTokens", "limitTokens", "tokens", "Token 额度", "token"},
	{"used", "limit", "used", "额度", "count"},
	{"used", "total", "total", "总额度", "count"},
	{"spent", "budget", "budget", "预算", "count"},
}

var (
	resetKeys = []string{"resetAt", "periodEnd", "renewAt", "expiresAt"}
	pctKey    = regexp.MustCompile(`(?i)(percent|ratio)$`)
	ratioKey  = regexp.MustCompile(`(?i)ratio$`)
)

func num(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// resetOf is the first reset time the object names, in unix seconds.
func resetOf(o obj) int64 {
	for _, k := range resetKeys {
		if n, ok := num(o[k]); ok {
			if n >= 1e12 {
				return int64(n / 1000)
			}
			return int64(n)
		}
		if s := str(o[k]); s != "" {
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				return t.Unix()
			}
		}
	}
	return 0
}

func pct(used, limit float64) int { return int(math.Min(100, math.Round(used/limit*100))) }

// normalizeMeters walks a quota answer of any platform for used/limit
// pairs and *Percent / *Ratio fields.
func normalizeMeters(raw any) []Meter {
	out := []Meter{}
	collectMeters(raw, &out, 0)
	return out
}

func collectMeters(v any, out *[]Meter, depth int) {
	if depth > 8 || v == nil {
		return
	}
	if a, ok := v.([]any); ok {
		for _, x := range a {
			collectMeters(x, out, depth+1)
		}
		return
	}
	o, ok := v.(map[string]any)
	if !ok {
		return
	}
	for _, p := range quotaPairs {
		used, ok1 := num(o[p.used])
		limit, ok2 := num(o[p.limit])
		if !ok1 || !ok2 || limit <= 0 || hasMeter(*out, p.id, used, limit) {
			continue
		}
		*out = append(*out, Meter{ID: p.id, Label: p.label, Used: used, Limit: limit, Unit: p.unit, Percent: pct(used, limit), ResetAt: resetOf(o)})
	}
	keys := make([]string, 0, len(o))
	for k := range o {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch x := o[k].(type) {
		case map[string]any, []any:
			collectMeters(x, out, depth+1)
		case float64:
			if !pctKey.MatchString(k) || x < 0 || x > 100 {
				continue
			}
			p := x
			if ratioKey.MatchString(k) && x <= 1 {
				p = x * 100
			}
			p = math.Round(p)
			id := strings.ToLower(pctKey.ReplaceAllString(k, ""))
			if id == "" {
				id = "percent"
			}
			if !hasMeter(*out, id, p, -1) {
				*out = append(*out, Meter{ID: id, Label: "使用率", Used: p, Limit: 100, Unit: "percent", Percent: int(p)})
			}
		}
	}
}

// hasMeter reports a meter with the same id and reading; limit -1 matches any.
func hasMeter(list []Meter, id string, used, limit float64) bool {
	for _, m := range list {
		if m.ID == id && m.Used == used && (limit < 0 || m.Limit == limit) {
			return true
		}
	}
	return false
}

// accountQuota is one row of BotArk's /quota: meters, or the error it answered.
type accountQuota struct {
	meters []Meter
	err    string
}

// quotaRows maps /quota's rows by account id.
func quotaRows(rows []obj) map[string]accountQuota {
	out := map[string]accountQuota{}
	for _, r := range rows {
		id := str(r["accountId"])
		if e := r["error"]; e != nil {
			msg := str(asObj(e)["message"])
			if msg == "" {
				msg = firstOf(str(e), "额度查询失败")
			}
			out[id] = accountQuota{meters: []Meter{}, err: msg}
			continue
		}
		q := r["quota"]
		if q == nil {
			q = map[string]any(r)
		}
		out[id] = accountQuota{meters: normalizeMeters(q)}
	}
	return out
}
