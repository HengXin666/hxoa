package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
)

// tunProc is the tunnel program supervise runs right now.
type tunProc struct {
	pid     int
	out     *os.File // its stdout and stderr
	sig     string
	since   time.Time
	handing bool
	watched chan struct{} // closed when watch stops reading out
}

// tunnelSnap is the running tunnel program as handed to the next image.
type tunnelSnap struct {
	PID   int       `json:"pid"`
	FD    int       `json:"fd"`
	Sig   string    `json:"sig"`
	Since time.Time `json:"since"`
	URL   string    `json:"url"`
	State string    `json:"state"`
	Net   string    `json:"net,omitempty"`
}

// sig identifies the command line, so a new image only adopts a program it
// would have started the same way itself.
func (sp runSpec) sig() string {
	h := sha256.Sum256([]byte(sp.name + "\x00" + strings.Join(sp.args, "\x00") + "\x00" + strings.Join(sp.env, "\x00")))
	return hex.EncodeToString(h[:8])
}

func (m *TunnelManager) setProc(p *tunProc) {
	if p != nil {
		p.watched = make(chan struct{})
	}
	m.mu.Lock()
	if m.proc != nil && m.proc.watched != nil {
		select {
		case <-m.proc.watched:
		default:
			close(m.proc.watched)
		}
	}
	m.proc = p
	m.mu.Unlock()
}

// watchDone tells snapshot that watch has stopped reading.
func (m *TunnelManager) watchDone() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.proc; p != nil {
		select {
		case <-p.watched:
		default:
			close(p.watched)
		}
	}
}

// handing reports whether a read error on the program's output is the
// handoff stopping the reader, not the program going away.
func (m *TunnelManager) handing() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.proc != nil && m.proc.handing
}

// snapshot stops reading the tunnel program's output and describes it for
// the next image. The program keeps running: nothing cancels its context.
func (m *TunnelManager) snapshot() *tunnelSnap {
	m.mu.Lock()
	p := m.proc
	if p == nil {
		m.mu.Unlock()
		return nil
	}
	p.handing = true
	m.mu.Unlock()
	p.out.SetReadDeadline(time.Now())
	select {
	case <-p.watched:
	case <-time.After(2 * time.Second):
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return &tunnelSnap{PID: p.pid, FD: rawFD(p.out), Sig: p.sig, Since: p.since, URL: m.url, State: m.state, Net: m.netdesc}
}

// takeOver returns the program the previous image left, when sp would
// start the same one; any other is stopped, so two tunnels never run.
func (m *TunnelManager) takeOver(sp runSpec) *tunnelSnap {
	t := inherited.Tunnel
	inherited.Tunnel = nil
	if t == nil {
		return nil
	}
	if sp.name != "" && t.Sig == sp.sig() {
		return t
	}
	syscall.Kill(-t.PID, syscall.SIGTERM)
	syscall.Close(t.FD)
	go waitPID(t.PID)
	return nil
}

// runAdopted watches a program the previous image started until it exits.
func (m *TunnelManager) runAdopted(ctx context.Context, sp runSpec, t *tunnelSnap) (time.Time, error) {
	syscall.CloseOnExec(t.FD)
	syscall.SetNonblock(t.FD, true)
	out := os.NewFile(uintptr(t.FD), "tunnel")
	m.mu.Lock()
	m.url, m.state, m.netdesc = t.URL, t.State, t.Net
	m.mu.Unlock()
	m.logLine(fmt.Sprintf("热升级: 接手正在运行的 %s (pid %d), 不重连", sp.name, t.PID))
	m.setProc(&tunProc{pid: t.PID, out: out, sig: t.Sig, since: t.Since})
	exited := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			syscall.Kill(-t.PID, syscall.SIGTERM)
			select {
			case <-exited:
			case <-time.After(5 * time.Second):
				syscall.Kill(-t.PID, syscall.SIGKILL)
			}
		case <-exited:
		}
	}()
	go m.watch(sp, out)
	code, err := waitPID(t.PID)
	close(exited)
	if !m.handing() {
		out.Close()
	}
	m.setProc(nil)
	if err == nil && code != 0 {
		err = errors.New("exit status " + fmt.Sprint(code))
	}
	return t.Since, err
}
