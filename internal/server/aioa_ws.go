package server

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// 最小的 RFC 6455 WebSocket 客户端, 只给 AIOA 读副本的上游连接用 (HX-AIOA #1409):
// 握手校验 Sec-WebSocket-Accept, 客户端帧加掩码, 文本/关闭/ping/pong, 分片重组。
// 不支持扩展 (permessage-deflate) 与子协议; 帧的读写函数也给测试里的假 Hub 用。

const (
	wsGUID        = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsOpCont      = 0x0
	wsOpText      = 0x1
	wsOpBinary    = 0x2
	wsOpClose     = 0x8
	wsOpPing      = 0x9
	wsOpPong      = 0xA
	wsMaxMessage  = 16 << 20
	wsMaxControl  = 125
	wsCloseNormal = 1000
)

// wsHandshakeErr: 服务端没有升级, Status 是它回的 HTTP 状态。
type wsHandshakeErr struct{ Status int }

func (e *wsHandshakeErr) Error() string {
	return fmt.Sprintf("websocket 握手失败: HTTP %d", e.Status)
}

// wsCloseErr: 对端发来关闭帧, Code 是关闭码 (没带码时为 1005)。
type wsCloseErr struct {
	Code   int
	Reason string
}

func (e *wsCloseErr) Error() string {
	return fmt.Sprintf("websocket 已关闭: %d %s", e.Code, e.Reason)
}

type wsConn struct {
	c   net.Conn
	br  *bufio.Reader
	wmu sync.Mutex
	// mask: 客户端帧要加掩码; 测试里服务端那头不加
	mask bool
}

func wsAcceptKey(key string) string {
	h := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

// wsDial 连上 ws:// 或 wss:// 地址并完成握手; header 是额外请求头 (如 Authorization)。
func wsDial(ctx context.Context, raw string, header http.Header) (*wsConn, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	secure := false
	switch u.Scheme {
	case "ws":
	case "wss":
		secure = true
	default:
		return nil, errors.New("websocket 地址要是 ws:// 或 wss://")
	}
	host := u.Host
	if u.Port() == "" {
		if secure {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	var d net.Dialer
	nc, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		nc.SetDeadline(dl)
	}
	if secure {
		tc := tls.Client(nc, &tls.Config{ServerName: u.Hostname(), NextProtos: []string{"http/1.1"}})
		if err := tc.HandshakeContext(ctx); err != nil {
			nc.Close()
			return nil, err
		}
		nc = tc
	}
	var kb [16]byte
	rand.Read(kb[:])
	key := base64.StdEncoding.EncodeToString(kb[:])
	req := &http.Request{Method: http.MethodGet, URL: u, Host: u.Host, Header: http.Header{}, ProtoMajor: 1, ProtoMinor: 1}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Key", key)
	req.Header.Set("Sec-WebSocket-Version", "13")
	if err := req.Write(nc); err != nil {
		nc.Close()
		return nil, err
	}
	br := bufio.NewReader(nc)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		nc.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		nc.Close()
		return nil, &wsHandshakeErr{Status: resp.StatusCode}
	}
	if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") || resp.Header.Get("Sec-WebSocket-Accept") != wsAcceptKey(key) {
		nc.Close()
		return nil, errors.New("websocket 握手回应不对 (Upgrade / Sec-WebSocket-Accept)")
	}
	nc.SetDeadline(time.Time{})
	return &wsConn{c: nc, br: br, mask: true}, nil
}

func (w *wsConn) Close() error { return w.c.Close() }

func (w *wsConn) SetReadDeadline(t time.Time) error { return w.c.SetReadDeadline(t) }

func (w *wsConn) WriteText(s string) error { return w.writeFrame(true, wsOpText, []byte(s)) }

// WriteClose 发关闭帧 (不等对端回)。
func (w *wsConn) WriteClose(code int, reason string) error {
	p := make([]byte, 2, 2+len(reason))
	binary.BigEndian.PutUint16(p, uint16(code))
	p = append(p, reason...)
	if len(p) > wsMaxControl {
		p = p[:wsMaxControl]
	}
	return w.writeFrame(true, wsOpClose, p)
}

func (w *wsConn) writeFrame(fin bool, op byte, payload []byte) error {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	w.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := w.c.Write(wsEncodeFrame(fin, op, payload, w.mask))
	return err
}

// wsEncodeFrame 编一帧; mask 为真时生成随机掩码并加到负载上。
func wsEncodeFrame(fin bool, op byte, payload []byte, mask bool) []byte {
	b0 := op & 0x0F
	if fin {
		b0 |= 0x80
	}
	out := []byte{b0, 0}
	n := len(payload)
	switch {
	case n < 126:
		out[1] = byte(n)
	case n <= 0xFFFF:
		out[1] = 126
		out = binary.BigEndian.AppendUint16(out, uint16(n))
	default:
		out[1] = 127
		out = binary.BigEndian.AppendUint64(out, uint64(n))
	}
	if !mask {
		return append(out, payload...)
	}
	out[1] |= 0x80
	var k [4]byte
	rand.Read(k[:])
	out = append(out, k[:]...)
	start := len(out)
	out = append(out, payload...)
	for i := range payload {
		out[start+i] ^= k[i%4]
	}
	return out
}

// wsReadFrame 读一帧原样 (有掩码就去掉)。
func wsReadFrame(br *bufio.Reader) (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(br, h[:]); err != nil {
		return
	}
	fin = h[0]&0x80 != 0
	if h[0]&0x70 != 0 {
		return false, 0, nil, errors.New("websocket: 不支持扩展位")
	}
	op = h[0] & 0x0F
	masked := h[1]&0x80 != 0
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var e [2]byte
		if _, err = io.ReadFull(br, e[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(e[:]))
	case 127:
		var e [8]byte
		if _, err = io.ReadFull(br, e[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(e[:])
	}
	if op >= wsOpClose && (n > wsMaxControl || !fin) {
		return false, 0, nil, errors.New("websocket: 控制帧不合法")
	}
	if n > wsMaxMessage {
		return false, 0, nil, errors.New("websocket: 帧太大")
	}
	var k [4]byte
	if masked {
		if _, err = io.ReadFull(br, k[:]); err != nil {
			return
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(br, payload); err != nil {
		return
	}
	if masked {
		for i := range payload {
			payload[i] ^= k[i%4]
		}
	}
	return
}

// ReadMessage 读到下一条完整的文本或二进制消息: 分片拼起来, ping 自动回 pong, pong 忽略,
// 对端关闭时回一个关闭帧并返回 *wsCloseErr。读超时由调用方用 SetReadDeadline 设。
func (w *wsConn) ReadMessage() (op byte, data []byte, err error) {
	var msgOp byte
	var buf []byte
	inMsg := false
	for {
		fin, fop, p, err := wsReadFrame(w.br)
		if err != nil {
			return 0, nil, err
		}
		switch fop {
		case wsOpPing:
			if err := w.writeFrame(true, wsOpPong, p); err != nil {
				return 0, nil, err
			}
			continue
		case wsOpPong:
			continue
		case wsOpClose:
			ce := &wsCloseErr{Code: 1005}
			if len(p) >= 2 {
				ce.Code = int(binary.BigEndian.Uint16(p))
				ce.Reason = string(p[2:])
			}
			echo := 1000
			if len(p) >= 2 {
				echo = ce.Code
			}
			w.WriteClose(echo, "")
			return 0, nil, ce
		case wsOpText, wsOpBinary:
			if inMsg {
				return 0, nil, errors.New("websocket: 分片中途来了新消息")
			}
			msgOp, buf, inMsg = fop, append([]byte(nil), p...), true
		case wsOpCont:
			if !inMsg {
				return 0, nil, errors.New("websocket: 没有开头的续帧")
			}
			if len(buf)+len(p) > wsMaxMessage {
				return 0, nil, errors.New("websocket: 消息太大")
			}
			buf = append(buf, p...)
		default:
			return 0, nil, fmt.Errorf("websocket: 未知操作码 %d", fop)
		}
		if fin {
			return msgOp, buf, nil
		}
	}
}
