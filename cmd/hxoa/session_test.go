package main

import "testing"

func TestSessionPerAgentProcess(t *testing.T) {
	a, b := mixSession("abcd1234", "100:5"), mixSession("abcd1234", "200:9")
	if a == b || a == "abcd1234" {
		t.Fatalf("two agents share a session: %s %s", a, b)
	}
	if mixSession("abcd1234", "100:5") != a {
		t.Fatal("one agent got two sessions")
	}
	if mixSession("abcd1234", "") != "abcd1234" {
		t.Fatal("no process info must keep the login session")
	}
}

func TestSessionEnvWins(t *testing.T) {
	t.Setenv("HXOA_SESSION", "w1")
	if s, err := sessionFor("abcd1234"); err != nil || s != "w1" {
		t.Fatalf("got %q %v", s, err)
	}
	t.Setenv("HXOA_SESSION", "bad id")
	if _, err := sessionFor("abcd1234"); err == nil {
		t.Fatal("invalid HXOA_SESSION accepted")
	}
}

func TestWrappersSkipped(t *testing.T) {
	for _, c := range []string{"bash", "nice", "codex-linux-san", "timeout"} {
		if !isWrapper(c) {
			t.Fatal(c)
		}
	}
	for _, c := range []string{"node", "claude", "python3"} {
		if isWrapper(c) {
			t.Fatal(c)
		}
	}
}
