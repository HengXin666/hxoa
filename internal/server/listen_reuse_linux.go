//go:build linux

package server

import "syscall"

// soReusePort is SO_REUSEPORT on Linux (the syscall package leaves it out).
const soReusePort = 0xf

// reuseControl lets a new hxoad bind the agent and panel ports while the
// old one still listens on them, so an upgrade starts the new process
// first and only then stops the old one. Both sockets need SO_REUSEPORT
// and the same user; the kernel then spreads new connections over both.
func reuseControl(network, address string, c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		if serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); serr != nil {
			return
		}
		serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort, 1)
	})
	if err != nil {
		return err
	}
	return serr
}
