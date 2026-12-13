package ghattach

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNoSession means no browser profile on this machine holds a live
// github.com login. The fix is the owner signing in there, never a password.
var ErrNoSession = errors.New("没找到登录了 github.com 的浏览器配置")

// Sessions returns every profile with an unexpired user_session, Firefox
// first, newest first. When there is none, the error lists where it looked
// and why readable-looking stores were skipped.
func Sessions(browser, profile string, now time.Time) ([]Session, error) {
	var out []Session
	err := eachSession(browser, profile, now, func(s Session) bool {
		out = append(out, s)
		return false
	})
	if len(out) > 0 {
		return out, nil
	}
	return nil, err
}

// eachSession hands live sessions to fn one at a time, stopping when fn
// returns true. Reading is lazy, so a keyring is only asked for when no
// Firefox profile was accepted first.
func eachSession(browser, profile string, now time.Time, fn func(Session) bool) error {
	stores, searched, err := Stores(browser, profile)
	if err != nil {
		return err
	}
	var skipped []string
	for _, st := range stores {
		cs, err := st.Read()
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s %s: %v", st.Browser, st.Profile, err))
			continue
		}
		if liveSession(cs, now) && fn(Session{Store: st, Cookies: cs}) {
			return nil
		}
	}
	return noSession(searched, len(stores), skipped)
}

func noSession(searched []string, found int, skipped []string) error {
	var b strings.Builder
	b.WriteString(". 请机主在本机浏览器 (Firefox, Chrome, Edge, Brave, Chromium 任一) 打开 https://github.com 登录, 然后重试; 不需要也不要提供密码")
	fmt.Fprintf(&b, "\n查过 %d 个配置, 目录: %s", found, strings.Join(searched, ", "))
	for _, s := range skipped {
		b.WriteString("\n跳过 " + s)
	}
	b.WriteString("\nDocker 部署时容器里看不到宿主的浏览器配置: 把配置目录挂进容器, 并设 HXOA_BROWSER_HOME 为挂载后的家目录, 或用 --profile 指定")
	return fmt.Errorf("%w%s", ErrNoSession, b.String())
}
