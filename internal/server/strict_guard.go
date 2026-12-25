package server

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A strict command keeps the network (git and gh need it), so its processes
// could reach the panel and the agent API on loopback. Both listeners drop
// such a connection as soon as it is accepted, before any byte is read, with
// a reset: to the client it looks as close to a closed port as TCP allows.
//
// How a connection is traced to a strict job: the client's socket is found
// in /proc/net/tcp{,6} by its address pair (its local address is the
// connection's remote one), which gives the socket inode; then the
// descendants of every running strict job's pid (the bwrap process, read from
// the ppid field of /proc/*/stat) are searched for an fd linking to that
// inode. A strict command cannot leave that tree: bwrap gives it a pid
// namespace whose init is bwrap's own child, so an orphan reparents inside
// it, never to hxoad or init. A descendant whose fds cannot be read counts as
// a match (fail closed). The scan runs only for loopback connections and only
// while a strict job is running, so other connections and owners of
// non-strict workspaces never pay for it.

// strictJobPids are the pids of running strict jobs.
func strictJobPids() []int {
	var out []int
	jobs.Range(func(_, v any) bool {
		j := v.(*job)
		j.mu.Lock()
		if j.strict && !j.finished && j.pid > 0 {
			out = append(out, j.pid)
		}
		j.mu.Unlock()
		return true
	})
	return out
}

// procParents maps each pid under root (a /proc) to its parent pid.
func procParents(root string) map[int]int {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	out := map[int]int{}
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, e.Name(), "stat"))
		if err != nil {
			continue
		}
		// pid (comm) state ppid ...; comm may hold spaces and parens
		s := string(b)
		i := strings.LastIndexByte(s, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		if len(f) < 2 {
			continue
		}
		if pp, err := strconv.Atoi(f[1]); err == nil {
			out[pid] = pp
		}
	}
	return out
}

// procDescends reports whether pid is one of tops or descends from one,
// walking the ppid chain in parents.
func procDescends(parents map[int]int, pid int, tops map[int]bool) bool {
	for i := 0; i < 4096 && pid > 1; i++ {
		if tops[pid] {
			return true
		}
		pp, ok := parents[pid]
		if !ok || pp == pid {
			return false
		}
		pid = pp
	}
	return false
}

// procTree is every pid in parents that is one of tops or under one.
func procTree(parents map[int]int, tops []int) []int {
	set := map[int]bool{}
	for _, p := range tops {
		set[p] = true
	}
	var out []int
	for pid := range parents {
		if procDescends(parents, pid, set) {
			out = append(out, pid)
		}
	}
	for _, p := range tops {
		if _, ok := parents[p]; !ok {
			out = append(out, p) // not listed (raced): still searched, unreadable counts
		}
	}
	return out
}

// procHexAddr parses an address of /proc/net/tcp{,6}: the IP as 32-bit words
// in host byte order, then the port in big-endian hex.
func procHexAddr(s string) (netip.AddrPort, bool) {
	ip, port, ok := strings.Cut(s, ":")
	if !ok {
		return netip.AddrPort{}, false
	}
	raw, err := hex.DecodeString(ip)
	if err != nil || len(raw) != 4 && len(raw) != 16 {
		return netip.AddrPort{}, false
	}
	b := make([]byte, len(raw))
	for i := 0; i < len(raw); i += 4 {
		binary.BigEndian.PutUint32(b[i:], binary.NativeEndian.Uint32(raw[i:]))
	}
	p, err := strconv.ParseUint(port, 16, 16)
	if err != nil {
		return netip.AddrPort{}, false
	}
	a, _ := netip.AddrFromSlice(b)
	return netip.AddrPortFrom(a.Unmap(), uint16(p)), true
}

// procSockInode finds the inode of the TCP socket whose local address is
// local and remote address is remote, in root/net/tcp and tcp6.
func procSockInode(root string, local, remote netip.AddrPort) (string, bool) {
	local = netip.AddrPortFrom(local.Addr().Unmap(), local.Port())
	remote = netip.AddrPortFrom(remote.Addr().Unmap(), remote.Port())
	for _, name := range []string{"tcp", "tcp6"} {
		f, err := os.Open(filepath.Join(root, "net", name))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Scan() // header
		for sc.Scan() {
			fl := strings.Fields(sc.Text())
			if len(fl) < 10 {
				continue
			}
			l, ok1 := procHexAddr(fl[1])
			r, ok2 := procHexAddr(fl[2])
			if ok1 && ok2 && l == local && r == remote && fl[9] != "0" {
				f.Close()
				return fl[9], true
			}
		}
		f.Close()
	}
	return "", false
}

// procFdHolds reports whether any of pids has an fd on socket inode; a pid
// whose fd list cannot be read sets unreadable.
func procFdHolds(root string, pids []int, inode string) (held, unreadable bool) {
	want := "socket:[" + inode + "]"
	for _, pid := range pids {
		dir := filepath.Join(root, strconv.Itoa(pid), "fd")
		ents, err := os.ReadDir(dir)
		if err != nil {
			if !os.IsNotExist(err) {
				unreadable = true
			}
			continue
		}
		for _, e := range ents {
			if l, err := os.Readlink(filepath.Join(dir, e.Name())); err == nil && l == want {
				return true, unreadable
			}
		}
	}
	return false, unreadable
}

// strictPeer decides whether the client of a loopback connection (client is
// its address, server the listener's side) belongs to a strict job in tops.
func strictPeer(root string, client, server netip.AddrPort, tops []int) bool {
	if len(tops) == 0 || !client.Addr().Unmap().IsLoopback() {
		return false
	}
	inode, ok := procSockInode(root, client, server)
	if !ok {
		return false // the client socket is already gone: nothing to answer
	}
	held, unreadable := procFdHolds(root, procTree(procParentsCached(root), tops), inode)
	return held || unreadable
}

// procParents is read again at most every 100ms while connections arrive.
var parentsCache struct {
	sync.Mutex
	root string
	at   time.Time
	m    map[int]int
}

func procParentsCached(root string) map[int]int {
	parentsCache.Lock()
	defer parentsCache.Unlock()
	if parentsCache.root == root && time.Since(parentsCache.at) < 100*time.Millisecond {
		return parentsCache.m
	}
	parentsCache.root, parentsCache.at, parentsCache.m = root, time.Now(), procParents(root)
	return parentsCache.m
}

// strictListener drops connections from strict jobs (see above).
type strictListener struct{ net.Listener }

// guardListener wraps l so strict jobs cannot connect; off Linux strict exec
// never runs, so there is nothing to guard.
func guardListener(l net.Listener) net.Listener {
	if !strictOS() {
		return l
	}
	return strictListener{l}
}

func (l strictListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return c, err
		}
		tops := strictJobPids()
		if len(tops) == 0 {
			return c, nil
		}
		client, e1 := netip.ParseAddrPort(c.RemoteAddr().String())
		server, e2 := netip.ParseAddrPort(c.LocalAddr().String())
		if e1 != nil || e2 != nil || !strictPeer("/proc", client, server, tops) {
			return c, nil
		}
		if tc, ok := c.(*net.TCPConn); ok {
			tc.SetLinger(0) // a reset, not an orderly close
		}
		c.Close()
	}
}
