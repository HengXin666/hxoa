package server

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strconv"
	"time"
)

// Check runs of the pull request each lane works on, asked from GitHub with gh.

const (
	ciPendingTTL = time.Minute
	ciOpenTTL    = 10 * time.Minute // finished checks of an open PR, which a new push can restart
	ciRetryMin   = 2 * time.Minute
	ciRetryMax   = 30 * time.Minute
)

// ActCI is the check rollup of a lane's PR. State is pass, fail, pending or
// none (no checks); URL is the first failing run, else the PR's checks page.
// Inferred means gh could not be asked and the state is read off the phase.
type ActCI struct {
	Repo     string    `json:"repo"`
	Num      int       `json:"num"`
	State    string    `json:"state"`
	Pass     int       `json:"pass"`
	Fail     int       `json:"fail"`
	Pending  int       `json:"pending"`
	Skip     int       `json:"skip"`
	URL      string    `json:"url"`
	Inferred bool      `json:"inferred,omitempty"`
	At       time.Time `json:"at"`
}

type ciEntry struct {
	ci    ActCI
	ok    bool
	next  time.Time // zero: never ask again
	fails int
}

// rollupItem is one entry of gh's statusCheckRollup: a check run or a commit status.
type rollupItem struct {
	Name       string `json:"name"`
	Context    string `json:"context"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
	DetailsURL string `json:"detailsUrl"`
	TargetURL  string `json:"targetUrl"`
}

// verdict is pass, fail, pending or skip.
func (it rollupItem) verdict() string {
	if it.State != "" && it.Status == "" {
		switch it.State {
		case "SUCCESS":
			return "pass"
		case "PENDING", "EXPECTED":
			return "pending"
		}
		return "fail"
	}
	if it.Status != "COMPLETED" {
		return "pending"
	}
	switch it.Conclusion {
	case "SUCCESS":
		return "pass"
	case "NEUTRAL", "SKIPPED":
		return "skip"
	}
	return "fail"
}

// rollup counts the checks; prState is OPEN, MERGED or CLOSED.
func rollup(repo string, num int, items []rollupItem, at time.Time) ActCI {
	c := ActCI{Repo: repo, Num: num, URL: "https://github.com/" + repo + "/pull/" + strconv.Itoa(num) + "/checks", At: at}
	failURL := ""
	for _, it := range items {
		switch it.verdict() {
		case "pass":
			c.Pass++
		case "pending":
			c.Pending++
		case "skip":
			c.Skip++
		default:
			c.Fail++
			if failURL == "" {
				failURL = firstOf(it.DetailsURL, it.TargetURL)
			}
		}
	}
	switch {
	case c.Fail > 0:
		c.State = "fail"
		if failURL != "" {
			c.URL = failURL
		}
	case c.Pending > 0:
		c.State = "pending"
	case c.Pass > 0:
		c.State = "pass"
	default:
		c.State = "none"
	}
	return c
}

// ciNext is when to ask again: soon while checks run, rarely once they finished on an open PR, never once the PR is done.
func ciNext(c ActCI, prState string, at time.Time) time.Time {
	switch {
	case c.State == "pending":
		return at.Add(ciPendingTTL)
	case prState == "OPEN":
		return at.Add(ciOpenTTL)
	}
	return time.Time{}
}

func ciBackoff(fails int) time.Duration {
	d := ciRetryMin << min(fails-1, 5)
	return min(d, ciRetryMax)
}

// lanePR is the newest pull request the lane mentions.
func lanePR(links []ActLink) *ActLink {
	for i := range links {
		if links[i].Kind == "pr" {
			return &links[i]
		}
	}
	return nil
}

// ci is the lane's check rollup from the cache, falling back to its phase
// while gh is unavailable; a stale entry starts a background fetch.
func (g *ghLinks) ci(v AgentActivity, now time.Time) *ActCI {
	pr := lanePR(v.Links)
	if pr == nil {
		return nil
	}
	key := "ci:" + pr.Repo + "#" + strconv.Itoa(pr.Num)
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.cis[key]
	if !g.noGh && (!ok || (!e.next.IsZero() && now.After(e.next))) {
		repo, num, old := pr.Repo, pr.Num, e
		g.fetch(key, func(ctx context.Context) {
			out, err := g.run(ctx, "", "gh", "pr", "view", strconv.Itoa(num), "-R", repo, "--json", "state,statusCheckRollup")
			var r struct {
				State  string       `json:"state"`
				Checks []rollupItem `json:"statusCheckRollup"`
			}
			at := time.Now()
			n := old
			if err == nil && json.Unmarshal(out, &r) == nil {
				n = ciEntry{ci: rollup(repo, num, r.Checks, at), ok: true}
				n.next = ciNext(n.ci, r.State, at)
			} else {
				n.fails++
				n.next = at.Add(ciBackoff(n.fails))
			}
			g.mu.Lock()
			if errors.Is(err, exec.ErrNotFound) {
				g.noGh = true
			}
			g.cis[key] = n
			g.mu.Unlock()
		})
	}
	if e.ok {
		c := e.ci
		return &c
	}
	if g.noGh {
		return inferCI(v, pr)
	}
	return nil
}

// inferCI reads CI off the lane's phase and the PR state, for when gh cannot be asked.
func inferCI(v AgentActivity, pr *ActLink) *ActCI {
	c := &ActCI{Repo: pr.Repo, Num: pr.Num, URL: pr.URL, Inferred: true, State: "none"}
	ph := phaseKind("")
	if n := len(v.Phases); n > 0 {
		ph = v.Phases[n-1].Phase
	}
	switch {
	case pr.State == "merged":
		c.State = "pass"
	case (ph == phShip || ph == phMerge) && v.State != stateQuiet:
		c.State = "pending"
	}
	return c
}
