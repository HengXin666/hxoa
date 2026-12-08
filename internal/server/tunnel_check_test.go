package server

import (
	"bufio"
	"context"
	"io"
	"net"
	"strconv"
	"testing"
)

// staleLink answers the first request on each connection like hxoad, then cuts
// any later request on that connection mid-answer, the way a proxy drops a
// connection that sat idle between probes.
func staleLink(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	const body = `{"ok":false,"error":"令牌无效或已被删除","code":"unauthorized"}`
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				rd := bufio.NewReader(c)
				for n := 0; ; n++ {
					for {
						line, err := rd.ReadString('\n')
						if err != nil {
							return
						}
						if line == "\r\n" {
							break
						}
					}
					if n > 0 {
						io.WriteString(c, "HTTP/1.1 401")
						return
					}
					io.WriteString(c, "HTTP/1.1 401 Unauthorized\r\nContent-Type: application/json\r\nContent-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"+body)
				}
			}(c)
		}
	}()
	return "http://" + ln.Addr().String()
}

func TestProbeHelloAfterIdleConnDropped(t *testing.T) {
	url := staleLink(t) + "/v1/hello"
	for i := range 2 {
		code, body, _, err := probeHello(context.Background(), url)
		if err != nil || !isAgent(code, body) {
			t.Fatalf("probe %d: code=%d err=%v body=%q", i+1, code, err, body)
		}
	}
}
