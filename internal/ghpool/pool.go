// Package ghpool picks which GitHub identity a read request spends: the one with the least weighted use of its rate limit
package ghpool

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Resource is a GitHub rate limit bucket; REST and GraphQL are counted apart
type Resource string

const (
	Core    Resource = "core"
	GraphQL Resource = "graphql"
)

// Usage is one bucket of one identity as GitHub last reported it
type Usage struct {
	Limit     int       `json:"limit"`
	Remaining int       `json:"remaining"`
	Reset     time.Time `json:"reset"`
	At        time.Time `json:"at"` // when it was read
}

// Member is one identity in the pool. Reserve is the share of its limit kept out of the pool, for the owner's own use
type Member struct {
	Name    string  // "app:<slug>" or "owner"
	Weight  float64 // a higher weight makes the identity look busier; 0 counts as 1
	Reserve float64 // 0..1

	usage map[Resource]Usage
}

// Pool holds the members and what GitHub said about their limits
type Pool struct {
	Now func() time.Time

	mu      sync.Mutex
	members []*Member
}

func (p *Pool) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Set replaces the members, keeping the usage of those that stay
func (p *Pool) Set(members []Member) {
	p.mu.Lock()
	defer p.mu.Unlock()
	old := map[string]map[Resource]Usage{}
	for _, m := range p.members {
		old[m.Name] = m.usage
	}
	p.members = p.members[:0]
	for _, m := range members {
		m := m
		m.usage = old[m.Name]
		if m.usage == nil {
			m.usage = map[Resource]Usage{}
		}
		p.members = append(p.members, &m)
	}
}

// Record stores a bucket reading for name
func (p *Pool) Record(name string, r Resource, u Usage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range p.members {
		if m.Name == name {
			if u.At.IsZero() {
				u.At = p.now()
			}
			m.usage[r] = u
		}
	}
}

// Observe reads the X-RateLimit-* headers of a GitHub response made as name
func (p *Pool) Observe(name string, h http.Header) {
	limit, err1 := strconv.Atoi(h.Get("X-RateLimit-Limit"))
	rem, err2 := strconv.Atoi(h.Get("X-RateLimit-Remaining"))
	reset, err3 := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return
	}
	r := Resource(strings.ToLower(h.Get("X-RateLimit-Resource")))
	if r == "" {
		r = Core
	}
	p.Record(name, r, Usage{Limit: limit, Remaining: rem, Reset: time.Unix(reset, 0)})
}

// Stale lists the members whose reading of r is missing or older than age
func (p *Pool) Stale(r Resource, age time.Duration) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	var out []string
	for _, m := range p.members {
		if u, ok := m.usage[r]; !ok || now.Sub(u.At) > age {
			out = append(out, m.Name)
		}
	}
	return out
}

// load is how full a member's usable share is, 0 empty to 1 full. A bucket past its reset is empty again,
// an unread one counts as empty, so a new member gets tried and read
func load(m *Member, r Resource, now time.Time) float64 {
	u, ok := m.usage[r]
	if !ok || u.Limit <= 0 || !now.Before(u.Reset) {
		return 0
	}
	usable := float64(u.Limit) * (1 - m.Reserve)
	if usable <= 0 {
		return 1
	}
	used := float64(u.Limit - u.Remaining)
	if used >= usable {
		return 1
	}
	return used / usable
}

func weight(m *Member) float64 {
	if m.Weight <= 0 {
		return 1
	}
	return m.Weight
}

// Pick is the member a read on r should spend: the least weighted load among those with any usable share left.
// Allowed filters the members that can reach the repository at hand; ties go to the earlier member.
// ok is false when every allowed member is spent
func (p *Pool) Pick(r Resource, allowed func(name string) bool) (name string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	best := -1.0
	for _, m := range p.members {
		if allowed != nil && !allowed(m.Name) {
			continue
		}
		l := load(m, r, now)
		if l >= 1 {
			continue
		}
		if s := weight(m) * l; best < 0 || s < best {
			best, name = s, m.Name
		}
	}
	return name, best >= 0
}

// Row is one member as the panel shows it
type Row struct {
	Name    string             `json:"name"`
	Weight  float64            `json:"weight"`
	Reserve float64            `json:"reserve"`
	Usage   map[Resource]Usage `json:"usage"`
}

// Rows is a copy of the members with their readings, in pool order
func (p *Pool) Rows() []Row {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Row, 0, len(p.members))
	for _, m := range p.members {
		u := map[Resource]Usage{}
		for k, v := range m.usage {
			u[k] = v
		}
		out = append(out, Row{Name: m.Name, Weight: weight(m), Reserve: m.Reserve, Usage: u})
	}
	return out
}
