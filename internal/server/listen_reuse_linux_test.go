//go:build linux

package server

import (
	"errors"
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

// TestListenReusePortTwice: an old and a new hxoad can both listen on the
// same port during an upgrade, and both accept connections.
func TestListenReusePortTwice(t *testing.T) {
	a, err := listenReuse("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	addr := a.Addr().String()
	b, err := listenReuse(addr)
	if err != nil {
		t.Fatalf("second listen on %s: %v", addr, err)
	}
	defer b.Close()
	// closing the old one leaves the port served by the new one
	a.Close()
	go func() {
		if c, err := b.Accept(); err == nil {
			c.Close()
		}
	}()
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("dial after the first listener closed: %v", err)
	}
	c.Close()
}

// TestListenRetriesWhileHeld: a port held without SO_REUSEPORT (an hxoad
// from before it) is retried until it frees, and given up after bindWait.
func TestListenRetriesWhileHeld(t *testing.T) {
	defer func(r, w time.Duration) { bindRetry, bindWait = r, w }(bindRetry, bindWait)
	bindRetry = 20 * time.Millisecond

	old, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := old.Addr().String()
	bindWait = 200 * time.Millisecond
	if l, err := listenReuse(addr); err == nil || !errors.Is(err, syscall.EADDRINUSE) {
		if l != nil {
			l.Close()
		}
		t.Fatalf("held port: want EADDRINUSE after bindWait, got %v", err)
	}

	bindWait = 5 * time.Second
	go func() { time.Sleep(300 * time.Millisecond); old.Close() }()
	start := time.Now()
	l, err := listenReuse(addr)
	if err != nil {
		t.Fatalf("want the bind once the port frees, got %v", err)
	}
	l.Close()
	if d := time.Since(start); d < 250*time.Millisecond {
		t.Fatalf("bound after %v, before the old listener closed", d)
	}
}

func TestPidListens(t *testing.T) {
	a, err := listenReuse("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if !pidListens(os.Getpid(), []string{a.Addr().String()}) {
		t.Fatalf("this process listens on %s", a.Addr())
	}
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := free.Addr().String()
	free.Close()
	if pidListens(os.Getpid(), []string{a.Addr().String(), addr}) {
		t.Fatalf("%s is not listened on", addr)
	}
}
