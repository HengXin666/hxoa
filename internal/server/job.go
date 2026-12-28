package server

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

const (
	outCap         = 64 << 10 // per stream returned to the agent
	defaultTimeout = 120
	maxTimeout     = 1800
	// syncWait: a foreground exec answers within this long. A command still
	// running then keeps running as a job and the reply carries its id, so no
	// request outlives a proxy's limit (Cloudflare cuts at ~100 s with 524).
	// maxJobWait caps one /v1/job long poll for the same reason.
	maxJobWait = 50
	// pipeLinger: how long output is still read after the command exits, for
	// a background child that keeps the pipe open.
	pipeLinger = 3 * time.Second
)

// syncWait: a foreground exec answers within this long (var for tests).
var syncWait = 60 * time.Second

// cutMark stands where capBuf dropped the middle of a stream
const cutMark = "\n…[输出过长, 中间已省略]…\n"

// capBuf keeps the head and tail of a long stream: the error that ends a
// build is usually at the bottom, the command echo at the top.
type capBuf struct {
	mu        sync.Mutex
	head      bytes.Buffer
	tail      []byte
	truncated bool
}

func (c *capBuf) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	if room := outCap/2 - c.head.Len(); room > 0 {
		k := min(room, len(p))
		c.head.Write(p[:k])
		p = p[k:]
	}
	if len(p) > 0 {
		c.tail = append(c.tail, p...)
		if len(c.tail) > outCap/2 {
			c.truncated = true
			c.tail = c.tail[len(c.tail)-outCap/2:]
		}
	}
	return n, nil
}

func (c *capBuf) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.truncated {
		return c.head.String() + cutMark + string(c.tail)
	}
	return c.head.String() + string(c.tail)
}

// job is one command. Its output is read from pipes hxoad owns and it is
// waited for by pid, so a hot upgrade (handoff.go) can carry it over to the
// next hxoad image unchanged.
type job struct {
	id       string
	owner    string
	pid      int // also its process group
	stdout   *capBuf
	stderr   *capBuf
	pipes    [2]*os.File // read ends of stdout, stderr; nil once drained
	readers  sync.WaitGroup
	started  time.Time
	deadline time.Time
	done     chan struct{}
	code     int
	timedOut bool
	ended    time.Time

	mu       sync.Mutex
	finished bool
	notify   func(*job) // set when a foreground exec went to the background
	handing  bool       // readers stop and keep the pipes for the next image
	strict   bool       // runs in a strict sandbox: its processes may not reach hxoad (strict_guard.go)
	app      *ghAppRun  // the GitHub App token it runs with, masked in its output (ghapp_env.go)
}

// detach registers fn to run when the job ends. It reports false when the
// job has already ended, in which case the caller has the final result.
func (j *job) detach(fn func(*job)) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.finished {
		return false
	}
	j.notify = fn
	return true
}

func (j *job) kill() {
	select {
	case <-j.done:
	default:
		if j.pid > 0 {
			syscall.Kill(-j.pid, syscall.SIGKILL)
		}
	}
}

var jobs sync.Map // id -> *job

func shell() string {
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	return "/bin/sh"
}

func startJob(root, owner string, req *proto.ExecReq, box *execBox, app *ghAppRun, onDone func(*job)) (*job, error) {
	dir := root
	if req.Dir != "" {
		d, err := resolve(root, req.Dir, false)
		if err != nil {
			return nil, err
		}
		dir = d
	}
	t := req.Timeout
	if t <= 0 {
		t = defaultTimeout
	}
	if t > maxTimeout {
		t = maxTimeout
	}
	// a strict job's bwrap goes into the job cgroup like any exec, so the
	// sandboxed tree shares the exec limits and is killed as one on OOM
	newCmd := func() *exec.Cmd {
		cmd := exec.Command(shell(), "-lc", req.Cmd)
		cmd.Dir = dir
		cmd.Env = append(scrubEnv(os.Environ()), "HXOA=1", "GIT_TERMINAL_PROMPT=0", "PAGER=cat", "GIT_PAGER=cat", "TERM=dumb")
		if box != nil {
			cmd = exec.Command(box.argv[0], box.argv[1:]...)
			cmd.Dir, cmd.Env = dir, box.env
		}
		cmd.Env = app.env(cmd.Env)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if req.Stdin != "" {
			cmd.Stdin = strings.NewReader(req.Stdin)
		}
		return cmd
	}
	id := randHex(4)
	cg := newJobCgroup(id)
	cmd := newCmd()
	cg.apply(cmd)
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	err = cmd.Start()
	if err != nil && cg.direct() {
		cmd = newCmd() // kernel before 5.7 cannot start a process inside a cgroup
		cmd.Stdout, cmd.Stderr = outW, errW
		if err = cmd.Start(); err == nil {
			cg.adopt(cmd.Process.Pid)
		}
	}
	cg.started()
	outW.Close()
	errW.Close()
	if err != nil {
		cg.release()
		outR.Close()
		errR.Close()
		return nil, errf(proto.CodeBadRequest, err.Error())
	}
	j := &job{id: id, owner: owner, pid: cmd.Process.Pid, stdout: &capBuf{}, stderr: &capBuf{},
		pipes: [2]*os.File{outR, errR}, started: time.Now(), deadline: time.Now().Add(time.Duration(t) * time.Second), done: make(chan struct{}),
		strict: box != nil, app: app}
	jobs.Store(j.id, j)
	j.run(onDone, func() (int, error) {
		err := cmd.Wait()
		cg.release()
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), nil
		}
		return 0, err
	})
	return j, nil
}

// run reads the job's pipes, enforces its deadline and records how it ended.
// wait blocks until the process exits and returns its exit code.
func (j *job) run(onDone func(*job), wait func() (int, error)) {
	for i, p := range j.pipes {
		if p == nil {
			continue
		}
		dst := j.stdout
		if i == 1 {
			dst = j.stderr
		}
		j.readers.Add(1)
		go j.read(i, p, dst)
	}
	timer := time.AfterFunc(time.Until(j.deadline), func() {
		j.mu.Lock()
		j.timedOut = true
		j.mu.Unlock()
		syscall.Kill(-j.pid, syscall.SIGKILL)
	})
	go func() {
		code, err := wait()
		timer.Stop()
		j.lingerPipes()
		j.mu.Lock()
		j.code = code
		if err != nil {
			j.code = -1
		}
		j.ended = time.Now()
		j.finished = true
		notify := j.notify
		j.mu.Unlock()
		if onDone != nil {
			onDone(j)
		}
		close(j.done)
		if notify != nil {
			notify(j)
		}
		// forget finished jobs after a while
		time.AfterFunc(30*time.Minute, func() { jobs.Delete(j.id) })
	}()
}

func (j *job) read(i int, p *os.File, dst *capBuf) {
	defer j.readers.Done()
	buf := make([]byte, 32<<10)
	for {
		n, err := p.Read(buf)
		dst.Write(buf[:n])
		if err == nil {
			continue
		}
		j.mu.Lock()
		keep := j.handing && errors.Is(err, os.ErrDeadlineExceeded)
		if !keep {
			p.Close()
			j.pipes[i] = nil
		}
		j.mu.Unlock()
		return
	}
}

// lingerPipes waits a moment for the rest of the output, then stops reading.
func (j *job) lingerPipes() {
	ch := make(chan struct{})
	go func() { j.readers.Wait(); close(ch) }()
	select {
	case <-ch:
	case <-time.After(pipeLinger):
		j.stopReaders()
		<-ch
	}
}

func (j *job) stopReaders() {
	j.mu.Lock()
	ps := j.pipes
	j.mu.Unlock()
	for _, p := range ps {
		if p != nil {
			p.SetReadDeadline(time.Now())
		}
	}
}

func (j *job) reply() *proto.ExecReply {
	r := &proto.ExecReply{OK: true, Job: j.id}
	select {
	case <-j.done:
		r.Code = j.code
		r.OK = j.code == 0
		r.TimedOut = j.timedOut
		r.Millis = j.ended.Sub(j.started).Milliseconds()
	default:
		r.Running = true
		r.Millis = time.Since(j.started).Milliseconds()
	}
	r.Stdout = j.app.mask(j.stdout.String())
	r.Stderr = j.app.mask(j.stderr.String())
	r.Truncated = j.stdout.truncated || j.stderr.truncated
	return r
}

// doExec runs a command. A foreground one waits up to syncWait; if it is
// still running then, it becomes a job: the reply has Running and the job id,
// and onDetach runs when it ends (to tell the agent on its next call). A hot
// upgrade starting turns it into a job at once, so the request can finish.
func doExec(root, owner string, req *proto.ExecReq, onDone, onDetach func(*job)) (*proto.ExecReply, error) {
	return doExecIn(root, owner, req, nil, nil, onDone, onDetach)
}

// doExecIn is doExec started in box (a strict sandbox), or as usual when nil,
// with the GitHub App's token and identity when app is set
func doExecIn(root, owner string, req *proto.ExecReq, box *execBox, app *ghAppRun, onDone, onDetach func(*job)) (*proto.ExecReply, error) {
	if strings.TrimSpace(req.Cmd) == "" {
		return nil, errf(proto.CodeBadRequest, "命令为空")
	}
	j, err := startJob(root, owner, req, box, app, onDone)
	if err != nil {
		return nil, err
	}
	if req.Bg {
		return &proto.ExecReply{OK: true, Job: j.id, Running: true}, nil
	}
	select {
	case <-j.done:
	case <-time.After(syncWait):
		if j.detach(onDetach) {
			return j.reply(), nil
		}
		<-j.done
	case <-draining():
		if j.detach(onDetach) {
			r := j.reply()
			r.Stderr += "\n[hxoad 正在热升级, 命令转为后台 job 继续运行]"
			return r, nil
		}
		<-j.done
	}
	r := j.reply()
	r.Job = ""
	jobs.Delete(j.id)
	return r, nil
}

// killJobs stops every job a deleted token left running.
func killJobs(owner string) {
	jobs.Range(func(k, v any) bool {
		if j := v.(*job); j.owner == owner {
			j.kill()
		}
		return true
	})
}

func jobStatus(owner, id string, wait int, kill bool) (*proto.ExecReply, error) {
	v, ok := jobs.Load(id)
	if !ok || v.(*job).owner != owner {
		return nil, errf(proto.CodeNotFound, "没有这个 job: "+id)
	}
	j := v.(*job)
	if kill {
		j.kill()
		<-j.done
	} else if wait > 0 {
		select {
		case <-j.done:
		case <-time.After(time.Duration(min(wait, maxJobWait)) * time.Second):
		case <-draining():
		}
	}
	return j.reply(), nil
}
