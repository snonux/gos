package preview

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/snonux/gos/internal/config"
)

func TestPreviewExtract(t *testing.T) {
	var (
		expectedTitle    = "Baz"
		expectedImageURL = "https://free.beer:666/bar/foo.jpg"
		mockHTML         = strings.NewReader(`
<!DOCTYPE html>
<html>
<head>
    <title>Baz</title>
</head>
<body>
    <img src="./foo.jpg" alt="Foo">
</body>
</html>
`)
	)

	meta, err := extract("https://free.beer:666/bar/", mockHTML)
	if err != nil {
		t.Error(err)
	}
	if meta.title != expectedTitle {
		t.Errorf("expected title '%s' but got '%s'", expectedTitle, meta.title)
	}
	if meta.imageURL != expectedImageURL {
		t.Errorf("expected imageURL '%s' but got '%s'", expectedImageURL, meta.imageURL)
	}
	if meta.description != "" {
		t.Errorf("expected no description but got '%s'", meta.description)
	}
}

// TestPreviewExtractDescription checks that og:description wins over the
// plain meta description, and that the plain one is used as a fallback.
func TestPreviewExtractDescription(t *testing.T) {
	table := map[string]string{
		`<html><head><title>T</title>
			<meta name="description" content="plain">
			<meta property="og:description" content=" open graph ">
		</head></html>`: "open graph",
		`<html><head><title>T</title>
			<meta name="Description" content="plain">
		</head></html>`: "plain",
		`<html><head><title>T</title></head></html>`: "",
	}
	for page, want := range table {
		meta, _ := extract("https://foo.zone/", strings.NewReader(page))
		if meta.description != want {
			t.Errorf("expected description %q but got %q for %s", want, meta.description, page)
		}
	}
}

func TestNewPreviewIgnoresForbiddenPage(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "blocked", http.StatusForbidden)
	}))
	defer srv.Close()

	prev, err := New(context.Background(), config.Args{
		CacheDir: t.TempDir(),
	}, []string{srv.URL})
	if err != nil {
		t.Fatalf("expected preview fetch failure to be non-fatal, got %v", err)
	}

	title, sourceURL, ok := prev.TitleAndURL()
	if !ok {
		t.Fatal("expected preview to keep URL fallback")
	}
	if title != srv.URL {
		t.Fatalf("expected fallback title %q, got %q", srv.URL, title)
	}
	if sourceURL != srv.URL {
		t.Fatalf("expected source URL %q, got %q", srv.URL, sourceURL)
	}
	if _, ok := prev.Thumbnail(); ok {
		t.Fatal("expected no thumbnail for forbidden preview page")
	}
}

func TestNewPreviewIgnoresForbiddenImage(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`
<!DOCTYPE html>
<html>
<head>
    <title>Blocked image</title>
</head>
<body>
    <img src="/blocked.jpg" alt="blocked">
</body>
</html>
`))
		case "/blocked.jpg":
			http.Error(w, "blocked", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	prev, err := New(context.Background(), config.Args{
		CacheDir: cacheDir,
	}, []string{srv.URL})
	if err != nil {
		t.Fatalf("expected image download failure to be non-fatal, got %v", err)
	}

	title, sourceURL, ok := prev.TitleAndURL()
	if !ok {
		t.Fatal("expected preview title and URL to be preserved")
	}
	if title != "Blocked image" {
		t.Fatalf("expected title %q, got %q", "Blocked image", title)
	}
	if sourceURL != srv.URL {
		t.Fatalf("expected source URL %q, got %q", srv.URL, sourceURL)
	}
	if thumbnailPath, ok := prev.Thumbnail(); ok {
		t.Fatalf("expected no thumbnail after blocked download, got %q", thumbnailPath)
	}

	matches, err := filepath.Glob(filepath.Join(cacheDir, "*"))
	if err != nil {
		t.Fatalf("glob failed: %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("expected cache dir to stay empty, got %v", matches)
	}
}
