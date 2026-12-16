package server

import (
	"testing"
	"time"
)

func TestFate(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	lane := func(last time.Duration) AgentActivity {
		return AgentActivity{ID: "t1:@s1", Tok: "t1", Space: "hxoa", Last: ago(last)}
	}
	planDone := func(v AgentActivity) AgentActivity {
		v.Steps = []ActStep{{ID: "a", State: stepDone}, {ID: "b", State: stepDone}, {ID: "x", State: stepDropped}, {State: stepPending, Src: "loose"}}
		return v
	}
	hide := func(k string, at time.Duration) fateIn {
		return fateIn{mon: MonitorState{Hidden: map[string]time.Time{k: ago(at)}}}
	}
	cases := []struct {
		name    string
		v       AgentActivity
		running bool
		in      fateIn
		want    fateStatus
		why     string
		hidden  bool
		revived bool
	}{
		{name: "working", v: lane(time.Minute), want: fateActive},
		{name: "plan done", v: planDone(lane(10 * time.Minute)), want: fateDone, why: "plan"},
		{name: "plan done hides after threshold", v: planDone(lane(31 * time.Minute)), want: fateDone, why: "plan", hidden: true},
		{name: "plan done but running", v: planDone(lane(10 * time.Minute)), running: true, want: fateActive},
		{name: "plan done but just moved", v: planDone(lane(30 * time.Second)), want: fateActive},
		{name: "plan open", v: func() AgentActivity { v := planDone(lane(10 * time.Minute)); v.Steps[1].State = stepCurrent; return v }(), want: fateActive},
		{name: "pr merged", v: func() AgentActivity {
			v := lane(10 * time.Minute)
			v.Links = []ActLink{{Num: 2}, {Num: 3, Kind: "pr", State: "merged"}, {Num: 1, State: "open"}}
			return v
		}(), want: fateDone, why: "merged"},
		{name: "newest link open", v: func() AgentActivity {
			v := lane(10 * time.Minute)
			v.Links = []ActLink{{Num: 1, State: "open"}, {Num: 3, State: "closed"}}
			return v
		}(), want: fateActive},
		{name: "logged out", v: lane(10 * time.Minute), in: fateIn{bye: map[string]bool{"t1": true}}, want: fateDone, why: "bye"},
		{name: "idle archive", v: lane(7 * time.Hour), want: fateArchived, why: "idle"},
		{name: "custom thresholds", v: lane(2 * time.Hour), in: fateIn{mon: MonitorState{IdleArchiveMin: 60}}, want: fateArchived, why: "idle"},
		{name: "dismissed lane", v: lane(time.Hour), in: hide("lane:t1:@s1", 30*time.Minute), want: fateDismissed, why: "lane"},
		{name: "dismissed connection", v: lane(time.Hour), in: hide("conn:t1", 30*time.Minute), want: fateDismissed, why: "conn"},
		{name: "dismissed workspace", v: lane(time.Hour), in: hide("space:hxoa", 30*time.Minute), want: fateDismissed, why: "space"},
		{name: "new activity revives", v: lane(time.Minute), in: hide("conn:t1", 30*time.Minute), want: fateActive, revived: true},
		{name: "restore beats older dismissal", v: lane(time.Hour), in: fateIn{mon: MonitorState{
			Hidden:   map[string]time.Time{"conn:t1": ago(50 * time.Minute)},
			Restored: map[string]time.Time{"t1:@s1": ago(10 * time.Minute)},
		}}, want: fateActive},
		{name: "restore restarts the archive clock", v: lane(8 * time.Hour), in: fateIn{mon: MonitorState{Restored: map[string]time.Time{"t1:@s1": ago(time.Hour)}}}, want: fateActive},
	}
	for _, c := range cases {
		got := fate(c.v, c.running, c.in, now)
		if got.Status != c.want || got.Why != c.why || got.Hidden != c.hidden || got.Revived != c.revived {
			t.Errorf("%s: got %+v, want %s/%s hidden=%v revived=%v", c.name, got, c.want, c.why, c.hidden, c.revived)
		}
	}
}

func TestMonitorPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Truncate(time.Second)
	if err := s.HideLanes([]string{"lane:a:@1", "conn:t9"}, at); err != nil {
		t.Fatal(err)
	}
	if err := s.RestoreLanes([]string{"lane:a:@1"}, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMonitorLimits(15, 120); err != nil {
		t.Fatal(err)
	}
	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := s2.Monitor()
	if _, ok := m.Hidden["lane:a:@1"]; ok || !m.Hidden["conn:t9"].Equal(at) || m.Restored["a:@1"].IsZero() {
		t.Fatalf("after restart: %+v", m)
	}
	if m.doneHide() != 15*time.Minute || m.idleArchive() != 2*time.Hour {
		t.Fatalf("limits: %+v", m)
	}
	if v := m.view(); len(v.Hidden) != 1 || v.Hidden[0].Key != "conn:t9" {
		t.Fatalf("view lists lane keys or misses conn: %+v", v.Hidden)
	}
}
