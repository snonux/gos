package summary

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/gos/internal/config"
)

func TestGemtextLink(t *testing.T) {
	geminiCapsules := []string{"foo.zone"}

	table := map[string]string{
		"http://example.com":  "=> http://example.com example.com",
		"https://example.org": "=> https://example.org example.org",
		"https://example.org/some/very/long/link/here?with=a&free=of&parameters=here": "=> https://example.org/some/very/long/link/here?with=a&free=of&parameters=here example.org/s..-..rameters=here",

		"beer://foo.zone":             "=> beer://foo.zone foo.zone",
		"http://foo.zone":             "=> gemini://foo.zone foo.zone (Gemini)\n=> http://foo.zone foo.zone",
		"https://foo.zone/index.html": "=> gemini://foo.zone/index.gmi foo.zone/index.gmi (Gemini)\n=> https://foo.zone/index.html foo.zone/index.html",

		"https://foo.zone/gemtext/this-is-awesome.html": "=> gemini://foo.zone/gemtext/this-is-awesome.gmi foo.zone/gemt..-..s-awesome.gmi (Gemini)\n=> https://foo.zone/gemtext/this-is-awesome.html foo.zone/gemt..-..-awesome.html",
	}

	for url, expected := range table {
		if result := gemtextLink(geminiCapsules, url, 30); result != expected {
			t.Errorf("Expected '%s' but got '%s' with input '%s'", expected, result, url)
		}
	}
}

func TestRunWritesOnlyGemtext(t *testing.T) {
	for _, tc := range []struct {
		name      string
		gemtexter bool
		want      string
	}{
		{
			name: "plain",
			want: "# Posts for 202612\n\n## December 2026\n\n### A test post ...\n\nA test post",
		},
		{
			name:      "gemtexter",
			gemtexter: true,
			want:      "# Posts for 202612\n\n<< template::inline::toc\n\n## December 2026\n\n### A test post ...\n\nA test post\n\nOther related posts:\n\n<< template::inline::index posts-from\n\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := config.Args{GosDir: t.TempDir(), GeminiSummaryFor: []string{"202612"}, GemtexterEnable: tc.gemtexter}
			path := filepath.Join(args.GosDir, "db", "platforms", "noop", "test.txt.20261201-120000.posted")
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("A test post\n"), 0644); err != nil {
				t.Fatal(err)
			}
			got, err := captureRun(t, args)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("unexpected stdout: got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRunReturnsGenerationErrorWithoutOutput(t *testing.T) {
	args := config.Args{GosDir: t.TempDir(), GeminiSummaryFor: []string{"202612"}}
	// This matches the posted-entry glob and parses as an entry, but cannot be read as a file.
	path := filepath.Join(args.GosDir, "db", "platforms", "noop", "broken.txt.20261201-120000.posted")
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatal(err)
	}
	got, err := captureRun(t, args)
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) || pathErr.Path != path {
		t.Errorf("expected entry read error for %s, got %v", path, err)
	}
	if got != "" {
		t.Errorf("unexpected stdout on generation error: %q", got)
	}
}

// captureRun exercises the public entry point and captures its stdout. Do not run these tests in parallel.
func captureRun(t *testing.T, args config.Args) (string, error) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	stdout := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = stdout }()
	runErr := Run(context.Background(), args)
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(content), runErr
}
