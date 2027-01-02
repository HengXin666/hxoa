//go:build !linux

package server

import "syscall"

// reuseControl sets nothing outside Linux: SO_REUSEPORT means something
// else on the BSDs and macOS, and the overlapping start is Linux only.
func reuseControl(network, address string, c syscall.RawConn) error { return nil }
