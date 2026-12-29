package proto

import (
	"fmt"
	"regexp"
	"strings"
)

// AgentHeader names the sub-agent behind a request (hxoa --as or HXOA_AGENT);
// absent when none is set. Several workers sharing one token tell themselves
// apart with it.
const AgentHeader = "X-Hxoa-Agent"

// SessionHeader names the login session behind a request: parallel sessions on one token are told apart by it; clients before 2.19.0 send none.
const SessionHeader = "X-Hxoa-Session"

// ClientHeader carries the client version; clients before 2.18.0 send none.
const (
	ClientHeader = "X-Hxoa-Client"
	PlanSince    = "2.18.0" // first client with hxoa plan and hxoa step
)

// ClientVersion is a var so release builds set it with -ldflags -X.
var ClientVersion = "2.38.0"

// AtLeast compares dotted versions numerically; "" is older than any.
func AtLeast(v, min string) bool {
	a, b := strings.Split(v, "."), strings.Split(min, ".")
	if v == "" {
		return false
	}
	for i := range b {
		x, y := 0, 0
		if i < len(a) {
			fmt.Sscan(a[i], &x)
		}
		fmt.Sscan(b[i], &y)
		if x != y {
			return x > y
		}
	}
	return true
}

var agentRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,31}$`)

// ValidAgent: an agent name follows the same rule as an identity name.
func ValidAgent(s string) bool { return agentRe.MatchString(s) }

const (
	MaxSteps     = 20
	MaxStepRunes = 80
)

// SplitSteps cuts a plan on ; or ； into its steps.
func SplitSteps(s string) []string {
	return CleanSteps(strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == '；' }))
}

// CleanSteps trims each step, drops empty ones and caps count and length.
func CleanSteps(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if r := []rune(s); len(r) > MaxStepRunes {
			s = string(r[:MaxStepRunes])
		}
		out = append(out, s)
		if len(out) == MaxSteps {
			break
		}
	}
	return out
}
