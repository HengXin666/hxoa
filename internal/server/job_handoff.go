package server

import (
	"os"
	"syscall"
	"time"
)

// jobSnap is a job as handed to the next hxoad image.
type jobSnap struct {
	ID       string    `json:"id"`
	Owner    string    `json:"owner"`
	PID      int       `json:"pid"`
	Started  time.Time `json:"started"`
	Deadline time.Time `json:"deadline"`
	FDs      [2]int    `json:"fds"` // stdout, stderr read ends; -1 when drained
	Out      capSnap   `json:"out"`
	Err      capSnap   `json:"err"`
	Detached bool      `json:"detached,omitempty"`
	Done     bool      `json:"done,omitempty"`
	Code     int       `json:"code,omitempty"`
	TimedOut bool      `json:"timed_out,omitempty"`
	Ended    time.Time `json:"ended,omitzero"`
	Strict   bool      `json:"strict,omitempty"` // a strict sandbox, still guarded after the upgrade
}

type capSnap struct {
	Head      string `json:"head"`
	Tail      string `json:"tail"`
	Truncated bool   `json:"truncated,omitempty"`
}

func (c *capBuf) snap() capSnap {
	c.mu.Lock()
	defer c.mu.Unlock()
	return capSnap{c.head.String(), string(c.tail), c.truncated}
}

func (s capSnap) buf() *capBuf {
	c := &capBuf{tail: []byte(s.Tail), truncated: s.Truncated}
	c.head.WriteString(s.Head)
	return c
}

// jobNotify tells a job's owner that a job carried over from the previous
// image has ended, as the exec handler does for its own detached jobs.
var jobNotify func(owner string, j *job)

// snapshotJobs stops reading every job's output and describes the jobs, with
// the pipe fds the next image keeps reading. Results not yet fetched go too.
func snapshotJobs() (out []jobSnap, fds []int) {
	jobs.Range(func(_, v any) bool {
		j := v.(*job)
		j.mu.Lock()
		j.handing = true
		j.mu.Unlock()
		j.stopReaders()
		j.readers.Wait()
		j.mu.Lock()
		defer j.mu.Unlock()
		s := jobSnap{ID: j.id, Owner: j.owner, PID: j.pid, Started: j.started, Deadline: j.deadline, FDs: [2]int{-1, -1},
			Out: j.stdout.snap(), Err: j.stderr.snap(), Detached: j.notify != nil, Strict: j.strict}
		if j.finished {
			s.Done, s.Code, s.TimedOut, s.Ended = true, j.code, j.timedOut, j.ended
		} else {
			for i, p := range j.pipes {
				if p != nil {
					s.FDs[i] = rawFD(p)
					fds = append(fds, s.FDs[i])
				}
			}
		}
		out = append(out, s)
		return true
	})
	return out, fds
}

// adoptJobs takes over the jobs the previous image left: same PID, so their
// processes are still our children and are waited for by pid.
func adoptJobs(ss []jobSnap) {
	for _, s := range ss {
		j := &job{id: s.ID, owner: s.Owner, pid: s.PID, stdout: s.Out.buf(), stderr: s.Err.buf(),
			started: s.Started, deadline: s.Deadline, done: make(chan struct{}), strict: s.Strict}
		jobs.Store(j.id, j)
		if s.Done {
			j.code, j.timedOut, j.ended, j.finished = s.Code, s.TimedOut, s.Ended, true
			close(j.done)
			time.AfterFunc(max(time.Until(s.Ended.Add(30*time.Minute)), time.Minute), func() { jobs.Delete(j.id) })
			continue
		}
		for i, fd := range s.FDs {
			if fd >= 0 {
				syscall.CloseOnExec(fd)
				syscall.SetNonblock(fd, true)
				j.pipes[i] = os.NewFile(uintptr(fd), "job-"+s.ID)
			}
		}
		if s.Detached {
			owner := s.Owner
			j.notify = func(j *job) {
				if jobNotify != nil {
					jobNotify(owner, j)
				}
			}
		}
		j.run(nil, func() (int, error) { return waitPID(s.PID) })
	}
}

// waitPID waits for a child by pid and returns its exit code (-1 when killed).
func waitPID(pid int) (int, error) {
	var ws syscall.WaitStatus
	for {
		_, err := syscall.Wait4(pid, &ws, 0, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return -1, err
		}
		if ws.Signaled() {
			return -1, nil
		}
		return ws.ExitStatus(), nil
	}
}
