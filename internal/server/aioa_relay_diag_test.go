package server

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

// HX-AIOA #1794: 原因表满了只挤掉一条, 别的键的原因还在 (不再整表清后都记成 miss_new)
func TestRelayGoneEvictsOne(t *testing.T) {
	u := &relayUp{gone: map[string]string{}}
	for i := 0; i < relayGoneCap; i++ {
		u.goneLocked(fmt.Sprintf("/ctx/messages?room=%d", i), relayGoneMsg)
	}
	u.goneLocked("/ctx/messages?room=x", relayGoneExpired)
	if len(u.gone) != relayGoneCap || u.gone["/ctx/messages?room=x"] != relayGoneExpired {
		t.Fatalf("满了应只挤掉一条: %d %q", len(u.gone), u.gone["/ctx/messages?room=x"])
	}
	// 已在表里的键改原因不挤别的
	u.goneLocked("/ctx/messages?room=x", relayGoneMsg)
	if len(u.gone) != relayGoneCap {
		t.Fatalf("改原因不该挤掉别的: %d", len(u.gone))
	}
}

// capLocked 清过期的也记原因 (下次读记 miss_expired, 不是 miss_new)
func TestRelayCapExpiredKeepsReason(t *testing.T) {
	now := time.Now()
	u := &relayUp{cache: map[string]relayCached{}, gone: map[string]string{}}
	for i := 0; i < relayCacheCap; i++ {
		at := now
		if i == 0 {
			at = now.Add(-2 * relayCacheAge)
		}
		u.cache[fmt.Sprintf("/ctx/board?i=%d", i)] = relayCached{at: at}
	}
	u.capLocked(now)
	if _, ok := u.cache["/ctx/board?i=0"]; ok || u.gone["/ctx/board?i=0"] != relayGoneExpired {
		t.Fatalf("过期的应清掉并记 expired: %q", u.gone["/ctx/board?i=0"])
	}
}

func TestRelayKeyShape(t *testing.T) {
	q, _ := url.ParseQuery("room=100008&max_chars=0&format=text&q=%E6%90%9C%E7%B4%A2&cursor=9&task=100008")
	got := relayKeyShape(q)
	if got != "cursor&format=text&max_chars=0&q=#2&room=100008&task=100008" {
		t.Fatalf("键形: %s", got)
	}
	if strings.Contains(got, "搜索") {
		t.Fatal("搜索词不该进日志")
	}
}
