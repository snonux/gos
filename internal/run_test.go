package internal

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/snonux/gos/internal/config"
)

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
