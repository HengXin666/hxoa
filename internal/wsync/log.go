package wsync

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"sort"
)

// opLog is the append-only, seq-ordered op log of one replica, one JSON op
// per line; Compaction drops an op once every path it touches has a later op
// (a reader after any seq still gets the latest op per path) and, on a
// client, every op the hub has acknowledged
type opLog struct {
	path string
	ops  []Op
	last uint64
	f    *os.File
}

func openLog(path string, last uint64) (*opLog, error) {
	l := &opLog{path: path, last: last}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var o Op
		// a torn last line from a crash is dropped; its change is rescanned
		if json.Unmarshal(sc.Bytes(), &o) != nil || o.Seq <= l.lastSeq() {
			continue
		}
		l.ops = append(l.ops, o)
	}
	if n := l.lastSeq(); n > l.last {
		l.last = n
	}
	if err := l.rewrite(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *opLog) lastSeq() uint64 {
	if len(l.ops) == 0 {
		return 0
	}
	return l.ops[len(l.ops)-1].Seq
}

func (l *opLog) append(o Op) (Op, error) {
	o.Seq = l.last + 1
	line, _ := json.Marshal(o)
	if _, err := l.f.Write(append(line, '\n')); err != nil {
		return o, err
	}
	l.last = o.Seq
	l.ops = append(l.ops, o)
	return o, nil
}

// after returns the ops with Seq > seq, oldest first
func (l *opLog) after(seq uint64) []Op {
	i := sort.Search(len(l.ops), func(i int) bool { return l.ops[i].Seq > seq })
	return l.ops[i:]
}

// compact drops ops at or below floor and ops superseded on all their
// paths, and rewrites the file when that removed enough to matter
func (l *opLog) compact(floor uint64) error {
	latest := map[string]uint64{}
	for _, o := range l.ops {
		for _, p := range o.paths() {
			latest[p] = o.Seq
		}
	}
	kept := l.ops[:0:0]
	for _, o := range l.ops {
		if o.Seq <= floor {
			continue
		}
		for _, p := range o.paths() {
			if latest[p] == o.Seq {
				kept = append(kept, o)
				break
			}
		}
	}
	dropped := len(l.ops) - len(kept)
	l.ops = kept
	if dropped == 0 || (dropped < 256 && dropped < len(kept)) {
		return nil
	}
	return l.rewrite()
}

func (l *opLog) rewrite() error {
	var buf bytes.Buffer
	for _, o := range l.ops {
		line, _ := json.Marshal(o)
		buf.Write(append(line, '\n'))
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, l.path); err != nil {
		return err
	}
	if l.f != nil {
		l.f.Close()
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_WRONLY, 0o600)
	l.f = f
	return err
}

func (l *opLog) close() {
	if l.f != nil {
		l.f.Close()
	}
}
