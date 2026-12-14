package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/HengXin666/hxoa/internal/wsync"
)

func TestSyncCLIEditsSettings(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) (int, string) {
		var out bytes.Buffer
		code := syncCLI(append([]string{"-data", dir}, args...), &out)
		return code, out.String()
	}
	for _, a := range [][]string{
		{"on", "HX-AIOA", "HX-Home"}, {"off", "HX-AIOA"}, {"peer", "https://vps.example/", "hxadm_x"},
		{"set", "max-size", "2MiB"}, {"set", "interval", "5s"}, {"set", "exclude", "dist, out"},
	} {
		if code, out := run(a...); code != 0 {
			t.Fatalf("%v: %d %s", a, code, out)
		}
	}
	s, _ := wsync.LoadSettings(dir)
	if strings.Join(s.On, ",") != "HX-Home" || s.Peer != "https://vps.example" || s.Token != "hxadm_x" ||
		s.MaxBytes != 2<<20 || s.Every().String() != "5s" || strings.Join(s.Exclude, ",") != "dist,out" || s.Node == "" {
		t.Fatalf("settings %+v", s)
	}
	if code, out := run("status"); code != 0 || !strings.Contains(out, "HX-Home") {
		t.Fatalf("status %d %s", code, out)
	}
	for _, a := range [][]string{{"peer", "vps.example", "t"}, {"set", "interval", "1ms"}, {"set", "max-size", "big"}, {"bogus"}} {
		if code, _ := run(a...); code != 2 {
			t.Fatalf("%v accepted", a)
		}
	}
	run("peer", "off")
	if s, _ := wsync.LoadSettings(dir); s.Peer != "" || s.Token != "" {
		t.Fatalf("peer off left %+v", s)
	}
}
