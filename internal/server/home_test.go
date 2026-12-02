package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A project workspace paired with a home repo: its tokens get a same-named
// token there on demand, the prompt carries both logins, and the pairing is
// cleaned up when the project token, the pairing, or the home repo goes.
func TestHomeRepoPairing(t *testing.T) {
	s, root := remoteServer(t)
	for _, d := range []string{"home", "proj", "other"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	home, _ := s.Store.AddWorkspaceKind("home", filepath.Join(root, "home"), false, true, true)
	proj, _ := s.Store.AddWorkspace("proj", filepath.Join(root, "proj"), false, true)
	other, _ := s.Store.AddWorkspace("other", filepath.Join(root, "other"), false, true)

	str := func(v string) *string { return &v }
	if _, err := s.Store.UpdateWorkspace(proj.ID, nil, nil, nil, str(proj.ID)); err == nil {
		t.Fatal("paired with itself")
	}
	if _, err := s.Store.UpdateWorkspace(proj.ID, nil, nil, nil, str(home.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.UpdateWorkspace(home.ID, nil, nil, nil, str(other.ID)); err == nil {
		t.Fatal("a home repo got a home repo of its own")
	}
	if _, err := s.Store.UpdateWorkspace(other.ID, nil, nil, nil, str(proj.ID)); err == nil {
		t.Fatal("chained home repos")
	}

	a, _ := s.Store.AddToken(proj.ID, "a")
	p := s.Prompt(s.Store.Workspace(proj.ID), a)
	ht, hw, err := s.Store.HomeToken(a)
	if err != nil || ht == nil || hw.ID != home.ID || ht.Label != "a" || !ht.Auto {
		t.Fatalf("home token: %+v %+v %v", ht, hw, err)
	}
	if !strings.Contains(p, "--login "+a.Secret) || !strings.Contains(p, "HXOA_PROFILE=home hxoa --base") || !strings.Contains(p, "--login "+ht.Secret) {
		t.Fatalf("prompt:\n%s", p)
	}
	if again, _, _ := s.Store.HomeToken(a); again.ID != ht.ID {
		t.Fatal("pairing not stable")
	}

	// a second project's same-named identity gets its own home token, so the
	// panel and observability can tell the two projects apart
	s.Store.UpdateWorkspace(other.ID, nil, nil, nil, str(home.ID))
	a2, _ := s.Store.AddToken(other.ID, "a")
	h2, _, _ := s.Store.HomeToken(a2)
	if h2.ID == ht.ID || h2.Label != "a" {
		t.Fatalf("second project shares the home token: %+v", h2)
	}

	// an auto token goes with the last project token pointing at it
	s.Store.DeleteToken(a.ID)
	if tok, _ := s.Store.TokenByID(ht.ID); tok != nil {
		t.Fatal("orphaned auto token kept")
	}
	if tok, _ := s.Store.TokenByID(h2.ID); tok == nil {
		t.Fatal("other project's home token dropped")
	}
	s.Store.DeleteToken(a2.ID)

	// a token made by hand in the home repo is adopted and never removed
	manual, _ := s.Store.AddToken(home.ID, "b")
	b, _ := s.Store.AddToken(proj.ID, "b")
	if hb, _, _ := s.Store.HomeToken(b); hb.ID != manual.ID {
		t.Fatal("manual token not adopted")
	}
	s.Store.UpdateWorkspace(proj.ID, nil, nil, nil, str(""))
	if tok, _ := s.Store.TokenByID(manual.ID); tok == nil {
		t.Fatal("manual token removed on unpair")
	}
	if strings.Contains(s.Prompt(s.Store.Workspace(proj.ID), b), "HXOA_PROFILE=home") {
		t.Fatal("unpaired prompt still has the home login")
	}

	// removing the home repo unpairs every project
	s.Store.UpdateWorkspace(proj.ID, nil, nil, nil, str(home.ID))
	s.Store.DeleteWorkspace(home.ID)
	if w := s.Store.Workspace(proj.ID); w.Home != "" {
		t.Fatal("pairing to a removed home repo kept")
	}
}
