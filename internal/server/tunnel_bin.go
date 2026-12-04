package server

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// findTool looks for a tunnel program on PATH, then in the data dir.
func findTool(name, dataDir string) (string, bool) {
	if p, err := exec.LookPath(name); err == nil {
		return p, true
	}
	local := filepath.Join(dataDir, "bin", name)
	if _, err := os.Stat(local); err == nil {
		return local, true
	}
	return "", false
}

var toolArch = map[string]string{"amd64": "amd64", "arm64": "arm64", "arm": "arm", "386": "386"}

// toolURL is the official Linux download of a program hxoad can fetch itself.
func toolURL(name string) (url string, tgz bool, err error) {
	arch := toolArch[runtime.GOARCH]
	if runtime.GOOS != "linux" || arch == "" {
		return "", false, fmt.Errorf("请先自行安装 %s (macOS: brew install %s)", name, name)
	}
	switch name {
	case "cloudflared":
		return "https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-" + arch, false, nil
	case "ngrok":
		return "https://bin.equinox.io/c/bNyj1mQVY4c/ngrok-v3-stable-linux-" + arch + ".tgz", true, nil
	}
	return "", false, errors.New(name + " 需要自行安装")
}

// ensureTool returns the program, downloading the official release into the
// data dir when it is not installed.
func (m *TunnelManager) ensureTool(ctx context.Context, name string) (string, error) {
	if p, ok := findTool(name, m.store.DataDir()); ok {
		return p, nil
	}
	url, tgz, err := toolURL(name)
	if err != nil {
		return "", err
	}
	m.setState("downloading", "")
	m.logLine("下载 " + url)
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var body io.Reader = resp.Body
	if tgz {
		if body, err = tarEntry(resp.Body, name); err != nil {
			return "", err
		}
	}
	dst := filepath.Join(m.store.DataDir(), "bin", name)
	os.MkdirAll(filepath.Dir(dst), 0o755)
	tmp := dst + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, body)
	f.Close()
	if err != nil || n < 1<<20 {
		os.Remove(tmp)
		return "", fmt.Errorf("下载不完整 (%d 字节)", n)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	m.logLine(fmt.Sprintf("%s 已下载 (%.1f MB)", name, float64(n)/(1<<20)))
	return dst, nil
}

// tarEntry positions a .tgz stream at the file called name.
func tarEntry(r io.Reader, name string) (io.Reader, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return nil, fmt.Errorf("压缩包里没有 %s", name)
		}
		if filepath.Base(h.Name) == name && h.Typeflag == tar.TypeReg {
			return tr, nil
		}
	}
}
