package main

import (
	"io"
	"net/http"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// defaultRetryDelays is how long to wait before each extra attempt. A tunnel
// connector dropping (a proxy node switch, a Wi-Fi change, an edge reconnect)
// loses the requests in flight on it, and cloudflared needs 10 to 30 s to
// register again, so the waits add up to about 32 s.
var defaultRetryDelays = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 15 * time.Second}

var retryDelays = defaultRetryDelays

// retryPolicy says which lost answers a request may be sent again after.
type retryPolicy int

const (
	// retryUndelivered: only a 530, the edge saying no connector took the
	// request, so it never reached hxoad. Exec and blind writes.
	retryUndelivered retryPolicy = iota
	// retryLost: any lost answer. Reads, and writes a version guard makes
	// land at most once: a retry of one that landed gets a conflict.
	retryLost
)

// retryFor picks the policy for one request.
func retryFor(method, path string, body any) retryPolicy {
	// a copy's push lands only on its base and reports a retry as done
	if method == http.MethodGet || path == "/v1/grep" || path == "/v1/mkdir" || path == "/v1/ws/push" || path == "/v1/ws/beat" {
		return retryLost
	}
	if guarded(body) {
		return retryLost
	}
	return retryUndelivered
}

// guarded reports a write that names the version it expects, or "new".
func guarded(body any) bool {
	var g string
	switch r := body.(type) {
	case *proto.WriteReq:
		g = r.IfMatch
	case *proto.PatchReq:
		g = r.IfMatch + r.RangeMatch
	case *proto.RmReq:
		g = r.IfMatch
	case *proto.MvReq:
		g = r.IfMatch
	}
	return g != "" && g != "*"
}

// edgeLost reports an answer that came from the tunnel or its edge instead of
// hxoad (no took header) with a status that means the origin was unreachable.
func edgeLost(resp *http.Response) bool {
	if resp.Header.Get(proto.TookHeader) != "" {
		return false
	}
	switch resp.StatusCode {
	case 502, 503, 504, 520, 521, 522, 523, 524, 530:
		return true
	}
	return false
}

// undelivered reports the edge answering that no tunnel connector was there.
func undelivered(resp *http.Response) bool {
	return resp.StatusCode == 530 && resp.Header.Get(proto.TookHeader) == ""
}

// sendRetry sends the request newReq builds and reads the whole body,
// sending it again after the lost answers the policy allows. retried is true
// when an earlier attempt's answer was lost, so it may have landed.
func sendRetry(cl *http.Client, newReq func() (*http.Request, error), p retryPolicy) (resp *http.Response, raw []byte, retried bool, err error) {
	for i := 0; ; i++ {
		req, err := newReq()
		if err != nil {
			return nil, nil, retried, err
		}
		resp, err := doTracked(cl, req)
		last := i == len(retryDelays)
		if err != nil {
			if last || p != retryLost {
				return nil, nil, retried, err
			}
		} else {
			raw, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			again := rerr != nil || edgeLost(resp)
			if p == retryUndelivered {
				again = rerr == nil && undelivered(resp)
			}
			if !again || last {
				return resp, raw, retried, rerr
			}
		}
		retried = retried || p == retryLost
		time.Sleep(retryDelays[i])
	}
}
