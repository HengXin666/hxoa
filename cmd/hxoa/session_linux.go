package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// agentProc names the nearest ancestor that is not a shell or wrapper, as
// pid:starttime, or "" when /proc cannot tell.
func agentProc() string {
	pid := os.Getppid()
	for i := 0; i < 32 && pid > 1; i++ {
		comm, ppid, start, ok := procStat(pid)
		if !ok {
			return ""
		}
		if !isWrapper(comm) {
			return fmt.Sprintf("%d:%s", pid, start)
		}
		pid = ppid
	}
	return ""
}

// procStat reads comm, parent pid and start time from /proc/<pid>/stat.
func procStat(pid int) (comm string, ppid int, start string, ok bool) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", 0, "", false
	}
	s := string(raw)
	l, r := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if l < 0 || r < l {
		return "", 0, "", false
	}
	f := strings.Fields(s[r+1:])
	if len(f) < 20 {
		return "", 0, "", false
	}
	ppid, _ = strconv.Atoi(f[1])
	return s[l+1 : r], ppid, f[19], true
}
