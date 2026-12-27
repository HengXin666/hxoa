package desk

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func listenUnix(t *testing.T, path string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
}

func envOf(env []string, key string) (string, int) {
	v, n := "", 0
	for _, kv := range env {
		if k, val, _ := strings.Cut(kv, "="); k == key {
			v, n = val, n+1
		}
	}
	return v, n
}

// Every tool hxoad starts gets the session's runtime dir, Wayland socket and
// DBus, whatever hxoad's own environment lacks or gets wrong; a missing
// variable once crashed kscreen-doctor and made the KDE portal core-dump.
func TestSessionEnvAlwaysComplete(t *testing.T) {
	rt := t.TempDir()
	listenUnix(t, filepath.Join(rt, "wayland-0"))
	listenUnix(t, filepath.Join(rt, "bus"))
	for name, environ := range map[string][]string{
		"bare (hxoad started before the desktop)": {"XDG_RUNTIME_DIR=" + rt, "PATH=/usr/bin", "HOME=/home/hx"},
		"stale display and bus":                   {"XDG_RUNTIME_DIR=" + rt, "WAYLAND_DISPLAY=wayland-9", "DBUS_SESSION_BUS_ADDRESS=unix:path=" + rt + "/gone", "DISPLAY=:0", "PATH=/usr/bin"},
		"already right":                           {"XDG_RUNTIME_DIR=" + rt, "WAYLAND_DISPLAY=wayland-0", "DBUS_SESSION_BUS_ADDRESS=unix:path=" + rt + "/bus", "PATH=/usr/bin"},
	} {
		env, gotRT, err := sessionEnv(environ, 4242)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := map[string]string{"XDG_RUNTIME_DIR": rt, "WAYLAND_DISPLAY": "wayland-0", "DBUS_SESSION_BUS_ADDRESS": "unix:path=" + rt + "/bus", "QT_QPA_PLATFORM": "wayland", "PATH": "/usr/bin"}
		for k, v := range want {
			if got, n := envOf(env, k); got != v || n != 1 {
				t.Fatalf("%s: %s=%q (%d times), want %q once", name, k, got, n, v)
			}
		}
		if _, n := envOf(env, "DISPLAY"); n != 0 || gotRT != rt {
			t.Fatalf("%s: DISPLAY kept or runtime dir %s", name, gotRT)
		}
	}
}

// Without a session there is no environment to give, so nothing runs.
func TestSessionEnvRefusesWithoutSession(t *testing.T) {
	rt := t.TempDir()
	if _, _, err := sessionEnv([]string{"XDG_RUNTIME_DIR=" + rt}, 4242); err == nil || !strings.Contains(err.Error(), "Wayland") {
		t.Fatalf("no wayland socket: %v", err)
	}
	listenUnix(t, filepath.Join(rt, "wayland-1"))
	if _, _, err := sessionEnv([]string{"XDG_RUNTIME_DIR=" + rt}, 4242); err == nil || !strings.Contains(err.Error(), "DBus") {
		t.Fatalf("no bus: %v", err)
	}
	if _, _, err := sessionEnv(nil, 987654); err == nil {
		t.Fatal("no runtime dir for the uid")
	}
}
