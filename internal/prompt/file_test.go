package prompt

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// fakeEditor writes a shell script that acts as $EDITOR: it records the path
// it was invoked with into logPath, then appends " edited" to that file.
// exitCode lets a test simulate an editor that fails.
func fakeEditor(t *testing.T, logPath string, exitCode int) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "editor.sh")
	body := "#!/bin/sh\nprintf '%s' \"$1\" > '" + logPath + "'\n" +
		"printf ' edited' >> \"$1\"\nexit " + strconv.Itoa(exitCode) + "\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestEditFileQueuedUsesTxtSuffix(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "editor.log")
	t.Setenv("EDITOR", fakeEditor(t, logPath, 0))

	filePath := filepath.Join(dir, "post.txt.20260101-000000.queued")
	if err := os.WriteFile(filePath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := EditFile(filePath); err != nil {
		t.Fatalf("EditFile: %v", err)
	}

	editedPath, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(editedPath), ".txt") {
		t.Errorf("editor got %q, want a path ending in .txt", editedPath)
	}
	if _, err := os.Stat(string(editedPath)); !os.IsNotExist(err) {
		t.Errorf("temporary file %q was not removed (stat err: %v)", editedPath, err)
	}

	got, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello edited" {
		t.Errorf("content = %q, want %q", got, "hello edited")
	}
}

func TestEditFileTxtEditedInPlace(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "editor.log")
	t.Setenv("EDITOR", fakeEditor(t, logPath, 0))

	filePath := filepath.Join(dir, "compose.ask.txt")
	if err := EditFile(filePath); err != nil {
		t.Fatalf("EditFile: %v", err)
	}

	editedPath, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(editedPath) != filePath {
		t.Errorf("editor got %q, want %q", editedPath, filePath)
	}
}

func TestEditFileFailingEditorKeepsOriginal(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "editor.log")
	t.Setenv("EDITOR", fakeEditor(t, logPath, 1))

	filePath := filepath.Join(dir, "post.txt.20260101-000000.queued")
	if err := os.WriteFile(filePath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := EditFile(filePath); err == nil {
		t.Fatal("expected an error from a failing editor")
	}

	got, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello" {
		t.Errorf("content = %q, want original %q", got, "hello")
	}
	editedPath, _ := os.ReadFile(logPath)
	if _, err := os.Stat(string(editedPath)); !os.IsNotExist(err) {
		t.Errorf("temporary file %q was not removed (stat err: %v)", editedPath, err)
	}
}
