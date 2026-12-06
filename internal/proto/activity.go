package proto

import (
	"regexp"
	"strings"
)

// AgentHeader names the sub-agent behind a request (hxoa --as or HXOA_AGENT);
// absent when none is set. Several workers sharing one token tell themselves
// apart with it.
const AgentHeader = "X-Hxoa-Agent"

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
