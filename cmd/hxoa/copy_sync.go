package main

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
	"github.com/HengXin666/hxoa/internal/wsync"
)

// pushBackoffMax caps the wait after refused pushes (the pstack gate before
// a step starts, a read-only token, the host down) or refused ops (a path
// outside the token's scope, a link).
const pushBackoffMax = 60 * time.Second

// syncer is one copy under hxoa sync: a round pulls, counts what is not
// pushed, beats with that count when it changed or every beatEvery, and
// pushes unless an earlier refusal still has it waiting.
type syncer struct {
	c      *config
	cp     *wsync.Copy
	watch  bool            // heartbeats are for sync --watch only
	shown  map[string]bool // conflicts and too-big files already printed
	said   map[string]string
	sent   int // pending in the last heartbeat the host took; -1 before one
	beatAt time.Time
	wait   time.Duration // push backoff; 0 after a push that went through
	next   time.Time
}

func newSyncer(c *config, cp *wsync.Copy, watch bool) *syncer {
	return &syncer{c: c, cp: cp, watch: watch, shown: map[string]bool{}, said: map[string]string{}, sent: -1}
}

// say prints msg unless it is what key last said, so a failure that repeats
// every round shows once.
func (s *syncer) say(key, msg string) {
	if s.said[key] != msg {
		s.said[key] = msg
		meta("%s", msg)
	}
}

func (s *syncer) round(now time.Time) (pending int) {
	unlock, err := s.cp.Lock()
	if err != nil {
		s.say("lock", "副本锁失败: "+err.Error())
		return s.sent
	}
	defer unlock()
	pulled, _, err := copyPull(s.c, s.cp)
	if err != nil {
		s.say("pull", fmt.Sprintf("拉取失败: %v", err))
	} else {
		s.said["pull"] = ""
	}
	ops, tooBig, err := copyChanges(s.cp, s.shown)
	if err != nil {
		s.say("scan", "列副本改动失败: "+err.Error())
	}
	pending = len(ops) + len(tooBig) + len(s.cp.ConflictPaths())
	s.beat(now, pending)
	applied := 0
	if len(ops) > 0 && !now.Before(s.next) {
		var left int
		var refused []wsync.Pushed
		applied, left, _, refused, err = copyPush(s.c, s.cp, ops)
		for _, x := range refused {
			s.say("refused:"+x.Path, fmt.Sprintf("没推上 %s: %s", x.Path, x.Error))
		}
		switch {
		case err != nil:
			s.backoff(now)
			s.say("push", fmt.Sprintf("推送失败, %s 后再试: %v", s.wait, err))
		case len(refused) > 0:
			s.backoff(now)
			s.say("push", fmt.Sprintf("有改动被本机拒绝, 退避重推, 最长每 %s 一次", pushBackoffMax))
		default:
			s.wait, s.next, s.said["push"] = 0, time.Time{}, ""
			for k := range s.said {
				if strings.HasPrefix(k, "refused:") {
					delete(s.said, k)
				}
			}
		}
		pending = left + len(tooBig) + len(s.cp.ConflictPaths())
		s.beat(now, pending)
	}
	if pulled+applied > 0 {
		meta("%s 拉 %d 推 %d", now.Format("15:04:05"), pulled, applied)
	}
	for _, p := range s.cp.ConflictPaths() {
		if !s.shown[p] {
			s.shown[p] = true
			printConflicts(s.cp)
		}
	}
	return pending
}

// backoff doubles the wait before the next push, from copyEvery up to pushBackoffMax.
func (s *syncer) backoff(now time.Time) {
	s.wait = min(max(2*s.wait, copyEvery), pushBackoffMax)
	s.next = now.Add(s.wait)
}

// beat tells the host pending when it changed or beatEvery has passed.
func (s *syncer) beat(now time.Time, pending int) {
	if !s.watch || pending == s.sent && now.Sub(s.beatAt) < beatEvery {
		return
	}
	if err := call(s.c, "POST", "/v1/ws/beat", nil, &proto.CopyBeat{Origin: s.cp.ID(), Dir: s.cp.Root, Pending: pending}, nil); err != nil {
		s.say("beat", fmt.Sprintf("心跳失败: %v", err))
		return
	}
	s.said["beat"] = ""
	s.sent, s.beatAt = pending, now
}

// cmdSync is hxoa sync [--watch] [dir]: one pull and push, or with --watch
// a round every 2 s until stopped.
func cmdSync(c *config, args []string) error {
	f := parse(args)
	dir := "."
	if len(f.pos) > 0 {
		dir = f.pos[0]
	}
	cp, err := openCopy(dir)
	if err != nil {
		return err
	}
	if !f.has("watch") {
		if n := newSyncer(c, cp, false).round(time.Now()); n > 0 {
			return &exitErr{3, fmt.Sprintf("%d 个改动没推上", n)}
		}
		fmt.Println("ok")
		return nil
	}
	s := newSyncer(c, cp, true)
	meta("同步 %s 每 %s 一次, Ctrl-C 停止", cp.Root, copyEvery)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	tick := time.NewTicker(copyEvery)
	defer tick.Stop()
	for {
		s.round(time.Now())
		select {
		case <-stop:
			s.next, s.beatAt = time.Time{}, time.Time{} // one last push, and the host hears the count
			if pending := s.round(time.Now()); pending > 0 {
				return &exitErr{3, fmt.Sprintf("停止时还有 %d 个改动没推上", pending)}
			}
			return nil
		case <-tick.C:
		}
	}
}
