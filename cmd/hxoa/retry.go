package main

import (
	"io"
	"net/http"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// retryDelays is how long to wait before each extra attempt. A tunnel
// connector dropping (a proxy node switch, an edge reconnect) loses only the
// requests in flight on it; the next attempt lands on a live connector.
var retryDelays = []time.Duration{300 * time.Millisecond, 1 * time.Second, 2500 * time.Millisecond}

// retryable reports whether a request can be sent again without effect:
// reads only. Writes and exec may already have run when the answer was lost.
func retryable(method, path string) bool {
	// a copy's push lands only on its base and reports a retry as done
	return method == http.MethodGet || path == "/v1/grep" || path == "/v1/ws/push" || path == "/v1/ws/beat"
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

// sendRetry sends the request newReq builds and reads the whole body. When
// again is true, transport errors and lost-at-the-edge answers are retried.
func sendRetry(cl *http.Client, newReq func() (*http.Request, error), again bool) (*http.Response, []byte, error) {
	for i := 0; ; i++ {
		req, err := newReq()
		if err != nil {
			return nil, nil, err
		}
		resp, err := doTracked(cl, req)
		last := !again || i == len(retryDelays)
		if err != nil {
			if last {
				return nil, nil, err
			}
		} else {
			raw, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if rerr == nil && !edgeLost(resp) || last {
				return resp, raw, rerr
			}
		}
		time.Sleep(retryDelays[i])
	}
}
