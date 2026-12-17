//go:build !linux

package main

// agentProc: without /proc parallel agents set HXOA_SESSION themselves.
func agentProc() string { return "" }
