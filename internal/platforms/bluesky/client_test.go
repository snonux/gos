package bluesky

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/snonux/gos/internal/config"
)

// pngHeader is enough of a PNG for http.DetectContentType to say image/png.
var pngHeader = []byte("\x89PNG\r\n\x1a\n0000")

// fakePDS plays a Bluesky PDS and a web page with an image to build the
// link card from, and records what gos sent.
type fakePDS struct {
	mu       sync.Mutex
	srv      *httptest.Server
	image    []byte
	blobs    int
	record   map[string]any
	auths    []string
	loginErr bool
}

func newFakePDS(t *testing.T) *fakePDS {
	f := &fakePDS{image: pngHeader}
	mux := http.NewServeMux()
	mux.HandleFunc("/xrpc/com.atproto.server.createSession", f.createSession)
	mux.HandleFunc("/xrpc/com.atproto.repo.uploadBlob", f.uploadBlob)
	mux.HandleFunc("/xrpc/com.atproto.repo.createRecord", f.createRecord)
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><head><title>A page</title>
			<meta property="og:description" content="About the page"></head>
			<body><img src="/img.png"></body></html>`)
	})
	mux.HandleFunc("/img.png", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(f.image)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakePDS) createSession(w http.ResponseWriter, r *http.Request) {
	var in map[string]string
	_ = json.NewDecoder(r.Body).Decode(&in)
	if f.loginErr || in["identifier"] != "me.bsky.social" || in["password"] != "app-pass" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"AuthenticationRequired","message":"Invalid identifier or password"}`)
		return
	}
	_, _ = io.WriteString(w, `{"accessJwt":"jwt-1","did":"did:plc:me"}`)
}

func (f *fakePDS) uploadBlob(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	f.blobs++
	_, _ = io.WriteString(w, `{"blob":{"$type":"blob","ref":{"$link":"bafk"},"mimeType":"`+
		r.Header.Get("Content-Type")+`","size":12}}`)
}

func (f *fakePDS) createRecord(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	_ = json.NewDecoder(r.Body).Decode(&f.record)
	_, _ = io.WriteString(w, `{"uri":"at://did:plc:me/app.bsky.feed.post/3k","cid":"bafy"}`)
}

func (f *fakePDS) args(t *testing.T) config.Args {
	return config.Args{
		CacheDir: t.TempDir(),
		Config: config.Config{
			BlueskyHandle:      "me.bsky.social",
			BlueskyAppPassword: "app-pass",
			BlueskyPDS:         f.srv.URL + "/",
		},
	}
}

func TestPublishWithLinkCard(t *testing.T) {
	f := newFakePDS(t)
	uri, err := publish(context.Background(), f.args(t), "Read this #gos "+f.srv.URL+"/page")
	if err != nil {
		t.Fatal(err)
	}
	if uri != "at://did:plc:me/app.bsky.feed.post/3k" {
		t.Errorf("unexpected post URI %q", uri)
	}
	for _, auth := range f.auths {
		if auth != "Bearer jwt-1" {
			t.Errorf("expected session token on every call after login, got %q", auth)
		}
	}
	if f.record["repo"] != "did:plc:me" || f.record["collection"] != postCollection {
		t.Errorf("unexpected repo/collection in %v", f.record)
	}

	rec := f.record["record"].(map[string]any)
	if rec["$type"] != postCollection || rec["createdAt"] == "" {
		t.Errorf("unexpected record %v", rec)
	}
	if facets := rec["facets"].([]any); len(facets) != 2 {
		t.Errorf("expected tag and link facets, got %v", facets)
	}
	external := rec["embed"].(map[string]any)["external"].(map[string]any)
	if external["uri"] != f.srv.URL+"/page" || external["title"] != "A page" ||
		external["description"] != "About the page" {
		t.Errorf("unexpected link card %v", external)
	}
	if thumb, ok := external["thumb"].(map[string]any); !ok || thumb["mimeType"] != "image/png" {
		t.Errorf("expected the uploaded PNG as thumb, got %v", external["thumb"])
	}
}

// TestPublishOversizeThumb checks that a too-large image is skipped: the
// post still goes out, with a card but without a thumbnail.
func TestPublishOversizeThumb(t *testing.T) {
	f := newFakePDS(t)
	f.image = append(bytes.Clone(pngHeader), make([]byte, maxBlobSize)...)
	if _, err := publish(context.Background(), f.args(t), "Look "+f.srv.URL+"/page"); err != nil {
		t.Fatal(err)
	}
	if f.blobs != 0 {
		t.Errorf("expected no blob upload for an oversize image, got %d", f.blobs)
	}
	external := f.record["record"].(map[string]any)["embed"].(map[string]any)["external"].(map[string]any)
	if _, ok := external["thumb"]; ok {
		t.Errorf("expected card without thumb, got %v", external)
	}
}

func TestPublishWithoutURL(t *testing.T) {
	f := newFakePDS(t)
	if _, err := publish(context.Background(), f.args(t), "Just text #gos"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.record["record"].(map[string]any)["embed"]; ok {
		t.Errorf("expected no embed for a post without URL, got %v", f.record)
	}
}

func TestPublishLoginError(t *testing.T) {
	f := newFakePDS(t)
	f.loginErr = true
	_, err := publish(context.Background(), f.args(t), "Hello")
	if err == nil || !strings.Contains(err.Error(), "AuthenticationRequired: Invalid identifier or password") {
		t.Fatalf("expected the XRPC error to be reported, got %v", err)
	}
	if f.record != nil {
		t.Error("nothing must be posted after a failed login")
	}
}

func TestXRPCErrorRawBody(t *testing.T) {
	err := xrpcError("com.atproto.repo.createRecord", "502 Bad Gateway", []byte("upstream down"))
	if !strings.Contains(err.Error(), "502 Bad Gateway: upstream down") {
		t.Errorf("expected raw body in error, got %v", err)
	}
}

func TestNewClientDefaultPDS(t *testing.T) {
	if c := newClient(""); c.pds != defaultPDS {
		t.Errorf("expected default PDS %q, got %q", defaultPDS, c.pds)
	}
}
