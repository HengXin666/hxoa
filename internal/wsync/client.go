package wsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client syncs a replica with its hub over HTTP: scan, push own ops after
// the acknowledged cursor, pull the hub's ops after the applied cursor
// Both cursors are durable, so a broken connection resumes where it left
type Client struct {
	Rep   *Replica
	Base  string // hub's public URL
	Token string // hub's remote admin token
	Name  string // workspace name on the hub
	HTTP  *http.Client

	best int64 // smallest round trip seen this cycle, ns
}

func (c *Client) endpoint(op string) string {
	return strings.TrimRight(c.Base, "/") + "/v1/admin/sync/" + url.PathEscape(c.Name) + "/" + op
}

// Cycle runs one full round and reports what moved
func (c *Client) Cycle(ctx context.Context) (pushed, pulled int, err error) {
	if _, err := c.Rep.Scan(); err != nil {
		return 0, 0, fmt.Errorf("扫描: %w", err)
	}
	c.best = 0
	branch := c.Rep.Branch()
	for {
		ops, next, more := c.Rep.Since(c.Rep.cursor(false), "", BatchBytes)
		if len(ops) == 0 && next == c.Rep.cursor(false) {
			break
		}
		var rep PushReply
		if err := c.call(ctx, "POST", c.endpoint("push"), PushReq{Origin: c.Rep.cfg.Node, Branch: branch, Ops: ops}, &rep, &rep.Now); err != nil {
			return pushed, pulled, err
		}
		if !rep.OK {
			return pushed, pulled, errors.New(rep.Error)
		}
		pushed += len(ops)
		c.Rep.setCursor(false, next)
		if !more {
			break
		}
	}
	for {
		q := url.Values{"after": {strconv.FormatUint(c.Rep.cursor(true), 10)}, "origin": {c.Rep.cfg.Node}, "branch": {branch}}
		var rep PullReply
		if err := c.call(ctx, "GET", c.endpoint("pull")+"?"+q.Encode(), nil, &rep, &rep.Now); err != nil {
			return pushed, pulled, err
		}
		if !rep.OK {
			return pushed, pulled, errors.New(rep.Error)
		}
		if _, err := c.Rep.Apply(rep.Ops); err != nil {
			return pushed, pulled, fmt.Errorf("重放: %w", err)
		}
		pulled += len(rep.Ops)
		c.Rep.setCursor(true, rep.Next)
		if !rep.More {
			break
		}
	}
	return pushed, pulled, c.Rep.compact()
}

// call does one request and folds the hub's clock into the offset, taking
// the sample with the smallest round trip as the most trustworthy
func (c *Client) call(ctx context.Context, method, u string, in, out any, hubNow *int64) error {
	var body *bytes.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	} else {
		body = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 2 * time.Minute}
	}
	now := c.Rep.cfg.Now
	t0 := now()
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	t1 := now()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("VPS 回应 HTTP %d, 不是同步接口的 JSON (VPS 的 hxoad 可能还没升级)", resp.StatusCode)
	}
	if *hubNow > 0 {
		rtt := t1.Sub(t0).Nanoseconds()
		if c.best == 0 || rtt < c.best {
			c.best = rtt
			mid := t0.UnixNano() + rtt/2
			c.Rep.setOffset(*hubNow - mid)
		}
	}
	return nil
}

func (r *Replica) cursor(pull bool) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if pull {
		return r.meta.Pulled
	}
	return r.meta.Pushed
}

func (r *Replica) setCursor(pull bool, v uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if pull {
		r.meta.Pulled = v
	} else {
		r.meta.Pushed = v
	}
	r.dirty = true
	r.saveLocked()
}

func (r *Replica) setOffset(ns int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.meta.Offset != ns {
		r.meta.Offset = ns
		r.dirty = true
	}
}

// compact trims the log: a client keeps only what the hub has not
// acknowledged, a hub keeps the latest op per path
func (r *Replica) compact() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	floor := uint64(0)
	if !r.cfg.Hub {
		floor = r.meta.Pushed
	}
	return r.log.compact(floor)
}

// Compact is compact for the hub's own loop
func (r *Replica) Compact() error { return r.compact() }
