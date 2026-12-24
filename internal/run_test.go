package internal

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/gos/internal/config"
)

// runFromDisk runs gos with the config on disk, as Main does, and returns the
// LastRunEpoch that is on disk afterwards.
func runFromDisk(t *testing.T, args config.Args) int64 {
	t.Helper()
	var err error
	if args.Config, err = config.New(args.ConfigPath, false); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	conf, err := config.New(args.ConfigPath, false)
	if err != nil {
		t.Fatal(err)
	}
	return conf.LastRunEpoch
}

// answerPrompt makes answer the stdin for the rest of the test.
func answerPrompt(t *testing.T, answer string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = orig
		_ = r.Close()
	})
	if _, err := w.WriteString(answer); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestRunDryRunKeepsInterval guards against the bug where a dry run saved
// LastRunEpoch, so that the next real run held back its posts for another run
// interval. That real run must post, and save LastRunEpoch. The platform queue
// is empty in the dry run, as only the real run queues the draft.
func TestRunDryRunKeepsInterval(t *testing.T) {
	gosDir := t.TempDir()
	draft := filepath.Join(gosDir, "draft.share:noop.txt")
	if err := os.WriteFile(draft, []byte("My draft #tag"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := config.Args{
		GosDir:      gosDir,
		DryRun:      true,
		Platforms:   map[string]int{"Noop": 2000},
		Target:      2,
		RunInterval: time.Hour,
		ConfigPath:  filepath.Join(t.TempDir(), "gos.json"),
	}
	lastRun := time.Now().Add(-2 * args.RunInterval).Unix()
	if err := (config.Config{LastRunEpoch: lastRun}).WriteToDisk(args.ConfigPath); err != nil {
		t.Fatal(err)
	}

	if got := runFromDisk(t, args); got != lastRun {
		t.Errorf("LastRunEpoch after dry run = %d, want unchanged %d", got, lastRun)
	}

	args.DryRun = false
	answerPrompt(t, "y\n")
	if got := runFromDisk(t, args); got <= lastRun {
		t.Errorf("LastRunEpoch after real run = %d, want later than %d", got, lastRun)
	}
	posted, err := filepath.Glob(filepath.Join(gosDir, "db/platforms/noop/*.posted"))
	if err != nil {
		t.Fatal(err)
	}
	if len(posted) != 1 {
		t.Errorf("real run after dry run posted %q, want the draft", posted)
	}
}

// TestRunDryRunKeepsQueue checks the posting stage of a dry run as a whole. It
// must leave the entry queued and never prompt, not even to remind the user that
// there are fewer than MinQueued entries.
func TestRunDryRunKeepsQueue(t *testing.T) {
	gosDir := t.TempDir()
	queued := filepath.Join(gosDir, "db/platforms/mastodon/post.txt.20260101-000000.queued")
	if err := os.MkdirAll(filepath.Dir(queued), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(queued, []byte("Hello #gos"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := config.Args{
		GosDir:    gosDir,
		DryRun:    true,
		Platforms: map[string]int{"Mastodon": 500},
		Target:    2,
		MinQueued: 2,
	}
	answerPrompt(t, "y\n")

	if err := run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(queued); err != nil {
		t.Errorf("dry run took the entry out of the queue: %v", err)
	}
	if unread, err := io.ReadAll(os.Stdin); err != nil || string(unread) != "y\n" {
		t.Errorf("dry run prompted: unread stdin = %q (%v), want all of it", unread, err)
	}
}

// TestSaveLastRunKeepsNewerDiskState guards against the bug where run wrote
// its startup copy of the config back to disk, overwriting a LinkedIn token
// that the OAuth2 flow had stored during the run (forcing a re-login on
// every run).
func TestSaveLastRunKeepsNewerDiskState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gos.json")
	startup := config.Config{LinkedInAccessToken: "expired", LinkedInPersonID: "old"}
	if err := startup.WriteToDisk(path); err != nil {
		t.Fatal(err)
	}

	// Simulate the OAuth2 flow writing a fresh token mid-run.
	fresh := startup
	fresh.LinkedInAccessToken = "fresh"
	fresh.LinkedInPersonID = "new"
	if err := fresh.WriteToDisk(path); err != nil {
		t.Fatal(err)
	}

	args := config.Args{ConfigPath: path, Config: startup}
	if err := saveLastRun(args, 1234); err != nil {
		t.Fatal(err)
	}

	got, err := config.New(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.LinkedInAccessToken != "fresh" || got.LinkedInPersonID != "new" {
		t.Errorf("token overwritten: got %q/%q, want fresh/new", got.LinkedInAccessToken, got.LinkedInPersonID)
	}
	if got.LastRunEpoch != 1234 {
		t.Errorf("LastRunEpoch = %d, want 1234", got.LastRunEpoch)
	}
}

func TestCheckPauseStatus(t *testing.T) {
	today := time.Now().Format("2006-01-02")
	tests := []struct {
		name       string
		start, end string
		wantPaused bool
		wantErr    bool
	}{
		{"no pause configured", "", "", false, false},
		{"paused today", today, today, true, false},
		{"pause in the past", "2000-01-01", "2000-01-02", false, false},
		{"invalid date", "bogus", today, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := config.Args{Config: config.Config{PauseStart: tt.start, PauseEnd: tt.end}}
			paused, err := checkPauseStatus(args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if paused != tt.wantPaused {
				t.Errorf("paused = %v, want %v", paused, tt.wantPaused)
			}
		})
	}
}

func TestRunIntervalReached(t *testing.T) {
	const now = int64(10_000)
	tests := []struct {
		name     string
		lastRun  int64
		interval time.Duration
		want     bool
	}{
		{"never run before", 0, time.Hour, true},
		{"interval not reached", now - 60, time.Hour, false},
		{"interval exactly reached", now - 3600, time.Hour, true},
		{"interval exceeded", now - 7200, time.Hour, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := config.Args{RunInterval: tt.interval, Config: config.Config{LastRunEpoch: tt.lastRun}}
			if got := runIntervalReached(args, now); got != tt.want {
				t.Errorf("runIntervalReached = %v, want %v", got, tt.want)
			}
		})
	}
}
