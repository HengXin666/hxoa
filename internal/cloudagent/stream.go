package cloudagent

import (
	"bufio"
	"context"
	"net/http"
	"strings"

	"github.com/HengXin666/hxoa/internal/proto"
)

// sseEvent is one frame of BotArk's /api/v1/events.
type sseEvent struct {
	id, typ string
	data    []byte
}

// Events reads /api/v1/events until the body ends or ctx is done. alive is
// called for every line (keepalive comments too), each for every frame.
func (c *Client) Events(ctx context.Context, lastID string, alive func(), each func(sseEvent)) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.Base+apiPrefix+"/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "text/event-stream")
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return &Error{Status: 502, Code: proto.CodeCloudAgent, Msg: "连不上云端事件流: " + strings.ReplaceAll(err.Error(), c.Token, "***")}
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return &Error{Status: 502, Code: proto.CodeCloudAgent, Msg: "云端事件流返回 " + resp.Status}
	}
	rd := bufio.NewReaderSize(resp.Body, 64<<10)
	var ev sseEvent
	var data []string
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return err
		}
		alive()
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if len(data) > 0 {
				ev.data = []byte(strings.Join(data, "\n"))
				each(ev)
			}
			ev, data = sseEvent{}, nil
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "id:"):
			ev.id = strings.TrimSpace(line[3:])
		case strings.HasPrefix(line, "event:"):
			ev.typ = strings.TrimSpace(line[6:])
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(line[5:], " "))
		}
	}
}
