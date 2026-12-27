package desk

import (
	"fmt"
	"strings"
)

// Chord is keys pressed in order and released in reverse, as evdev codes.
type Chord []uint16

// keyCodes are evdev codes by the names a chord may use (US positions).
var keyCodes = func() map[string]uint16 {
	m := map[string]uint16{
		"esc": 1, "escape": 1, "minus": 12, "-": 12, "equal": 13, "=": 13, "backspace": 14, "tab": 15,
		"leftbrace": 26, "[": 26, "rightbrace": 27, "]": 27, "enter": 28, "return": 28,
		"ctrl": 29, "control": 29, "semicolon": 39, ";": 39, "apostrophe": 40, "'": 40, "grave": 41, "`": 41,
		"shift": 42, "backslash": 43, "\\": 43, "comma": 51, ",": 51, "dot": 52, "period": 52, ".": 52,
		"slash": 53, "/": 53, "alt": 56, "space": 57, "capslock": 58, "numlock": 69, "scrolllock": 70,
		"rightctrl": 97, "print": 99, "sysrq": 99, "altgr": 100, "rightalt": 100, "home": 102, "up": 103,
		"pageup": 104, "pgup": 104, "left": 105, "right": 106, "end": 107, "down": 108, "pagedown": 109,
		"pgdn": 109, "insert": 110, "delete": 111, "del": 111, "super": 125, "meta": 125, "win": 125,
		"menu": 127, "rightshift": 54,
	}
	for i, c := range "1234567890" {
		m[string(c)] = uint16(2 + i)
	}
	for i, row := range []string{"qwertyuiop", "asdfghjkl", "zxcvbnm"} {
		base := []uint16{16, 30, 44}[i]
		for j, c := range row {
			m[string(c)] = base + uint16(j)
		}
	}
	for i := 1; i <= 10; i++ {
		m[fmt.Sprintf("f%d", i)] = uint16(58 + i)
	}
	m["f11"], m["f12"] = 87, 88
	for i := 13; i <= 24; i++ {
		m[fmt.Sprintf("f%d", i)] = uint16(170 + i)
	}
	return m
}()

// ParseChord reads a chord such as ctrl+shift+t, Return or F5.
func ParseChord(s string) (Chord, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("没有给按键")
	}
	parts := strings.Split(strings.ToLower(s), "+")
	if strings.HasSuffix(s, "++") { // ctrl++ means ctrl and the + key, which is shift+=
		parts = append(parts[:len(parts)-2], "shift", "=")
	}
	var c Chord
	for _, p := range parts {
		code, ok := keyCodes[strings.TrimSpace(p)]
		if !ok {
			return nil, fmt.Errorf("不认识的键 %q (组合键写成 ctrl+shift+t; 文字用 desk type)", p)
		}
		c = append(c, code)
	}
	if len(c) > 6 {
		return nil, fmt.Errorf("组合键最多 6 个键")
	}
	return c, nil
}
