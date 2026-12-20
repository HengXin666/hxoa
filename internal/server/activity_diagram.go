package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Issue diagrams for the activity detail page: the SVG an issue carries as a
// GitHub attachment, fetched once by hxoad and kept on disk.

const diagramMax = 2 << 20

var (
	svgAsset    = regexp.MustCompile(`(?i)!\[[^\]]*\.svg\]\((https://raw\.githubusercontent\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/[0-9a-f]{40}/[^)\s"]+\.svg)\)|!\[[^\]]*\.svg\]\((https://github\.com/user-attachments/assets/[0-9a-f-]+)\)|<img[^>]+src="(https://github\.com/user-attachments/assets/[0-9a-f-]+)"[^>]*alt="[^"]*\.svg"`)
	diagramOnly = regexp.MustCompile(`^(https://github\.com/user-attachments/assets/[0-9a-f-]{8,64}|https://raw\.githubusercontent\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/[0-9a-f]{40}/[^)\s"]+\.svg)$`)
)

type diagrams struct {
	dir string
	mu  sync.Mutex
	mem map[string][]byte
}

// get returns the SVG at u from the cache, else fetches it, signing in with
// the local gh token when there is one so private repositories work too.
func (d *diagrams) get(ctx context.Context, u string) ([]byte, error) {
	sum := sha256.Sum256([]byte(u))
	name := hex.EncodeToString(sum[:12]) + ".svg"
	d.mu.Lock()
	if b, ok := d.mem[name]; ok {
		d.mu.Unlock()
		return b, nil
	}
	d.mu.Unlock()
	if d.dir != "" {
		if b, err := os.ReadFile(filepath.Join(d.dir, name)); err == nil {
			d.keep(name, b)
			return b, nil
		}
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	if tok, err := exec.CommandContext(ctx, "gh", "auth", "token").Output(); err == nil && len(tok) > 0 {
		req.Header.Set("Authorization", "token "+strings.TrimSpace(string(tok)))
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errors.New("GitHub 回答 " + res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, diagramMax))
	if err != nil {
		return nil, err
	}
	if d.dir != "" && os.MkdirAll(d.dir, 0o700) == nil {
		os.WriteFile(filepath.Join(d.dir, name), b, 0o600)
	}
	d.keep(name, b)
	return b, nil
}

func (d *diagrams) keep(name string, b []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mem == nil || len(d.mem) > 64 {
		d.mem = map[string][]byte{}
	}
	d.mem[name] = b
}

// diagramRoute serves GET /api/activity/diagram?u=<attachment URL> as an inert image.
func (s *Server) diagramRoute(mux *http.ServeMux) {
	d := &diagrams{}
	if s.Events != nil {
		d.dir = filepath.Join(filepath.Dir(s.Events.Dir()), "diagrams")
	}
	mux.HandleFunc("GET /api/activity/diagram", func(w http.ResponseWriter, r *http.Request) {
		u := r.URL.Query().Get("u")
		if !diagramOnly.MatchString(u) {
			http.Error(w, "只代理 GitHub 附件与图床仓库里的 SVG", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		b, err := d.get(ctx, u)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "image/svg+xml")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		h.Set("Cache-Control", "private, max-age=86400")
		w.Write(b)
	})
}
