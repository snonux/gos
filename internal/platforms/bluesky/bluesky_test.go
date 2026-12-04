package bluesky

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/snonux/gos/internal/config"
	"github.com/snonux/gos/internal/entry"
)

func queuedEntry(t *testing.T, content string) entry.Entry {
	t.Helper()
	path := filepath.Join(t.TempDir(), "post.txt.20241111-111111.queued")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	en, err := entry.New(path)
	if err != nil {
		t.Fatal(err)
	}
	return en
}

func TestPostNotConfigured(t *testing.T) {
	en := queuedEntry(t, "Hello")
	err := Post(context.Background(), config.Args{DryRun: true}, 300, en)
	if !errors.Is(err, errNotConfigured) {
		t.Fatalf("expected errNotConfigured, got %v", err)
	}
}

// TestPostDryRun must not touch the network: the PDS URL is unroutable, so
// any call would fail the test.
func TestPostDryRun(t *testing.T) {
	en := queuedEntry(t, "Hello #gos https://foo.zone/")
	args := config.Args{DryRun: true, Config: config.Config{
		BlueskyHandle: "me.bsky.social", BlueskyAppPassword: "app-pass", BlueskyPDS: "http://127.0.0.1:1",
	}}
	if err := Post(context.Background(), args, 300, en); err != nil {
		t.Fatalf("expected dry run to succeed without network, got %v", err)
	}
}
