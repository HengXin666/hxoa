package desk

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// clip is the clipboard as it was: the one type a restore offers again (wl-copy
// serves a single type), its bytes, and how many types there were.
type clip struct {
	typ   string
	data  []byte
	types int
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
	typ := clipType(types)
	data, err := k.run(5*time.Second, nil, k.tool["wl-paste"], "-n", "-t", typ)
	if err != nil {
		return nil, err
	}
	return &clip{typ: typ, data: data, types: len(types)}, nil
}

// clipType is the type that carries the content: a picture over text, text
// over file lists, and never a KDE side channel such as the suggested file
// name Spectacle offers next to its PNG.
func clipType(types []string) string {
	for _, want := range []func(string) bool{
		func(t string) bool { return t == "image/png" },
		func(t string) bool { return strings.HasPrefix(t, "image/") },
		func(t string) bool { return t == textType },
		func(t string) bool { return t == "text/plain" || t == "UTF8_STRING" },
		func(t string) bool { return t == "text/uri-list" },
		func(t string) bool { return !strings.HasPrefix(t, "application/x-kde-") },
	} {
		for _, t := range types {
			if want(t) {
				return t
			}
		}
	}
	return types[0]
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
	if old != nil && old.types > 1 {
		note += fmt.Sprintf(" (原内容有 %d 种格式, 只还原了 %s)", old.types, old.typ)
	} else if old != nil && old.typ != textType {
		note += " (原内容是 " + old.typ + ")"
	}
	return note + "; 剪贴板历史 (Klipper) 里会留下这段文字", nil
}
