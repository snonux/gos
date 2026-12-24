// Package entry handles the representation and manipulation of social media post entries.
// It defines the Entry struct and provides methods for parsing, modifying, and posting entries.
package entry

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"git.buetow.org/gos/internal/colour"
	"git.buetow.org/gos/internal/oi"
	"git.buetow.org/gos/internal/prompt"
	"git.buetow.org/gos/internal/timestamp"
)

// State represents the lifecycle state of an entry.
type State int

const (
	// Unknown represents the unknown state of an entry.
	Unknown State = iota
	// Inboxed represents the inboxed state of an entry.
	Inboxed State = iota
	// Queued represents the queued state of an entry.
	Queued State = iota
	// Posted represents the posted state of an entry.
	Posted State = iota
)

// validTags contains the list of valid tags that can be applied to entries.
var validTags = []string{"ask", "prio", "now"}

// ErrSizeLimitExceeded is returned when an entry exceeds the size limit for a platform.
var ErrSizeLimitExceeded = errors.New("message size limit exceeded")

// String returns the string representation of the State.
func (s State) String() string {
	switch s {
	case Unknown:
		return "unknown"
	case Inboxed:
		return "inboxed"
	case Queued:
		return "queued"
	case Posted:
		return "posted"
	default:
		panic(fmt.Sprintf("unknown state: %d", int(s)))
	}
}

var Zero = Entry{}
var Zeroes = []Entry{}

type Entry struct {
	Path  string
	Time  time.Time
	State State
	Tags  map[string]struct{}
}

func (en Entry) String() string {
	if en.State == Inboxed {
		return fmt.Sprintf("Path:%s;State:%s", en.Path, en.State)
	}
	return fmt.Sprintf("Path:%s;Stamp:%s,State:%s", en.Path, en.Time.Format(timestamp.Format), en.State)
}

// filePath format: /foo/foobarbaz.something.here.txt.STAMP.{posted,queued}
// or for inboxed: /foo.txt
// or inboxed with tags: /foo.prio.ask.txt
func New(filePath string) (Entry, error) {
	en := Entry{Path: filePath, Tags: make(map[string]struct{})}

	// We want to get the STAMP!
	parts := strings.Split(filePath, ".")
	if len(parts) < 2 {
		// Could be 2 if inboxed
		return en, fmt.Errorf("not a valid entry path: %s", filePath)
	}
	en.extractTags(parts)

	switch parts[len(parts)-1] {
	case "queued":
		en.State = Queued
	case "posted":
		en.State = Posted
	default:
		en.State = Inboxed
		return en, nil
	}

	if len(parts) < 4 {
		// If not inboxed, must be longer.
		return en, fmt.Errorf("not a valid entry path: %s", filePath)
	}

	var err error
	if en.Time, err = timestamp.Parse(parts[len(parts)-2]); err != nil {
		return en, err
	}

	if en.Time.Before(timestamp.OldestValidTime()) {
		return en, fmt.Errorf("entry time does not seem legit, it is too old: %v", en.Time)
	}

	return en, nil
}

func (en *Entry) Content() (string, []string, error) {
	content, err := oi.SlurpAndTrim(en.Path)
	return content, extractURLs(content), err
}

// Returns the Name, e.g. foo.bar.baz from /path/foo.bar.baz.TIMESTAMP.posted
func (en *Entry) Name() string {
	base := filepath.Base(en.Path)
	parts := strings.Split(base, ".")

	offset := len(parts)

	switch en.State {
	case Queued:
		fallthrough
	case Posted:
		offset -= 2
	}

	return strings.Join(parts[:offset], ".")
}

// ContentWithLimit returns the content and URLs, making sure the content is
// at most sizeLimit bytes long (see ContentWithLimitFunc, also for dryRun).
func (en Entry) ContentWithLimit(sizeLimit int, dryRun bool) (string, []string, error) {
	return en.ContentWithLimitFunc(sizeLimit, func(content string) int { return len(content) }, dryRun)
}

// ContentWithLimitFunc returns the content and URLs, making sure that
// measure(content) is at most sizeLimit. Platforms count length differently
// (bytes for most, displayed characters with shortened URLs for Bluesky), so
// the caller supplies the measure. While the content is too long, the user
// is asked to shorten it in the editor and it is checked again. A dry run must
// neither prompt nor change the entry, so with dryRun it only warns about
// content that is too long, and returns it as it is.
func (en Entry) ContentWithLimitFunc(sizeLimit int, measure func(string) int, dryRun bool) (string, []string, error) {
	content, urls, err := en.Content()
	if err != nil {
		return "", urls, err
	}
	if size := measure(content); size > sizeLimit {
		err := fmt.Errorf("%w (%d > %d)", ErrSizeLimitExceeded, size, sizeLimit)
		if dryRun {
			colour.Warnln("Not asking to shorten", en.Path, "as dry-run enabled:", err)
			return content, urls, nil
		}
		if err2 := prompt.Acknowledge("You need to shorten the content as "+err.Error(), content); err2 != nil {
			return "", urls, errors.Join(err, err2)
		}
		if err2 := en.Edit(); err2 != nil {
			return "", urls, errors.Join(err, err2)
		}
		return en.ContentWithLimitFunc(sizeLimit, measure, dryRun)
	}
	return content, urls, nil
}

func (en *Entry) MarkPosted() error {
	if en.State == Inboxed {
		return errors.New("entry still inboxed, can not mark as posted")
	}
	if en.State != Queued {
		return errors.New("entry is not queued")
	}
	if en.State == Posted {
		return errors.New("entry is already posted")
	}
	newPath, err := timestamp.UpdateInFilename(strings.TrimSuffix(en.Path, ".queued")+".posted", -2)
	if err != nil {
		return err
	}
	if err := os.Rename(en.Path, newPath); err != nil {
		return err
	}
	en.State = Posted
	return nil
}

func (en Entry) HasHashtags() (bool, error) {
	content, err := oi.SlurpAndTrim(en.Path)
	if err != nil {
		return false, err
	}
	matched, err := regexp.MatchString(`#\w+`, content)
	if err != nil {
		return false, err
	}
	return matched, nil
}

func (en Entry) HasTag(tag string) bool {
	_, ok := en.Tags[tag]
	return ok
}

func (en Entry) Edit() error {
	if err := prompt.EditFile(en.Path); err != nil {
		return err
	}
	return nil
}

func (en Entry) Remove() error {
	return os.Remove(en.Path)
}

func (en Entry) FileAction(question string) error {
	content, err := oi.SlurpAndTrim(en.Path)
	if err != nil {
		return err
	}
	_, err = prompt.FileAction(question, content, en.Path)
	return err
}

func (en Entry) extractTags(parts []string) {
	for _, part := range parts {
		if slices.Contains(validTags, part) || strings.HasPrefix(part, "share:") {
			en.Tags[part] = struct{}{}
		}
	}
}

func (en Entry) Timestamp() (time.Time, error) {
	fileInfo, err := os.Stat(en.Path)
	if err != nil {
		return time.Time{}, err
	}
	return fileInfo.ModTime(), nil
}

func (en Entry) After(other Entry) (bool, error) {
	t1, err := en.Timestamp()
	if err != nil {
		return false, err
	}
	t2, err := other.Timestamp()
	if err != nil {
		return false, err
	}
	return t1.After(t2), nil
}

func extractURLs(input string) []string {
	urlPattern := `(http://|https://|ftp://)[^\s]+`
	re := regexp.MustCompile(urlPattern)
	return re.FindAllString(input, -1)
}
