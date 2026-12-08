package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPAFallback(t *testing.T) {
	h := spa(fstest.MapFS{
		"index.html":    {Data: []byte("<html><head><script src=\"./assets/app.js\"></script></head></html>")},
		"assets/app.js": {Data: []byte("app()")},
		"favicon.svg":   {Data: []byte("<svg/>")},
	})
	get := func(method, url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, url, nil))
		return w
	}
	page := []struct{ url, base string }{
		{"/", "./"},
		{"/activity", "./"},
		{"/activity/t1%3Aw1.v2?open=a,b", "../"},
		{"/observe/s1?since=30d&agent=hark", "../"},
		{"/activity/", "../"},
	}
	for _, c := range page {
		w := get("GET", c.url)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), `<base href="`+c.base+`" />`) {
			t.Fatalf("%s: %d %q %s", c.url, w.Code, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
	if w := get("GET", "/assets/app.js"); w.Code != 200 || w.Body.String() != "app()" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("asset: %d %q", w.Code, w.Body.String())
	}
	if w := get("GET", "/favicon.svg"); w.Code != 200 || w.Body.String() != "<svg/>" {
		t.Fatalf("static file: %d %q", w.Code, w.Body.String())
	}
	for _, url := range []string{"/api/nope", "/api", "/v1/read", "/v1"} {
		if w := get("GET", url); w.Code != 404 || !strings.Contains(w.Body.String(), `"ok":false`) {
			t.Fatalf("%s must stay an API 404: %d %s", url, w.Code, w.Body.String())
		}
	}
	for _, c := range []struct{ method, url string }{{"GET", "/assets/gone.js"}, {"GET", "/activity/assets/app.js"}, {"GET", "/logo.png"}, {"POST", "/activity"}} {
		if w := get(c.method, c.url); w.Code != 404 || strings.Contains(w.Body.String(), "<html>") {
			t.Fatalf("%s %s must not get the page: %d", c.method, c.url, w.Code)
		}
	}
}

// Real routes registered next to the panel keep winning over the fallback.
func TestSPAKeepsServerRoutes(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("state")) })
	mux.Handle("/", spa(fstest.MapFS{"index.html": {Data: []byte("<head></head>")}}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/state", nil))
	if w.Body.String() != "state" {
		t.Fatalf("api route: %q", w.Body.String())
	}
}
