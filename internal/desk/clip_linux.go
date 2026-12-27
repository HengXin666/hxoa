package desk

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// clip is the clipboard as it was: its first offered type and its bytes.
type clip struct {
	typ  string
	data []byte
}

// textType is what text is offered as, and the type a restore prefers.
const textType = "text/plain;charset=utf-8"

// clipSave reads the clipboard; nil when it is empty.
func (k *kde) clipSave() (*clip, error) {
	out, err := k.run(3*time.Second, nil, k.tool["wl-paste"], "--list-types")
	if err != nil {
		if strings.Contains(err.Error(), "No selection") || strings.Contains(err.Error(), "Nothing is copied") {
			return nil, nil
		}
		return nil, err
	}
	types := strings.Fields(string(out))
	if len(types) == 0 {
		return nil, nil
	}
	typ := types[0]
	for _, t := range types {
		if t == textType {
			typ = t
		}
	}
	data, err := k.run(5*time.Second, nil, k.tool["wl-paste"], "-n", "-t", typ)
	if err != nil {
		return nil, err
	}
	return &clip{typ: typ, data: data}, nil
}

// clipSet offers data as typ; wl-copy keeps serving it from the background.
func (k *kde) clipSet(typ string, data []byte) error {
	if err := k.start(5*time.Second, data, nil, nil, k.tool["wl-copy"], "-t", typ); err != nil {
		return fmt.Errorf("wl-copy: %v", err)
	}
	return nil
}

func (k *kde) clipRestore(c *clip) error {
	if c == nil {
		return k.start(3*time.Second, nil, nil, nil, k.tool["wl-copy"], "--clear")
	}
	return k.clipSet(c.typ, c.data)
}

// Paste puts text on the clipboard, presses the paste chord, waits for the
// app to read it, then puts the old clipboard back. A paste skips the input
// method, so fcitx shows no candidate window.
func (k *kde) Paste(text string, paste Chord) (string, error) {
	old, err := k.clipSave()
	if err != nil {
		return "", fmt.Errorf("读不了剪贴板: %v", err)
	}
	if err := k.clipSet(textType, []byte(text)); err != nil {
		return "", err
	}
	time.Sleep(60 * time.Millisecond)
	cerr := k.Chord(paste)
	time.Sleep(350 * time.Millisecond)
	if err := k.clipRestore(old); err != nil {
		return "", fmt.Errorf("粘贴后还原剪贴板失败: %v", err)
	}
	if cerr != nil {
		return "", cerr
	}
	note := fmt.Sprintf("经剪贴板粘贴 %d 字, 剪贴板已还原", utf8.RuneCountInString(text))
	if old != nil && old.typ != textType {
		note += " (原内容是 " + old.typ + ")"
	}
	return note + "; 剪贴板历史 (Klipper) 里会留下这段文字", nil
}
