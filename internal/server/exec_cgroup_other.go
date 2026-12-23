//go:build !linux

package server

import "os/exec"

func execLimited() bool    { return false }
func execLimitErr() string { return "只有 Linux 支持 cgroup 限额" }

type jobCG struct{}

func newJobCgroup(string) jobCG { return jobCG{} }
func (jobCG) apply(*exec.Cmd)   {}
func (jobCG) adopt(int)         {}
func (jobCG) direct() bool      { return false }
func (jobCG) started()          {}
func (jobCG) release()          {}
