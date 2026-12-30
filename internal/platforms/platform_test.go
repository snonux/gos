package platforms

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/gos/internal/colour"
	"git.buetow.org/gos/internal/config"
	"git.buetow.org/gos/internal/entry"
	"git.buetow.org/gos/internal/prompt"
)

const queuedName = "post.txt.20260101-000000.queued"

// outcome is what Post did with a queued entry. It is also the HTTP transport
// during the test, so no request leaves the process. It accepts any LinkedIn
// login and post.
type outcome struct {
	files     []string // In the gos dir, which only had the queued entry
	unread    string   // Answers that no prompt has read
	requests  []string
	successes []string // Success messages
}

func (o *outcome) RoundTrip(req *http.Request) (*http.Response, error) {
	o.requests = append(o.requests, req.Method+" "+req.URL.String())
	status := http.StatusOK
	if req.Method == http.MethodPost {
		status = http.StatusCreated
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"sub":"me"}`))}, nil
}

// answerPrompts makes answers the stdin for the rest of the test.
func answerPrompts(t *testing.T, answers string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(answers), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdin
	os.Stdin = file
	t.Cleanup(func() {
		os.Stdin = orig
		_ = file.Close()
	})
}

// postQueued calls Post for a new queued entry.
func postQueued(t *testing.T, p Platform, args config.Args, sizeLimit int, content, answers string) (outcome, error) {
	t.Helper()
	args.GosDir = t.TempDir()
	path := filepath.Join(args.GosDir, queuedName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	en, err := entry.New(path)
	if err != nil {
		t.Fatal(err)
	}

	var got outcome
	origTransport, origSuccessfln := http.DefaultTransport, colour.Successfln
	t.Cleanup(func() { http.DefaultTransport, colour.Successfln = origTransport, origSuccessfln })
	http.DefaultTransport = &got
	colour.Successfln = func(format string, a ...any) {
		got.successes = append(got.successes, fmt.Sprintf(format, a...))
	}
	answerPrompts(t, answers)
	t.Setenv("EDITOR", "") // Never start a real one.

	postErr := p.Post(context.Background(), args, sizeLimit, en)

	unread, err := io.ReadAll(os.Stdin)
	if err != nil {
		t.Fatal(err)
	}
	got.unread = string(unread)
	files, err := os.ReadDir(args.GosDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		got.files = append(got.files, file.Name())
	}
	return got, postErr
}

// TestPostDryRun guards against dry runs that mark the entry posted, or even
// post it. Any prompt is answered with yes, so that a dry run that doesn't stop
// in time goes all the way.
func TestPostDryRun(t *testing.T) {
	args := config.Args{DryRun: true, Config: config.Config{
		LinkedInAccessToken: "token", LinkedInPersonID: "me",
		BlueskyHandle: "me.bsky.social", BlueskyAppPassword: "app-pass",
	}}
	want := outcome{files: []string{queuedName}, unread: "y\n"}
	for _, platform := range []Platform{"bluesky", "linkedin", "mastodon", "noop", "snonux"} {
		for name, sizeLimit := range map[string]int{"fits": 10, "too long": 9} {
			t.Run(platform.String()+"/"+name, func(t *testing.T) {
				got, err := postQueued(t, platform, args, sizeLimit, "Hello #gos", "y\n")
				if err != nil {
					t.Errorf("dry run failed: %v", err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("dry run: got %+q, want %+q", got, want)
				}
			})
		}
	}
}

// TestPostNoop guards against holding back real runs, too: they must still
// prompt, and mark the entry posted only if it was.
func TestPostNoop(t *testing.T) {
	tests := map[string]struct {
		answers   string
		sizeLimit int
		wantErr   error
		wantExt   string
	}{
		"confirmed": {"y\n", 10, nil, ".posted"},
		"declined":  {"n\nn\n", 10, prompt.ErrAborted, ".queued"},
		"too long":  {"\n", 9, entry.ErrSizeLimitExceeded, ".queued"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := postQueued(t, "noop", config.Args{}, tt.sizeLimit, "Hello #gos", tt.answers)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("got error %v, want %v", err, tt.wantErr)
			}
			if len(got.files) != 1 || filepath.Ext(got.files[0]) != tt.wantExt {
				t.Errorf("got files %q, want one %s file", got.files, tt.wantExt)
			}
			if claimed := len(got.successes) > 0; got.unread != "" || claimed != (tt.wantErr == nil) {
				t.Errorf("unexpected prompts or success messages: %+q", got)
			}
		})
	}
}

func TestDeclinePost(t *testing.T) {
	for _, tt := range []struct {
		name    string
		answers string
		wantErr error
	}{
		{"delete at preview", "n\ny\n", prompt.ErrDeleted},
		{"keep after link check", "y\nn\nn\nn\n", prompt.ErrAborted},
		{"delete after link check", "y\nn\nn\nyes\n", prompt.ErrDeleted},
		{"no deletion answer", "n\n", io.EOF},
		{"direct delete", "d\n", prompt.ErrDeleted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := postQueued(t, "mastodon", config.Args{}, 500, "See https://example.com", tt.answers)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("got error %v, want %v", err, tt.wantErr)
			}
			var want outcome
			if tt.wantErr != prompt.ErrDeleted {
				want.files = []string{queuedName}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %+q, want %+q", got, want)
			}
		})
	}
}
