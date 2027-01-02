// Command hxoad is the local server: it shares chosen directories with remote
// agents through a Cloudflare tunnel it manages itself, and serves an admin
// panel for choosing directories, issuing tokens and configuring the tunnel.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/HengXin666/hxoa/internal/server"
	"github.com/HengXin666/hxoa/web"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	runSyncCLI()
	runGhAppCLI()
	if len(os.Args) > 1 && os.Args[1] == "upgrade" {
		os.Exit(server.UpgradeCLI(os.Args[2:], os.Stdout))
	}
	if len(os.Args) > 1 && (os.Args[1] == "version" || os.Args[1] == "--version" || os.Args[1] == "-version") {
		fmt.Println(server.ServerVersion)
		return
	}
	data := flag.String("data", env("HXOA_DATA", defaultData()), "state directory")
	agentAddr := flag.String("agent", env("HXOA_AGENT_ADDR", "127.0.0.1:7070"), "agent API listen address (tunnel target)")
	adminAddr := flag.String("admin", env("HXOA_ADMIN_ADDR", "127.0.0.1:7071"), "panel listen address")
	adminPw := flag.String("admin-password", env("HXOA_ADMIN_PASSWORD", ""), "initial panel password for user admin, used until an account is saved in the panel")
	panelAuth := flag.String("panel-auth", env("HXOA_PANEL_AUTH", "password"), "panel auth: password (own login) | none (trust the reverse proxy in front, e.g. SafeLine 身份认证)")
	public := flag.String("public-url", env("HXOA_PUBLIC_URL", ""), "fixed public URL, overrides the managed tunnel")
	metrics := flag.String("tunnel-metrics", env("HXOA_TUNNEL_METRICS", ""), "external cloudflared metrics URL (docker sidecar)")
	quick := flag.Bool("quick-tunnel", false, "switch the managed tunnel to quick mode on start")
	version := flag.Bool("version", false, "print version")
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "hxoad: 不认识的命令 %q (子命令: version, upgrade, sync, gh-app; 不带命令就是起服务)\n", flag.Arg(0))
		os.Exit(2)
	}
	if *version {
		fmt.Println(server.ServerVersion)
		return
	}
	server.ExecStaged(*data)
	if from := server.LoadHandoff(); from != "" {
		log.Printf("从 %s 热切换到 %s", from, server.ServerVersion)
	}

	store, err := server.OpenStore(*data)
	if err != nil {
		log.Fatal(err)
	}
	host, _, _ := net.SplitHostPort(*adminAddr)
	auth, err := server.NewAuth(*data, *panelAuth, *adminPw, isLoopback(host))
	if err != nil {
		log.Fatal(err)
	}
	if !isLoopback(host) && auth.Mode == server.AuthPassword && !auth.HasAccount() {
		log.Fatal("面板监听在 " + *adminAddr + " (不只是本机), 必须设置 -admin-password 或 HXOA_ADMIN_PASSWORD, 或先在本机面板里设置账号")
	}
	if auth.Mode == server.AuthNone {
		log.Printf("面板认证: none, 由上游代理负责; 确保 %s 只能经由它访问", *adminAddr)
	}
	tun := server.NewTunnelManager(store, *agentAddr, *public, *metrics)
	if *quick && *metrics == "" {
		tun.SetMode("quick")
	} else if *metrics == "" {
		tun.Start()
	}
	go tun.Monitor()
	conns := server.NewConnStats(*data)
	var srv *server.Server
	flush := func() {
		conns.Flush()
		if srv != nil {
			srv.FlushPstore()
		}
	}
	var served []*server.Served // set once listening; read by the signal goroutine after sig
	servedReady := make(chan struct{})
	go func() {
		// the tunnel runs in its own process group, so stop it before exiting
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		select {
		case <-servedReady:
			// An upgrade may have a new hxoad listening on the same ports
			// already (SO_REUSEPORT): stop accepting and let requests in
			// flight finish instead of cutting them.
			log.Printf("收到退出信号, 停止接受新连接, 等在途请求做完 (最多 %v)", stopGrace)
			server.ShutdownAll(served, stopGrace)
		default:
		}
		tun.Halt()
		flush()
		time.Sleep(500 * time.Millisecond)
		os.Exit(0)
	}()
	upd := &server.Updater{DataDir: *data, Store: store, Before: func() { tun.Halt(); flush(); time.Sleep(500 * time.Millisecond) }}
	srv = &server.Server{Store: store, Tunnel: tun, Auth: auth, Update: upd}
	srv.Events = server.NewEventLog(filepath.Join(*data, "events"), store)
	srv.Conns = conns

	agentL, err := server.Listen("agent", *agentAddr)
	if err != nil {
		log.Fatal(err)
	}
	adminL, err := server.Listen("admin", *adminAddr)
	if err != nil {
		log.Fatal(err)
	}
	agent := &server.Served{Name: "agent", L: agentL, Grace: 20 * time.Second,
		Srv: &http.Server{Handler: srv.AgentHandler(), ReadHeaderTimeout: 10 * time.Second}}
	admin := &server.Served{Name: "admin", L: adminL, Grace: 3 * time.Second,
		Srv: &http.Server{Handler: srv.AdminHandler(web.FS()), ReadHeaderTimeout: 10 * time.Second}}
	if os.Getenv("HXOA_COLD_UPGRADE") != "1" {
		upd.Hot = &server.Handoff{DataDir: *data, Servers: []*server.Served{agent, admin}, Tunnel: tun, Flush: flush}
	}
	served = []*server.Served{agent, admin}
	close(servedReady)
	go upd.HotOnSignal()
	log.Printf("agent API on %s", *agentAddr)
	go agent.Serve()
	log.Printf("panel on http://%s", *adminAddr)
	admin.Serve()
}

// stopGrace caps how long SIGTERM waits for requests in flight, below the
// time "hxoad upgrade" and systemd wait before SIGKILL.
const stopGrace = 8 * time.Second

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func defaultData() string {
	if d, err := os.UserConfigDir(); err == nil {
		return d + "/hxoad"
	}
	return ".hxoad"
}
