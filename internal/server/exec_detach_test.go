package server

import (
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// A foreground exec past syncWait returns with a job id and keeps running;
// the detach callback fires once it ends.
func TestExecDetachesAfterSyncWait(t *testing.T) {
	old := syncWait
	syncWait = 200 * time.Millisecond
	defer func() { syncWait = old }()

	ended := make(chan *job, 1)
	r, err := doExec(t.TempDir(), "tok", &proto.ExecReq{Cmd: "echo start; sleep 1; echo end", Timeout: 10}, nil, func(j *job) { ended <- j })
	if err != nil {
		t.Fatal(err)
	}
	if !r.Running || r.Job == "" {
		t.Fatalf("want running job, got %+v", r)
	}
	select {
	case j := <-ended:
		if j.code != 0 || j.id != r.Job {
			t.Fatalf("bad job end: code %d id %s", j.code, j.id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("detach callback never fired")
	}
	out, err := jobStatus("tok", r.Job, 0, false)
	if err != nil || out.Running || out.Stdout != "start\nend\n" {
		t.Fatalf("final status %+v %v", out, err)
	}
}

// A quick foreground exec still answers in one go, with no job left behind.
func TestExecFastStaysSync(t *testing.T) {
	called := false
	r, err := doExec(t.TempDir(), "tok", &proto.ExecReq{Cmd: "echo hi"}, nil, func(*job) { called = true })
	if err != nil || r.Running || r.Job != "" || r.Stdout != "hi\n" {
		t.Fatalf("got %+v %v", r, err)
	}
	time.Sleep(50 * time.Millisecond)
	if called {
		t.Fatal("detach callback fired for a sync exec")
	}
}
