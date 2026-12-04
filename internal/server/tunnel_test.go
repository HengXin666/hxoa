package server

import (
	"slices"
	"strings"
	"testing"
)

func TestReachStats(t *testing.T) {
	dir := t.TempDir()
	r := newReach(dir)
	for i := 0; i < 8; i++ {
		r.Record("quick", CheckStep{OK: true, MS: 150})
	}
	r.Record("quick", CheckStep{OK: false, Detail: "530"})
	r.Record("quick", CheckStep{OK: false, Detail: "530"})
	rep := r.Report()
	if len(rep.Paths) != 1 || rep.Down == nil || rep.Last.OK {
		t.Fatalf("%+v", rep)
	}
	w := rep.Paths[0].Windows["1h"]
	if w.N != 10 || w.OK != 8 || w.Drops != 1 || w.Avail != 0.8 || w.P50MS != 200 || w.AvgMS != 150 {
		t.Fatalf("%+v", w)
	}
	r.Record("quick", CheckStep{OK: true, MS: 90})
	if rep := r.Report(); rep.Down != nil {
		t.Fatal("down after recovery")
	}
	r.mu.Lock()
	r.saveLocked()
	r.mu.Unlock()
	if back := newReach(dir).Report(); back.Paths[0].Windows["30d"].N != 11 {
		t.Fatalf("not persisted: %+v", back.Paths)
	}
}

func TestProviderSettings(t *testing.T) {
	store, _ := OpenStore(t.TempDir())
	m := NewTunnelManager(store, "127.0.0.1:7070", "https://fixed.example", "")
	if err := m.SetMode("ngrok"); err == nil {
		t.Fatal("ngrok without authtoken accepted")
	}
	bad := "http://plain.example"
	if err := m.SetProvider(ProviderInput{CustomURL: &bad}); err == nil {
		t.Fatal("plain http accepted")
	}
	tok, dom := "ngrok config add-authtoken 2abcSECRET", "https://Foo.ngrok-free.app/"
	if err := m.SetProvider(ProviderInput{NgrokToken: &tok, NgrokDomain: &dom}); err != nil {
		t.Fatal(err)
	}
	cfg := store.Tunnel()
	if cfg.NgrokToken != "2abcSECRET" || cfg.NgrokDomain != "foo.ngrok-free.app" {
		t.Fatalf("%+v", cfg)
	}
	cfg.Mode = "ngrok"
	sp, ok := m.spec(cfg)
	if !ok || sp.fixedURL != "https://foo.ngrok-free.app" || slices.Contains(sp.args, "2abcSECRET") || !slices.Contains(sp.env, "NGROK_AUTHTOKEN=2abcSECRET") {
		t.Fatalf("%+v", sp)
	}
	if m.URL() != "https://fixed.example" || m.via() != "fixed" {
		t.Fatal("fixed URL lost while no managed tunnel runs")
	}
	st := m.Status()
	if !st.Settings.NgrokToken || strings.Contains(st.Settings.NgrokDomain, "SECRET") {
		t.Fatalf("%+v", st.Settings)
	}
}

func TestNetEnvProtocol(t *testing.T) {
	e := netEnv{FakeIP: true, Bind: "10.0.0.2", Edges: []string{"198.41.192.227:7844"}}
	if env := e.env(""); !slices.Contains(env, "TUNNEL_EDGE_BIND_ADDRESS=10.0.0.2") || !slices.Contains(env, "TUNNEL_TRANSPORT_PROTOCOL=http2") {
		t.Fatal(env)
	}
	if env := e.env("quic"); slices.Contains(env, "TUNNEL_EDGE_BIND_ADDRESS=10.0.0.2") || !slices.Contains(env, "TUNNEL_TRANSPORT_PROTOCOL=quic") {
		t.Fatal(env)
	}
}

func TestDoctorJudge(t *testing.T) {
	store, _ := OpenStore(t.TempDir())
	m := NewTunnelManager(store, "127.0.0.1:7070", "", "")
	store.SetTunnel(TunnelConfig{Mode: "quick"})
	mk := func(fake, web, sys, nic, nicSkip, ts bool) Doctor {
		return Doctor{Probes: []DoctorProbe{
			{Key: "fakeip", OK: !fake}, {Key: "web443", OK: web}, {Key: "cf7844", OK: sys},
			{Key: "cf7844nic", OK: nic, Skip: nicSkip}, {Key: "tailscale", OK: ts}, {Key: "ngrok", OK: true},
		}}
	}
	cases := []struct {
		name        string
		d           Doctor
		mode, proto string
		fix         bool
	}{
		{"campus blocks 7844, tailscale ready", mk(false, true, false, false, false, true), "tailscale", "", true},
		{"campus blocks 7844, nothing ready", mk(false, true, false, false, true, false), "", "", false},
		{"proxy carries, nic blocked", mk(true, true, true, false, false, false), "quick", "http2", true},
		{"proxy eats 7844, nic works, already auto", mk(true, true, false, true, false, false), "", "", false},
		{"offline", mk(false, false, false, false, true, false), "", "", false},
	}
	for _, c := range cases {
		d := c.d
		m.judge(&d)
		if (d.Fix != nil) != c.fix || (d.Fix != nil && (d.Fix.Mode != c.mode || d.Fix.Protocol != c.proto)) || d.Verdict == "" {
			t.Fatalf("%s: %+v %q", c.name, d.Fix, d.Verdict)
		}
	}
	p := "http2"
	m.SetProvider(ProviderInput{Protocol: &p})
	d := mk(true, true, false, true, false, false)
	m.judge(&d)
	if d.Fix == nil || d.Fix.Protocol != "" {
		t.Fatalf("forced http2 through a proxy that eats 7844 should go back to auto: %+v", d.Fix)
	}
}

func TestDoctorLineFixOnlyForCloudflare(t *testing.T) {
	store, _ := OpenStore(t.TempDir())
	m := NewTunnelManager(store, "127.0.0.1:7070", "", "")
	store.SetTunnel(TunnelConfig{Mode: "custom", Command: "x"})
	d := Doctor{Probes: []DoctorProbe{{Key: "fakeip", OK: false}, {Key: "web443", OK: true}, {Key: "cf7844", OK: false}, {Key: "cf7844nic", OK: true}}}
	store.SetTunnel(TunnelConfig{Mode: "custom", Command: "x", Protocol: "http2"})
	m.judge(&d)
	if d.Fix != nil || len(d.Advice) == 0 {
		t.Fatalf("%+v %v", d.Fix, d.Advice)
	}
}
