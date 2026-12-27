package desk

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

//go:embed atspi.py
var atspiPy string

// a11yEnable turns the session's accessibility switch on (org.a11y.Status
// IsEnabled), which makes Qt and KDE programs join the accessibility bus.
// It reports whether it had to.
func (k *kde) a11yEnable() (bool, error) {
	busctl := lookIn(pathOf(k.env)+":/usr/bin", "busctl")
	if busctl == "" {
		return false, errors.New("缺 busctl (systemd), 开不了会话无障碍开关")
	}
	out, err := k.run(3*time.Second, nil, busctl, "--user", "get-property", "org.a11y.Bus", "/org/a11y/bus", "org.a11y.Status", "IsEnabled")
	if err != nil {
		return false, fmt.Errorf("会话里没有无障碍总线 (at-spi2-core): %v", err)
	}
	if strings.TrimSpace(string(out)) == "b true" {
		return false, nil
	}
	_, err = k.run(3*time.Second, nil, busctl, "--user", "set-property", "org.a11y.Bus", "/org/a11y/bus", "org.a11y.Status", "IsEnabled", "b", "true")
	return err == nil, err
}

func pathOf(env []string) string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			return kv[5:]
		}
	}
	return ""
}

// helper runs atspi.py with one request and decodes its reply into out.
func (k *kde) helper(req, out any) error {
	py := lookIn(pathOf(k.env)+":/usr/bin", "python3")
	if py == "" {
		return errors.New("缺 python3, 读不了无障碍树")
	}
	in, _ := json.Marshal(req)
	var o, e bytes.Buffer
	if err := k.start(20*time.Second, in, &o, &e, py, "-c", atspiPy); err != nil {
		msg := e.String()
		if strings.Contains(msg, "Namespace Atspi not available") || strings.Contains(msg, "No module named 'gi'") {
			return errors.New("缺 python-gobject 或 at-spi2-core 的 Atspi, 读不了无障碍树")
		}
		if len(msg) > 300 {
			msg = msg[len(msg)-300:]
		}
		return fmt.Errorf("无障碍助手出错: %v %s", err, msg)
	}
	var head struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(o.Bytes(), &head) == nil && head.Error != "" {
		if head.Error == "noapp" {
			return ErrNoA11y
		}
		return errors.New(head.Error)
	}
	return json.Unmarshal(o.Bytes(), out)
}

// ErrNoA11y: the window's program is not on the accessibility bus.
var ErrNoA11y = errors.New("这个窗口的程序不在无障碍总线上: 会话无障碍开关打开后启动的 Qt/KDE 程序才会接入; Firefox/Chrome 要带无障碍重新启动 (如 GNOME_ACCESSIBILITY=1), 已经开着的不会接入")

func (k *kde) Tree(pid int, title string) ([]Node, bool, string, error) {
	turned, err := k.a11yEnable()
	if err != nil {
		return nil, false, "", err
	}
	note := ""
	if turned {
		note = "刚打开了会话无障碍开关 (org.a11y.Status IsEnabled)"
		time.Sleep(1500 * time.Millisecond) // running Qt programs join the bus in about a second
	}
	var out struct {
		Nodes     []Node `json:"nodes"`
		Truncated bool   `json:"truncated"`
	}
	err = k.helper(map[string]any{"cmd": "tree", "pid": pid, "title": title}, &out)
	return out.Nodes, out.Truncated, note, err
}

func (k *kde) ElemDo(path string, a ElemAct) (Node, error) {
	var out struct {
		OK   bool `json:"ok"`
		Node Node `json:"node"`
	}
	req := map[string]any{"cmd": "act", "path": path, "op": a.Op, "text": a.Text, "index": a.Index, "value": a.Value}
	if err := k.helper(req, &out); err != nil {
		return Node{}, err
	}
	if !out.OK {
		return out.Node, fmt.Errorf("程序拒绝了这个动作 (%s)", a.Op)
	}
	return out.Node, nil
}
