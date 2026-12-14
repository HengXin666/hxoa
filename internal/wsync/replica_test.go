package wsync

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T, node string, hub bool) *Replica {
	t.Helper()
	root, state := t.TempDir(), t.TempDir()
	return reopen(t, Config{Root: root, State: state, Node: node, Hub: hub})
}

func reopen(t *testing.T, cfg Config) *Replica {
	t.Helper()
	r, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func write(t *testing.T, r *Replica, rel, s string, mtime time.Time) {
	t.Helper()
	p := filepath.Join(r.cfg.Root, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mtime.IsZero() {
		os.Chtimes(p, mtime, mtime)
	}
}

func read(t *testing.T, r *Replica, rel string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.cfg.Root, filepath.FromSlash(rel)))
	return string(b), err == nil
}

func scan(t *testing.T, r *Replica) int {
	t.Helper()
	n, err := r.Scan()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func kinds(r *Replica, after uint64) []Kind {
	var ks []Kind
	for _, o := range r.log.after(after) {
		ks = append(ks, o.Kind)
	}
	return ks
}

// relay moves everything from one replica to the other, as one sync round
func relay(t *testing.T, from, to *Replica, after uint64) uint64 {
	t.Helper()
	ops, next, _ := from.Since(after, to.cfg.Node, BatchBytes)
	if _, err := to.Apply(ops); err != nil {
		t.Fatal(err)
	}
	return next
}

func TestWireOpRoundTripAndValidation(t *testing.T) {
	w := WireOp{Op: Op{Seq: 3, Origin: "a", Kind: KindWrite, Path: "x/y.txt", Hash: hashOf([]byte("hi")), Size: 2, Mode: 0o644, TS: 42}, Data: []byte("hi")}
	raw, _ := json.Marshal(w)
	var back WireOp
	if err := json.Unmarshal(raw, &back); err != nil || back.Path != "x/y.txt" || string(back.Data) != "hi" || back.TS != 42 {
		t.Fatalf("round trip: %s -> %+v %v", raw, back, err)
	}
	if err := back.valid(DefaultMaxBytes); err != nil {
		t.Fatal(err)
	}
	bad := []WireOp{
		{Op: Op{Origin: "a", Kind: KindDelete, Path: "../etc/passwd", TS: 1}},
		{Op: Op{Origin: "a", Kind: KindDelete, Path: ".git/config", TS: 1}},
		{Op: Op{Origin: "a", Kind: KindDelete, Path: "a/node_modules/b", TS: 1}},
		{Op: Op{Origin: "a", Kind: KindDelete, Path: "/abs", TS: 1}},
		{Op: Op{Origin: "a", Kind: KindWrite, Path: "f", Hash: "nope", Size: 2, TS: 1}, Data: []byte("hi")},
		{Op: Op{Origin: "a", Kind: "chmod", Path: "f", TS: 1}},
	}
	for _, b := range bad {
		if b.valid(DefaultMaxBytes) == nil {
			t.Errorf("accepted %+v", b.Op)
		}
	}
}

func TestScanRecordsOrderedOpsAndSurvivesReopen(t *testing.T) {
	r := open(t, "c", false)
	write(t, r, "a.txt", "one", time.Time{})
	write(t, r, "d/b.txt", "two", time.Time{})
	if n := scan(t, r); n != 2 {
		t.Fatalf("first scan recorded %d ops", n)
	}
	if n := scan(t, r); n != 0 {
		t.Fatalf("unchanged tree recorded %d ops", n)
	}
	write(t, r, "a.txt", "one more", time.Now().Add(time.Second))
	os.Rename(filepath.Join(r.cfg.Root, "d/b.txt"), filepath.Join(r.cfg.Root, "d/c.txt"))
	scan(t, r)
	got := kinds(r, 2)
	if len(got) != 2 || got[0] != KindWrite || got[1] != KindRename {
		t.Fatalf("ops after edits: %v", got)
	}
	os.Remove(filepath.Join(r.cfg.Root, "a.txt"))
	scan(t, r)
	if got := kinds(r, 4); len(got) != 1 || got[0] != KindDelete {
		t.Fatalf("delete: %v", got)
	}
	cfg := r.cfg
	r.Close()
	r2 := reopen(t, cfg)
	if r2.log.last != 5 || len(r2.log.ops) != 5 {
		t.Fatalf("reopened log: last %d, %d ops", r2.log.last, len(r2.log.ops))
	}
	write(t, r2, "e.txt", "new", time.Time{})
	scan(t, r2)
	if o := r2.log.ops[len(r2.log.ops)-1]; o.Seq != 6 || o.Origin != "c" {
		t.Fatalf("seq after reopen: %+v", o)
	}
}

func TestReplayIsAtomicAndDoesNotEcho(t *testing.T) {
	hub, cl := open(t, "vps", true), open(t, "pc", false)
	write(t, hub, "src/main.go", "package main", time.Time{})
	write(t, hub, "old.txt", "bye", time.Time{})
	scan(t, hub)
	relay(t, hub, cl, 0)
	if s, ok := read(t, cl, "src/main.go"); !ok || s != "package main" {
		t.Fatalf("replayed content %q %v", s, ok)
	}
	if n := scan(t, cl); n != 0 {
		t.Fatalf("replayed files came back as %d local ops", n)
	}
	if ents, _ := os.ReadDir(filepath.Join(cl.cfg.Root, "src")); len(ents) != 1 {
		t.Fatalf("temp file left behind: %v", ents)
	}
	os.Remove(filepath.Join(hub.cfg.Root, "old.txt"))
	scan(t, hub)
	relay(t, hub, cl, 2)
	if _, ok := read(t, cl, "old.txt"); ok {
		t.Fatal("delete not replayed")
	}
	// the hub's log relayed back to the client carries nothing new for it
	write(t, cl, "mine.txt", "x", time.Time{})
	scan(t, cl)
	relay(t, cl, hub, 0)
	if ops, _, _ := hub.Since(0, "pc", BatchBytes); len(ops) != 3 {
		t.Fatalf("hub would send %d ops to pc, want its own 3", len(ops))
	}
	if res, _ := cl.Apply(func() []WireOp { o, _, _ := hub.Since(0, "", BatchBytes); return o }()); res.Applied != 0 {
		t.Fatalf("client applied its own op back: %+v", res)
	}
}

func TestLaterTimestampWinsAndTiesGoToHub(t *testing.T) {
	hub, cl := open(t, "vps", true), open(t, "pc", false)
	base := time.Now().Add(-time.Hour)
	write(t, hub, "f.txt", "hub old", base)
	write(t, cl, "f.txt", "pc new", base.Add(time.Minute))
	scan(t, hub)
	scan(t, cl)
	relay(t, cl, hub, 0)
	relay(t, hub, cl, 0)
	for _, r := range []*Replica{hub, cl} {
		if s, _ := read(t, r, "f.txt"); s != "pc new" {
			t.Fatalf("%s has %q, want the later pc version", r.cfg.Node, s)
		}
	}
	write(t, hub, "g.txt", "hub newer", base.Add(2*time.Minute))
	write(t, cl, "g.txt", "pc older", base.Add(time.Minute))
	scan(t, hub)
	scan(t, cl)
	relay(t, cl, hub, 1)
	relay(t, hub, cl, 1)
	for _, r := range []*Replica{hub, cl} {
		if s, _ := read(t, r, "g.txt"); s != "hub newer" {
			t.Fatalf("%s has %q, want the later hub version", r.cfg.Node, s)
		}
	}
	same := base.Add(3 * time.Minute)
	write(t, hub, "h.txt", "hub tie", same)
	write(t, cl, "h.txt", "pc tie", same)
	scan(t, hub)
	scan(t, cl)
	relay(t, cl, hub, 2)
	relay(t, hub, cl, 2)
	for _, r := range []*Replica{hub, cl} {
		if s, _ := read(t, r, "h.txt"); s != "hub tie" {
			t.Fatalf("%s has %q on a tie, want the hub's", r.cfg.Node, s)
		}
	}
}

func TestUnscannedLocalEditIsNotOverwrittenByOlderOp(t *testing.T) {
	hub, cl := open(t, "vps", true), open(t, "pc", false)
	write(t, hub, "f.txt", "hub", time.Now().Add(-time.Minute))
	scan(t, hub)
	write(t, cl, "f.txt", "pc edit not scanned yet", time.Time{})
	relay(t, hub, cl, 0)
	if s, _ := read(t, cl, "f.txt"); s != "pc edit not scanned yet" {
		t.Fatalf("older hub op overwrote a fresh local edit: %q", s)
	}
	if got := kinds(cl, 0); len(got) != 1 || got[0] != KindCreate {
		t.Fatalf("the local edit should be recorded for push: %v", got)
	}
}

func TestDeleteTombstoneBeatsOlderWrite(t *testing.T) {
	hub, cl := open(t, "vps", true), open(t, "pc", false)
	write(t, hub, "f.txt", "v1", time.Now().Add(-time.Hour))
	scan(t, hub)
	relay(t, hub, cl, 0)
	os.Remove(filepath.Join(cl.cfg.Root, "f.txt"))
	scan(t, cl)
	stale := WireOp{Op: Op{Origin: "vps", Kind: KindWrite, Path: "f.txt", Hash: hashOf([]byte("v0")), Size: 2, TS: time.Now().Add(-2 * time.Hour).UnixNano()}, Data: []byte("v0")}
	if res, err := cl.Apply([]WireOp{stale}); err != nil || res.Applied != 0 {
		t.Fatalf("older write resurrected a deleted file: %+v %v", res, err)
	}
	if _, ok := read(t, cl, "f.txt"); ok {
		t.Fatal("file came back")
	}
}

func TestIgnoredAndBigFilesStayOut(t *testing.T) {
	r := open(t, "c", false)
	r.cfg.MaxBytes = 10
	r.cfg.Exclude = []string{"dist"}
	write(t, r, "ok.txt", "small", time.Time{})
	write(t, r, "big.bin", "0123456789abcdef", time.Time{})
	write(t, r, "dist/app.js", "built", time.Time{})
	write(t, r, "node_modules/x/i.js", "dep", time.Time{})
	write(t, r, ".hxoa-sync-123", "temp", time.Time{})
	scan(t, r)
	if len(r.log.ops) != 1 || r.log.ops[0].Path != "ok.txt" {
		t.Fatalf("synced %+v", r.log.ops)
	}
	// a synced file that becomes too big leaves without a delete going out
	write(t, r, "ok.txt", "now it is too big", time.Now().Add(time.Second))
	scan(t, r)
	if len(r.log.ops) != 1 {
		t.Fatalf("growing past the limit made ops: %+v", r.log.ops[1:])
	}
}

func TestCompactionKeepsLatestPerPathAndCursorsResume(t *testing.T) {
	hub, cl := open(t, "vps", true), open(t, "pc", false)
	for i := 0; i < 5; i++ {
		write(t, hub, "f.txt", string(rune('a'+i)), time.Now().Add(time.Duration(i)*time.Second))
		scan(t, hub)
	}
	write(t, hub, "g.txt", "g", time.Time{})
	scan(t, hub)
	next := relay(t, hub, cl, 0)
	if next != 6 {
		t.Fatalf("cursor %d", next)
	}
	if err := hub.Compact(); err != nil {
		t.Fatal(err)
	}
	if len(hub.log.ops) != 2 || hub.log.ops[0].Seq != 5 {
		t.Fatalf("compacted to %+v", hub.log.ops)
	}
	// a fresh client after compaction still converges
	fresh := open(t, "pc2", false)
	relay(t, hub, fresh, 0)
	if s, _ := read(t, fresh, "f.txt"); s != "e" {
		t.Fatalf("fresh client got %q", s)
	}
	// the client's push cursor survives a restart and only new ops go out
	write(t, cl, "c.txt", "c", time.Time{})
	scan(t, cl)
	cl.setCursor(false, cl.log.last)
	cfg := cl.cfg
	cl.Close()
	cl2 := reopen(t, cfg)
	write(t, cl2, "d.txt", "d", time.Time{})
	scan(t, cl2)
	ops, _, _ := cl2.Since(cl2.cursor(false), "", BatchBytes)
	if len(ops) != 1 || ops[0].Path != "d.txt" {
		t.Fatalf("after restart would push %+v", ops)
	}
	if err := cl2.compact(); err != nil || len(cl2.log.ops) != 1 {
		t.Fatalf("client log after compact: %+v %v", cl2.log.ops, err)
	}
}

func TestStaleContentIsMarkedNotSent(t *testing.T) {
	r := open(t, "c", false)
	write(t, r, "f.txt", "v1", time.Time{})
	scan(t, r)
	write(t, r, "f.txt", "v2 changed after the op", time.Now().Add(time.Second))
	ops, _, _ := r.Since(0, "", BatchBytes)
	if len(ops) != 1 || !ops[0].Stale || ops[0].Data != nil {
		t.Fatalf("op for changed file: %+v", ops)
	}
}
