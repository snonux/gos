package queue

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"git.buetow.org/gos/internal/config"
)

var testPlatforms = map[string]int{"Mastodon": 500}

// newGosDir creates a gos dir with files (relative path to content). They were
// all last modified seven months ago, so trash among them has expired.
func newGosDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	modTime := time.Now().AddDate(0, -7, 0)
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// readFiles is the inverse of newGosDir: it returns all files below dir.
func readFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	fsys := os.DirFS(dir)
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := fs.ReadFile(fsys, name)
		files[name] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// readFilesUnstamped is readFiles with the time of queueing, which tests can't
// know in advance, replaced by STAMP in the file names.
func readFilesUnstamped(t *testing.T, dir string) map[string]string {
	t.Helper()
	stamp := regexp.MustCompile(`\d{8}-\d{6}`)
	files := make(map[string]string)
	for name, content := range readFiles(t, dir) {
		files[stamp.ReplaceAllString(name, "STAMP")] = content
	}
	return files
}

// TestRunDryRunChangesNothing has one case per step of a run that changes
// files. The prompt is one of them, as it offers to edit or delete the draft.
// Blank drafts have a case because they used to panic.
func TestRunDryRunChangesNothing(t *testing.T) {
	tests := map[string]map[string]string{
		"inline tags":    {"new.txt": "share:mastodon My draft #tag"},
		"prompt":         {"new.ask.txt": "Draft without hashtags"},
		"platform queue": {"db/new.txt.20260101-000000.queued": "Queued #tag"},
		"expired trash":  {"db/trashbin/old.trash": "Old #tag"},
		"blank drafts":   {"blank.md": "", "blank.txt": " \n"},
	}
	for name, files := range tests {
		t.Run(name, func(t *testing.T) {
			dir := newGosDir(t, files)
			if err := Run(config.Args{GosDir: dir, DryRun: true, Platforms: testPlatforms}); err != nil {
				t.Errorf("dry run failed: %v", err)
			}
			if got := readFiles(t, dir); !maps.Equal(got, files) {
				t.Errorf("dry run changed files: got %q, want %q", got, files)
			}
		})
	}
}

// TestRunQueuesAndCleansUp guards against holding back real runs, too.
func TestRunQueuesAndCleansUp(t *testing.T) {
	dir := newGosDir(t, map[string]string{
		"new.txt":               "share:mastodon My draft #tag",
		"db/trashbin/old.trash": "Old #tag",
	})
	if err := Run(config.Args{GosDir: dir, Platforms: testPlatforms}); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"db/platforms/mastodon/new.share:mastodon.extracted.txt.STAMP.queued": "My draft #tag",
		"db/trashbin/new.share:mastodon.extracted.txt.STAMP.trash":            "My draft #tag",
	}
	if got := readFilesUnstamped(t, dir); !maps.Equal(got, want) {
		t.Errorf("got files %q, want %q", got, want)
	}
}

// TestRunKeepsBlankDrafts checks that a real run leaves drafts without any text
// to post as they are, and still queues the draft after them.
func TestRunKeepsBlankDrafts(t *testing.T) {
	tests := map[string]string{
		"blank.md":       "",
		"blank.txt":      " \n",
		"inlinetags.txt": "share:mastodon",
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			dir := newGosDir(t, map[string]string{name: content, "new.txt": "share:mastodon My draft #tag"})
			if err := Run(config.Args{GosDir: dir, Platforms: testPlatforms}); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{
				name: content,
				"db/platforms/mastodon/new.share:mastodon.extracted.txt.STAMP.queued": "My draft #tag",
				"db/trashbin/new.share:mastodon.extracted.txt.STAMP.trash":            "My draft #tag",
			}
			if got := readFilesUnstamped(t, dir); !maps.Equal(got, want) {
				t.Errorf("got files %q, want %q", got, want)
			}
		})
	}
}
