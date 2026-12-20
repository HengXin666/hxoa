package ghattach

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeGitHub plays github.com's comment-box upload and the comments API.
type fakeGitHub struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	uploaded map[string][]byte
	comment  string
	method   string
}

func newFake(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{t: t, uploaded: map[string][]byte{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	signedIn := strings.Contains(r.Header.Get("Cookie"), "user_session=good")
	switch {
	case r.Method == "GET" && r.URL.Path == "/o/r/issues/5":
		login := ""
		if signedIn {
			login = "octo"
		}
		fmt.Fprintf(w, `<html><meta name="user-login" content="%s"/><meta name="octolytics-dimension-repository_id" content="42"/></html>`, login)
	case r.Method == "POST" && r.URL.Path == "/upload/policies/assets":
		if !signedIn || r.Header.Get("GitHub-Verified-Fetch") != "true" {
			http.Error(w, "nope", 422)
			return
		}
		if r.FormValue("repository_id") != "42" || r.FormValue("content_type") != "image/png" {
			http.Error(w, "bad policy request", 422)
			return
		}
		name := r.FormValue("name")
		json.NewEncoder(w).Encode(map[string]any{
			"upload_url": f.srv.URL + "/storage", "header": map[string]string{}, "same_origin": false,
			"form":                            map[string]string{"key": "k/" + name, "policy": "p"},
			"asset_upload_url":                "/upload/assets/" + name,
			"asset_upload_authenticity_token": "t-" + name,
			"asset":                           map[string]any{"href": "pending"},
		})
	case r.Method == "POST" && r.URL.Path == "/storage":
		if r.Header.Get("Cookie") != "" {
			http.Error(w, "storage must not get github cookies", 400)
			return
		}
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var key string
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				http.Error(w, "no file part", 400)
				return
			}
			if p.FormName() == "key" {
				b, _ := io.ReadAll(p)
				key = string(b)
			}
			if p.FormName() == "file" {
				b, _ := io.ReadAll(p)
				if _, more := mr.NextPart(); more != io.EOF {
					http.Error(w, "file must be the last part", 400)
					return
				}
				f.mu.Lock()
				f.uploaded[strings.TrimPrefix(key, "k/")] = b
				f.mu.Unlock()
				w.WriteHeader(204)
				return
			}
		}
	case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/upload/assets/"):
		name := strings.TrimPrefix(r.URL.Path, "/upload/assets/")
		if r.FormValue("authenticity_token") != "t-"+name {
			http.Error(w, "bad token", 422)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"href": "https://github.com/user-attachments/assets/id-" + name})
	case strings.HasPrefix(r.URL.Path, "/api/repos/o/r/issues/"):
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, `{"message":"Bad credentials"}`, 401)
			return
		}
		var in struct{ Body string }
		json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		f.comment, f.method = in.Body, r.Method
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]string{"html_url": "https://github.com/o/r/issues/5#issuecomment-1"})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeGitHub) opts(body string) Options {
	return Options{Repo: "o/r", Issue: 5, Body: body, Browser: "auto", Base: f.srv.URL, API: f.srv.URL + "/api",
		Files: []File{{"a.png", []byte("PNG-A")}, {"b.png", []byte("PNG-B")}},
		Token: func() string { return "tok" },
		Sessions: []Session{
			{Store: Store{Browser: "chrome", Profile: "stale"}, Cookies: []Cookie{{Name: "user_session", Value: "old"}}},
			{Store: Store{Browser: "firefox", Profile: "p1"}, Cookies: []Cookie{{Name: "user_session", Value: "good"}}},
		}}
}

func TestAttachUploadOnly(t *testing.T) {
	f := newFake(t)
	res, err := Attach(context.Background(), f.opts(""))
	if err != nil {
		t.Fatal(err)
	}
	if res.Profile != "p1" || res.Login != "octo" {
		t.Fatalf("the signed-out profile must be skipped, got %+v", res)
	}
	want := []string{"![a.png](https://github.com/user-attachments/assets/id-a.png)", "![b.png](https://github.com/user-attachments/assets/id-b.png)"}
	for i, u := range res.Uploads {
		if u.Markdown() != want[i] {
			t.Errorf("upload %d: %s", i, u.Markdown())
		}
	}
	if string(f.uploaded["a.png"]) != "PNG-A" || string(f.uploaded["b.png"]) != "PNG-B" {
		t.Fatalf("storage got %v", f.uploaded)
	}
	if f.comment != "" {
		t.Fatal("upload-only must not post")
	}
}

func TestAttachPostsRenderedComment(t *testing.T) {
	f := newFake(t)
	res, err := Attach(context.Background(), f.opts("before {{a.png}} after"))
	if err != nil {
		t.Fatal(err)
	}
	if f.method != "POST" || f.comment != "before ![a.png](https://github.com/user-attachments/assets/id-a.png) after" {
		t.Fatalf("comment %s %q", f.method, f.comment)
	}
	if res.CommentURL == "" || len(res.Missing) != 1 || res.Missing[0] != "b.png" {
		t.Fatalf("got %+v", res)
	}
}

func TestAttachEditsComment(t *testing.T) {
	f := newFake(t)
	o := f.opts("{{a.png}}{{b.png}}")
	o.EditComment = 77
	if _, err := Attach(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if f.method != "PATCH" {
		t.Fatalf("edit must PATCH, got %s", f.method)
	}
}

func TestAttachKeepsUploadsWhenCommentFails(t *testing.T) {
	f := newFake(t)
	o := f.opts("{{a.png}}")
	o.Token = func() string { return "" }
	res, err := Attach(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("want a token hint, got %v", err)
	}
	if res == nil || len(res.Uploads) != 2 {
		t.Fatalf("uploads must come back with the error, got %+v", res)
	}
}

func TestAttachAllSessionsStale(t *testing.T) {
	f := newFake(t)
	o := f.opts("")
	o.Sessions = o.Sessions[:1]
	if _, err := Attach(context.Background(), o); err == nil || !strings.Contains(err.Error(), "重新登录") {
		t.Fatalf("got %v", err)
	}
}

func TestRender(t *testing.T) {
	body, missing := Render("x {{a.png}} y {{a.png}} {{zzz}}", []Upload{{"a.png", "U"}, {"b.png", "V"}})
	if body != "x ![a.png](U) y ![a.png](U) {{zzz}}" || len(missing) != 1 || missing[0] != "b.png" {
		t.Fatalf("%q %v", body, missing)
	}
}
