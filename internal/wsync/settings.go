package wsync

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"
)

// Settings is <data>/sync/config.json, shared by the running hxoad and the
// `hxoad sync` command, which edits it; hxoad picks a change up within a
// second; A machine with Peer set is a client of that hub, one without is a
// hub; Workspaces pair by name: On lists the names synced here
type Settings struct {
	Node     string   `json:"node"`
	Peer     string   `json:"peer,omitempty"`  // hub's public URL
	Token    string   `json:"token,omitempty"` // hub's remote admin token
	Interval string   `json:"interval,omitempty"`
	MaxBytes int64    `json:"max_bytes,omitempty"`
	Exclude  []string `json:"exclude,omitempty"` // nil is DefaultExclude
	On       []string `json:"on,omitempty"`
	// MirrorRoot is where a hub creates workspaces from placeholders; empty
	// is the directory most existing workspaces sit in
	MirrorRoot string `json:"mirror_root,omitempty"`
}

// DefaultExclude are build output directory names skipped among untracked
// files; tracked files are always synced
var DefaultExclude = []string{"dist", "build", "out", "target", ".next", ".gradle", "__pycache__", ".venv", ".cache"}

const DefaultInterval = 3 * time.Second

func SettingsPath(data string) string { return filepath.Join(data, "sync", "config.json") }
func StatusPath(data string) string   { return filepath.Join(data, "sync", "status.json") }

// LoadSettings reads the settings, giving this machine a node id on first use
func LoadSettings(data string) (Settings, error) {
	var s Settings
	if err := readJSON(SettingsPath(data), &s); err != nil {
		return s, err
	}
	if s.Node == "" {
		b := make([]byte, 6)
		rand.Read(b)
		s.Node = hex.EncodeToString(b)
		if err := SaveSettings(data, s); err != nil {
			return s, err
		}
	}
	return s, nil
}

func SaveSettings(data string, s Settings) error {
	if err := os.MkdirAll(filepath.Dir(SettingsPath(data)), 0o700); err != nil {
		return err
	}
	return writeJSON(SettingsPath(data), s)
}

func (s Settings) Every() time.Duration {
	if d, err := time.ParseDuration(s.Interval); err == nil && d >= 500*time.Millisecond {
		return d
	}
	return DefaultInterval
}

func (s Settings) Excludes() []string {
	if s.Exclude == nil {
		return DefaultExclude
	}
	return s.Exclude
}

func (s Settings) IsOn(name string) bool {
	for _, n := range s.On {
		if n == name {
			return true
		}
	}
	return false
}

// Report is <data>/sync/status.json and the body of GET /api/sync
type Report struct {
	At         time.Time  `json:"at"`
	Node       string     `json:"node"`
	Role       string     `json:"role"` // hub | client
	Peer       string     `json:"peer,omitempty"`
	Interval   string     `json:"interval"`
	MaxBytes   int64      `json:"max_bytes"`
	Exclude    []string   `json:"exclude"`
	Workspaces []WSReport `json:"workspaces"`
	// Want: on a client, the workspaces synced because the hub uses them
	Want []string `json:"want,omitempty"`
	// OfferError: on a client, why the last report to the hub failed
	OfferError string `json:"offer_error,omitempty"`
	// Placeholders: on a hub, workspaces clients have and this one lacks
	Placeholders []Placeholder `json:"placeholders,omitempty"`
}

type WSReport struct {
	Name     string    `json:"name"`
	Path     string    `json:"path,omitempty"`
	Branch   string    `json:"branch,omitempty"`
	LastSync time.Time `json:"last_sync,omitempty"` // last round that finished without error
	Error    string    `json:"error,omitempty"`
	Status
}

func ReadReport(data string) (Report, error) {
	var r Report
	err := readJSON(StatusPath(data), &r)
	return r, err
}

func WriteReport(data string, r Report) error {
	return writeJSON(StatusPath(data), r)
}
