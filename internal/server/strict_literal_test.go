package server

import "testing"

// On a strict connection free text (commands, commit messages, issue bodies)
// keeps the alias as written, so nothing the AI sends out carries the secret.
func TestStrictFreeTextLiteral(t *testing.T) {
	m := newMaskSet([]MaskRule{{Secret: "Acme", Alias: "Zorb"}})
	cmd := `git commit -m "fix Zorb parser"`
	strict := &inbound{m: m, literal: true}
	if got, err := strict.text(cmd); err != nil || got != cmd {
		t.Fatalf("strict text = %q, %v; want unchanged", got, err)
	}
	loose := &inbound{m: m}
	if got, err := loose.text(cmd); err != nil || got != `git commit -m "fix Acme parser"` {
		t.Fatalf("non-strict text = %q, %v; want alias restored", got, err)
	}
}
