package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWSFrameMaskRoundTrip(t *testing.T) {
	for _, n := range []int{0, 5, 125, 126, 65535, 70000} {
		p := bytes.Repeat([]byte("ab"), n/2+1)[:n]
		f := wsEncodeFrame(true, wsOpText, p, true)
		if f[1]&0x80 == 0 {
			t.Fatal("客户端帧要置掩码位")
		}
		if n >= 16 && bytes.Contains(f, p[:16]) {
			t.Fatal("负载没加掩码")
		}
		fin, op, got, err := wsReadFrame(bufio.NewReader(bytes.NewReader(f)))
		if err != nil || !fin || op != wsOpText || !bytes.Equal(got, p) {
			t.Fatalf("n=%d 往返不对: %v %v %d", n, err, fin, len(got))
		}
		u := wsEncodeFrame(true, wsOpBinary, p, false)
		if u[1]&0x80 != 0 {
			t.Fatal("服务端帧不该有掩码")
		}
	}
}

// 分片中间插 ping: 客户端拼出整条消息, 并回一个带掩码的 pong; 关闭帧给出关闭码。
func TestWSFragmentPingClose(t *testing.T) {
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()
	c := &wsConn{c: cli, br: bufio.NewReader(cli), mask: true}
	type res struct {
		op   byte
		data []byte
		err  error
	}
	out := make(chan res, 2)
	go func() {
		op, d, err := c.ReadMessage()
		out <- res{op, d, err}
		_, _, err = c.ReadMessage()
		out <- res{err: err}
	}()
	sbr := bufio.NewReader(srv)
	srv.Write(wsEncodeFrame(false, wsOpText, []byte("hel"), false))
	srv.Write(wsEncodeFrame(true, wsOpPing, []byte("x"), false))
	peek, _ := sbr.Peek(2)
	masked := peek[1]&0x80 != 0
	_, op, p, err := wsReadFrame(sbr)
	if err != nil || op != wsOpPong || string(p) != "x" || !masked {
		t.Fatalf("ping 没回带掩码的 pong: %v %d %q %v", err, op, p, masked)
	}
	srv.Write(wsEncodeFrame(false, wsOpCont, []byte("lo "), false))
	srv.Write(wsEncodeFrame(true, wsOpCont, []byte("world"), false))
	r := <-out
	if r.err != nil || r.op != wsOpText || string(r.data) != "hello world" {
		t.Fatalf("分片没拼好: %v %q", r.err, r.data)
	}
	srv.Write(wsEncodeFrame(true, wsOpClose, []byte{0x11, 0x31, 'b', 'y'}, false)) // 4401
	_, op, _, _ = wsReadFrame(sbr)                                                 // 客户端回的关闭帧
	r = <-out
	var ce *wsCloseErr
	if op != wsOpClose || !errors.As(r.err, &ce) || ce.Code != 4401 || ce.Reason != "by" {
		t.Fatalf("关闭帧不对: op=%d err=%v", op, r.err)
	}
}

func TestWSReadDeadline(t *testing.T) {
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()
	c := &wsConn{c: cli, br: bufio.NewReader(cli), mask: true}
	c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	var ne net.Error
	if _, _, err := c.ReadMessage(); !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("应读超时: %v", err)
	}
}

func TestWSDialHandshake(t *testing.T) {
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Sec-WebSocket-Version") != "13" || r.Header.Get("X-Test") != "1" {
			w.WriteHeader(400)
			return
		}
		switch mode {
		case "401":
			w.WriteHeader(401)
			return
		}
		accept := wsAcceptKey(r.Header.Get("Sec-WebSocket-Key"))
		if mode == "badaccept" {
			accept = "nope"
		}
		c, brw, _ := w.(http.Hijacker).Hijack()
		brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
		brw.Write(wsEncodeFrame(true, wsOpText, []byte("hi"), false))
		brw.Flush()
		time.Sleep(100 * time.Millisecond)
		c.Close()
	}))
	defer srv.Close()
	addr := "ws" + strings.TrimPrefix(srv.URL, "http") + "/x"
	h := http.Header{"X-Test": {"1"}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	mode = "ok"
	c, err := wsDial(ctx, addr, h)
	if err != nil {
		t.Fatal(err)
	}
	if _, d, err := c.ReadMessage(); err != nil || string(d) != "hi" {
		t.Fatalf("握手后读不到: %v %q", err, d)
	}
	c.Close()
	mode = "401"
	var he *wsHandshakeErr
	if _, err := wsDial(ctx, addr, h); !errors.As(err, &he) || he.Status != 401 {
		t.Fatalf("应报握手 401: %v", err)
	}
	mode = "badaccept"
	if _, err := wsDial(ctx, addr, h); err == nil || !strings.Contains(err.Error(), "Accept") {
		t.Fatalf("Accept 不对应失败: %v", err)
	}
}
