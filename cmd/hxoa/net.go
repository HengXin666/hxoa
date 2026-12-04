package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// netState is what this client tells hxoad about its link on the next
// request: the time its last answer spent outside hxoad, and requests that
// got no answer at all, which hxoad otherwise never sees.
type netState struct {
	RTT  int64  `json:"rtt"` // -1: nothing to report
	Fail int    `json:"fail"`
	Why  string `json:"why,omitempty"`
}

func netPath() string { return strings.TrimSuffix(mainCfgPath(), ".json") + ".net.json" }

func loadNet() netState {
	s := netState{RTT: -1}
	if b, err := os.ReadFile(netPath()); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func saveNet(s netState) {
	b, _ := json.Marshal(s)
	tmp := fmt.Sprintf("%s.%d", netPath(), os.Getpid())
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, netPath())
	}
}

// netHeader attaches the pending report to req.
func netHeader(req *http.Request, s netState) {
	var parts []string
	if s.RTT >= 0 {
		parts = append(parts, "rtt="+strconv.FormatInt(s.RTT, 10))
	}
	if s.Fail > 0 {
		parts = append(parts, "fail="+strconv.Itoa(s.Fail), "why="+s.Why)
	}
	if len(parts) > 0 {
		req.Header.Set(proto.NetHeader, strings.Join(parts, ";"))
	}
}

// doTracked sends req and records how the link did for the next report.
func doTracked(cl *http.Client, req *http.Request) (*http.Response, error) {
	s := loadNet()
	netHeader(req, s)
	t0 := time.Now()
	resp, err := cl.Do(req)
	if err != nil {
		s.Fail++
		s.Why = failKind(err)
		saveNet(s)
		return nil, err
	}
	took, ok := strconv.ParseInt(resp.Header.Get(proto.TookHeader), 10, 64)
	if ok != nil {
		// no answer from hxoad itself: the tunnel or its edge replied (502, 530 ...)
		s.Fail++
		s.Why = "edge" + strconv.Itoa(resp.StatusCode)
		saveNet(s)
		return resp, nil
	}
	saveNet(netState{RTT: max(time.Since(t0).Milliseconds()-took, 0)})
	return resp, nil
}

func failKind(err error) string {
	var ne net.Error
	var dns *net.DNSError
	var op *net.OpError
	switch {
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case strings.Contains(err.Error(), "connection refused"):
		return "refused"
	case strings.Contains(err.Error(), "EOF"), strings.Contains(err.Error(), "reset"):
		return "reset"
	case errors.As(err, &op):
		return op.Op
	}
	return "other"
}
