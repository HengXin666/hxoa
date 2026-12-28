package server

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// procHex writes an address the way /proc/net/tcp{,6} does
func procHex(a netip.AddrPort) string {
	b := a.Addr().AsSlice()
	out := make([]byte, len(b))
	for i := 0; i < len(b); i += 4 {
		binary.NativeEndian.PutUint32(out[i:], binary.BigEndian.Uint32(b[i:]))
	}
	return strings.ToUpper(hex.EncodeToString(out)) + fmt.Sprintf(":%04X", a.Port())
}

// fakeProc builds a /proc: pids with parents, fds holding sockets, and the tcp tables
func fakeProc(t *testing.T, procs map[int]int, fds map[int][]string, tcp, tcp6 [][3]string) string {
	t.Helper()
	root := t.TempDir()
	for pid, pp := range procs {
		d := filepath.Join(root, strconv.Itoa(pid))
		os.MkdirAll(filepath.Join(d, "fd"), 0o755)
		os.WriteFile(filepath.Join(d, "stat"), []byte(fmt.Sprintf("%d (we ird) name)) S %d 1 1 0 -1", pid, pp)), 0o644)
		for i, target := range fds[pid] {
			os.Symlink(target, filepath.Join(d, "fd", strconv.Itoa(i)))
		}
	}
	os.MkdirAll(filepath.Join(root, "net"), 0o755)
	write := func(name string, rows [][3]string) {
		var b strings.Builder
		b.WriteString("  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n")
		for i, r := range rows {
			fmt.Fprintf(&b, "%4d: %s %s 01 00000000:00000000 00:00000000 00000000  1000        0 %s 1 0000000000000000 20 4 30 10 -1\n", i, r[0], r[1], r[2])
		}
		os.WriteFile(filepath.Join(root, "net", name), []byte(b.String()), 0o644)
	}
	write("tcp", tcp)
	write("tcp6", tcp6)
	return root
}

func TestProcHexAddr(t *testing.T) {
	for _, s := range []string{"127.0.0.1:7071", "[::1]:7070", "10.1.2.3:443"} {
		a := netip.MustParseAddrPort(s)
		got, ok := procHexAddr(procHex(a))
		if !ok || got != a {
			t.Fatalf("%s: %v %v", s, got, ok)
		}
	}
	// v4-mapped in tcp6 reads as plain v4
	m := netip.AddrPortFrom(netip.MustParseAddr("::ffff:127.0.0.1"), 80)
	if got, _ := procHexAddr(procHex(m)); got != netip.MustParseAddrPort("127.0.0.1:80") {
		t.Fatalf("mapped: %v", got)
	}
}

func TestStrictPeerAncestry(t *testing.T) {
	panel := netip.MustParseAddrPort("127.0.0.1:7071")
	api6 := netip.MustParseAddrPort("[::1]:7070")
	hook := netip.MustParseAddrPort("127.0.0.1:40001")  // a hook under the strict bwrap
	owner := netip.MustParseAddrPort("127.0.0.1:40002") // the owner's browser
	grand := netip.MustParseAddrPort("[::1]:40003")     // an orphan, reparented to the sandbox's init
	plain := netip.MustParseAddrPort("127.0.0.1:40004") // a non-strict job
	// 100 hxoad; 200 bwrap (strict job) > 201 init > 202 bash > 203 git > 204 hook;
	// 205 orphan under 201; 300 browser; 400 non-strict bash
	procs := map[int]int{100: 1, 200: 100, 201: 200, 202: 201, 203: 202, 204: 203, 205: 201, 300: 1, 400: 100}
	fds := map[int][]string{
		204: {"/dev/null", "pipe:[1]", "socket:[9001]"},
		205: {"socket:[9003]"},
		300: {"socket:[9002]"},
		400: {"socket:[9004]"},
	}
	root := fakeProc(t, procs, fds,
		[][3]string{{procHex(hook), procHex(panel), "9001"}, {procHex(owner), procHex(panel), "9002"}, {procHex(plain), procHex(panel), "9004"},
			{procHex(panel), procHex(hook), "7777"}},
		[][3]string{{procHex(grand), procHex(api6), "9003"}})
	tops := []int{200}
	cases := []struct {
		name   string
		client netip.AddrPort
		server netip.AddrPort
		want   bool
	}{
		{"hook in the sandbox", hook, panel, true},
		{"orphan in the sandbox, over v6", grand, api6, true},
		{"owner's browser", owner, panel, false},
		{"non-strict job", plain, panel, false},
		{"unknown socket", netip.MustParseAddrPort("127.0.0.1:49999"), panel, false},
		{"not loopback", netip.MustParseAddrPort("203.0.113.9:40001"), panel, false},
	}
	for _, c := range cases {
		parentsCache.Lock()
		parentsCache.root = ""
		parentsCache.Unlock()
		if got := strictPeer(root, c.client, c.server, tops); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
	if strictPeer(root, hook, panel, nil) {
		t.Error("no strict job running: nothing is refused")
	}
	// a sandbox process whose fds cannot be read counts as the client (fail closed)
	if os.Geteuid() != 0 {
		os.Chmod(filepath.Join(root, "202", "fd"), 0)
		defer os.Chmod(filepath.Join(root, "202", "fd"), 0o755)
		parentsCache.Lock()
		parentsCache.root = ""
		parentsCache.Unlock()
		if !strictPeer(root, owner, panel, tops) {
			t.Error("unreadable sandbox fds must refuse")
		}
	}
	// a top not listed in the table (raced) is still searched
	if got := procTree(map[int]int{1: 0}, []int{77}); len(got) != 1 || got[0] != 77 {
		t.Errorf("procTree: %v", got)
	}
}

// A real listener: a process registered as a strict job is reset on connect,
// the same command unregistered is served
func TestStrictListenerLive(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	if _, err := os.Stat("/proc/net/tcp"); err != nil {
		t.Skip("no /proc/net/tcp")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gl := guardListener(l)
	defer gl.Close()
	go func() {
		for {
			c, err := gl.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("hi\n"))
			c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	run := func(strict bool) string {
		cmd := exec.Command(bash, "-c", fmt.Sprintf("sleep 0.3; exec 3<>/dev/tcp/127.0.0.1/%d && head -c2 <&3", port))
		out, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		j := &job{id: "strict-live-" + strconv.FormatBool(strict), pid: cmd.Process.Pid, strict: strict, done: make(chan struct{})}
		jobs.Store(j.id, j)
		defer jobs.Delete(j.id)
		r := bufio.NewReader(out)
		got, _ := r.ReadString('\n')
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
		}
		return got
	}
	if got := run(false); got != "hi" {
		t.Fatalf("non-strict process not served: %q", got)
	}
	if got := run(true); got != "" {
		t.Fatalf("strict process was served: %q", got)
	}
}

// With bwrap on the machine: an allowed command runs and writes in the
// workspace, hxoad's data dir and other workspaces are empty inside
func TestStrictBwrapLive(t *testing.T) {
	if !strictOS() || bwrapPath() == "" {
		t.Skip("no bwrap here: covered by the decision tests")
	}
	if err := exec.Command(bwrapPath(), "--ro-bind", "/", "/", "true").Run(); err != nil {
		t.Skipf("bwrap cannot run here: %v", err)
	}
	s, ws, tok := strictWS(t)
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, "o.txt"), []byte("x"), 0o644)
	s.Store.AddWorkspace("other", other, false, true)
	code, body, _ := strictCall(t, s, tok, false, "/v1/exec", execBody("git status --short && echo ok > made.txt"))
	if code != 200 || !strings.Contains(body, "config.env") {
		t.Fatalf("allowed command: %d %s", code, body)
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Path, "made.txt")); string(b) != "ok\n" {
		t.Fatalf("write in the workspace: %q", b)
	}
	c := &reqCtx{root: ws.Path, ws: ws}
	box, err := s.strictBox(c, &proto.ExecReq{Cmd: "git status"})
	if err != nil {
		t.Fatal(err)
	}
	box.argv[len(box.argv)-1] = "ls -A " + s.Store.DataDir() + " " + other + "; echo end"
	out, err := exec.Command(box.argv[0], box.argv[1:]...).CombinedOutput()
	if err != nil || strings.Contains(string(out), "state.json") || strings.Contains(string(out), "o.txt") || !strings.Contains(string(out), "end") {
		t.Fatalf("hidden dirs visible: %v %s", err, out)
	}
	// a process inside the sandbox (a hook, say) is reset by a guarded listener
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gl := guardListener(l)
	defer gl.Close()
	served := make(chan bool, 4)
	go func() {
		for {
			c, err := gl.Accept()
			if err != nil {
				return
			}
			served <- true
			c.Write([]byte("hi\n"))
			c.Close()
		}
	}()
	box, _ = s.strictBox(c, &proto.ExecReq{Cmd: "git status"})
	box.argv[len(box.argv)-1] = fmt.Sprintf("sleep 0.3; exec 3<>/dev/tcp/127.0.0.1/%d && head -c2 <&3; echo end", l.Addr().(*net.TCPAddr).Port)
	ctl, _ := doExecIn(ws.Path, "tok", &proto.ExecReq{Cmd: box.argv[len(box.argv)-1], Timeout: 10}, nil, nil, nil, nil)
	if !strings.Contains(ctl.Stdout, "hi") {
		t.Fatalf("control: a plain job must be served: %+v", ctl)
	}
	<-served
	r, err := doExecIn(ws.Path, "tok", &proto.ExecReq{Cmd: "x", Timeout: 10}, box, nil, nil, nil)
	if err != nil || strings.Contains(r.Stdout, "hi") || len(served) != 0 {
		t.Fatalf("sandboxed process reached the listener: %v %+v", err, r)
	}
}
