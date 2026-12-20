package ghattach

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestLiveUpload uploads a 1x1 PNG with this machine's real browser session
// and posts nothing: HXOA_GH_LIVE=owner/name#issue go test -run Live -v ./internal/ghattach
func TestLiveUpload(t *testing.T) {
	target := os.Getenv("HXOA_GH_LIVE")
	if target == "" {
		t.Skip("set HXOA_GH_LIVE=owner/name#issue to run against github.com")
	}
	repo, num, _ := strings.Cut(target, "#")
	var issue int
	fmt.Sscan(num, &issue)
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	res, err := Attach(context.Background(), Options{Repo: repo, Issue: issue, Files: []File{{"hxoa-live.png", png}},
		Browser: os.Getenv("HXOA_GH_BROWSER"), Profile: os.Getenv("HXOA_GH_PROFILE")})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %s (%s)", res.Browser, res.Profile, res.Login)
	t.Log(res.Uploads[0].Markdown())
	u := res.Uploads[0].URL
	if !strings.HasPrefix(u, "https://github.com/user-attachments/assets/") && !strings.HasPrefix(u, "https://raw.githubusercontent.com/") {
		t.Fatalf("unexpected url %s", res.Uploads[0].URL)
	}
}
