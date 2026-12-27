package desk

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HengXin666/hxoa/internal/proto"
)

// kwinEval runs a KWin script whose body calls reply(value) once and returns
// value as JSON. KWin scripts cannot answer over DBus, so reply prints a
// tagged line that KWin's own log carries to the user journal.
func (k *kde) kwinEval(body string) ([]byte, error) {
	k.kwin.Lock()
	defer k.kwin.Unlock()
	b := make([]byte, 6)
	rand.Read(b)
	tag := "HXDESK" + hex.EncodeToString(b)
	js := fmt.Sprintf("function reply(v) { print(%q + JSON.stringify(v)); }\ntry {\n%s\n} catch (e) { reply({error: String(e)}); }\n", tag+" ", body)
	file := filepath.Join(k.dir, tag+".js")
	if err := os.WriteFile(file, []byte(js), 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(file)
	since := "@" + strconv.FormatInt(time.Now().Unix()-1, 10)
	q := k.tool["qdbus"]
	out, err := k.run(5*time.Second, nil, q, "org.kde.KWin", "/Scripting", "org.kde.kwin.Scripting.loadScript", file, tag)
	if err != nil {
		return nil, fmt.Errorf("KWin 不肯加载脚本: %v", err)
	}
	defer k.run(5*time.Second, nil, q, "org.kde.KWin", "/Scripting", "org.kde.kwin.Scripting.unloadScript", tag)
	id := strings.TrimSpace(string(out))
	if _, err := k.run(5*time.Second, nil, q, "org.kde.KWin", "/Scripting/Script"+id, "org.kde.kwin.Script.run"); err != nil {
		return nil, fmt.Errorf("KWin 脚本没跑起来: %v", err)
	}
	for wait := 30 * time.Millisecond; ; wait *= 2 {
		time.Sleep(wait)
		log, _ := k.run(5*time.Second, nil, k.tool["journalctl"], "--user", "-q", "-o", "cat", "--since", since)
		if i := strings.Index(string(log), tag+" "); i >= 0 {
			line, _, _ := strings.Cut(string(log[i+len(tag)+1:]), "\n")
			var e struct {
				Error string `json:"error"`
			}
			if json.Unmarshal([]byte(line), &e) == nil && e.Error != "" {
				return nil, fmt.Errorf("KWin 脚本出错: %s", e.Error)
			}
			return []byte(line), nil
		}
		if wait > time.Second {
			return nil, fmt.Errorf("KWin 脚本没有回音 (journalctl --user 里找不到它的输出)")
		}
	}
}

const windowsJS = `
var a = workspace.activeWindow, out = [];
workspace.windowList().forEach(function (w) {
	if (!(w.normalWindow || w.dialog) || w.skipTaskbar) return;
	var g = w.frameGeometry, c = w.clientGeometry;
	out.push({id: String(w.internalId), title: String(w.caption), app: String(w.resourceClass), pid: w.pid,
		rect: {x: g.x, y: g.y, w: g.width, h: g.height}, client: {x: c.x, y: c.y, w: c.width, h: c.height},
		active: w === a, minimized: !!w.minimized});
});
reply(out);`

func (k *kde) Windows() ([]proto.DeskWindow, error) {
	raw, err := k.kwinEval(windowsJS)
	if err != nil {
		return nil, err
	}
	var ws []proto.DeskWindow
	if err := json.Unmarshal(raw, &ws); err != nil {
		return nil, fmt.Errorf("读不懂窗口列表: %v", err)
	}
	return ws, nil
}

func (k *kde) Focus(id string) error {
	lit, _ := json.Marshal(id)
	raw, err := k.kwinEval(`var hit = false;
workspace.windowList().forEach(function (w) {
	if (String(w.internalId) !== ` + string(lit) + `) return;
	if (w.minimized) w.minimized = false;
	workspace.activeWindow = w; hit = true;
});
reply(hit);`)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(raw)) != "true" {
		return fmt.Errorf("窗口 %s 已经不在了", id)
	}
	return nil
}

// cursor is where KWin has the pointer, for checks.
func (k *kde) cursor() (proto.DeskPoint, error) {
	raw, err := k.kwinEval(`reply({x: workspace.cursorPos.x, y: workspace.cursorPos.y});`)
	if err != nil {
		return proto.DeskPoint{}, err
	}
	var p proto.DeskPoint
	return p, json.Unmarshal(raw, &p)
}
