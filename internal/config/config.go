package config

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/snonux/gos/internal/colour"
)

// Config holds the application configuration loaded from the JSON config file.
// It contains secrets, credentials, and various settings for the application.
type Config struct {
	LastRunEpoch        int64 `json:"LastRunEpoch,omitempty"`
	MastodonURL         string
	MastodonAccessToken string
	LinkedInClientID    string
	LinkedInSecret      string
	LinkedInRedirectURL string
	// Optional LinkedIn API version header value (e.g., "202502").
	// When set, requests include `LinkedIn-Version: <value>`.
	// Leave empty to omit the header and use LinkedIn's default.
	LinkedInVersion string `json:"LinkedInVersion,omitempty"`
	// Will be updated by gos automatically, after successful oauth2
	LinkedInAccessToken string `json:"LinkedInAccessToken,omitempty"`
	// Will be updated by gos automatically, after successful oauth2
	LinkedInPersonID string `json:"LinkedInPersonID,omitempty"`
	// Bluesky account handle, e.g. "foo.bsky.social" or a custom domain.
	BlueskyHandle string `json:"BlueskyHandle,omitempty"`
	// Bluesky app password (Settings -> Privacy and security -> App
	// passwords), not the account password. gos logs in with it on every
	// post, so no Bluesky session tokens are stored here.
	BlueskyAppPassword string `json:"BlueskyAppPassword,omitempty"`
	// Optional Bluesky PDS base URL. Leave empty for https://bsky.social;
	// only needed for self-hosted PDSes.
	BlueskyPDS string `json:"BlueskyPDS,omitempty"`
	// Pause posting between these dates (format: "2006-01-02")
	PauseStart string `json:"PauseStart,omitempty"`
	PauseEnd   string `json:"PauseEnd,omitempty"`
}

func New(configPath string, composeEntry bool) (Config, error) {
	var conf Config

	_, err := os.Stat(configPath)
	if os.IsNotExist(err) {
		if !composeEntry {
			return conf, fmt.Errorf("no config file %s", configPath)
		}
		// Create empty new config for compose mode.
		return conf, conf.WriteToDisk(configPath)
	}

	file, err := os.Open(configPath)
	if err != nil {
		return conf, fmt.Errorf("failed to open file: %w", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			// Log the error but don't fail the operation since we've already written the data
			colour.Errorln("Error closing file:", err)
		}
	}()

	bytes, err := io.ReadAll(file)
	if err != nil {
		return conf, fmt.Errorf("failed to read file: %w", err)
	}

	if err := json.Unmarshal(bytes, &conf); err != nil {
		return conf, fmt.Errorf("failed to unmarshal JSON: %w", err)
	}

	return conf, nil
}

func (s Config) WriteToDisk(configPath string) error {
	colour.Infoln("Writing", configPath)
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		return err
	}

	bytes, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}
	tmpConfigPath := fmt.Sprintf("%s.tmp", configPath)
	// The config holds API secrets and access tokens, so only the owner may
	// read it. Chmod as well, in case a stale temp file already existed.
	file, err := os.OpenFile(tmpConfigPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("failed to create file: %w", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			// Log the error but don't fail the operation since we've already written the data
			colour.Errorln("Error closing file:", err)
		}
	}()
	if err := file.Chmod(0o600); err != nil {
		return fmt.Errorf("failed to restrict file permissions: %w", err)
	}

	if _, err := file.Write(bytes); err != nil {
		return fmt.Errorf("failed to write to file: %w", err)
	}

	return os.Rename(tmpConfigPath, configPath)
}

// IsPaused checks if the current time falls within the configured pause period
func (c Config) IsPaused() (bool, error) {
	if c.PauseStart == "" || c.PauseEnd == "" {
		return false, nil
	}

	now := time.Now()
	startDate, err := time.Parse("2006-01-02", c.PauseStart)
	if err != nil {
		return false, fmt.Errorf("invalid PauseStart date format '%s', expected YYYY-MM-DD: %w", c.PauseStart, err)
	}

	endDate, err := time.Parse("2006-01-02", c.PauseEnd)
	if err != nil {
		return false, fmt.Errorf("invalid PauseEnd date format '%s', expected YYYY-MM-DD: %w", c.PauseEnd, err)
	}

	// Set time to start of day for start date and end of day for end date
	startDate = time.Date(startDate.Year(), startDate.Month(), startDate.Day(), 0, 0, 0, 0, now.Location())
	endDate = time.Date(endDate.Year(), endDate.Month(), endDate.Day(), 23, 59, 59, 999999999, now.Location())

	return (now.After(startDate) || now.Equal(startDate)) && (now.Before(endDate) || now.Equal(endDate)), nil
}
