// Package bluesky posts entries to Bluesky through the AT Protocol XRPC API.
//
// gos logs in with the account handle and an app password (com.atproto.
// server.createSession) on every post instead of storing session tokens:
// it posts at most a few times per run, far below the createSession rate
// limit. The post text gets facets so its links and hashtags are clickable,
// long URLs are shortened for display, and the first URL gets a link card
// (app.bsky.embed.external) built from the shared preview package.
package bluesky

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/snonux/gos/internal/colour"
	"github.com/snonux/gos/internal/config"
	"github.com/snonux/gos/internal/entry"
	"github.com/snonux/gos/internal/preview"
	"github.com/snonux/gos/internal/prompt"
)

const (
	postCollection    = "app.bsky.feed.post"
	externalEmbedType = "app.bsky.embed.external"
	// previewTimeout bounds scraping the page and downloading its image for
	// the link card, like linkedInTimeout does for LinkedIn's preview.
	previewTimeout = 10 * time.Second
)

var errNotConfigured = errors.New("bluesky not configured: set BlueskyHandle and BlueskyAppPassword " +
	"in the gos config file, or drop Bluesky from -platforms")

// postRecord is an app.bsky.feed.post record.
type postRecord struct {
	Type      string         `json:"$type"`
	Text      string         `json:"text"`
	Facets    []facet        `json:"facets,omitempty"`
	CreatedAt string         `json:"createdAt"`
	Embed     *externalEmbed `json:"embed,omitempty"`
}

// externalEmbed is an app.bsky.embed.external link card.
type externalEmbed struct {
	Type     string   `json:"$type"`
	External external `json:"external"`
}

type external struct {
	URI         string `json:"uri"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Thumb is the blob reference returned by uploadBlob, passed through
	// unchanged.
	Thumb json.RawMessage `json:"thumb,omitempty"`
}

// Post asks for confirmation and then posts the entry to Bluesky. sizeLimit
// is compared against displayLen: the characters of the text as posted,
// with URLs shortened, which is what Bluesky's 300 character limit counts.
func Post(ctx context.Context, args config.Args, sizeLimit int, en entry.Entry) error {
	conf := args.Config
	if conf.BlueskyHandle == "" || conf.BlueskyAppPassword == "" {
		return errNotConfigured
	}
	if args.DryRun {
		if _, _, err := en.ContentWithLimitFunc(sizeLimit, displayLen); err != nil {
			return err
		}
		colour.Infoln("Not posting", en, "to Bluesky as dry-run enabled")
		return nil
	}
	content, err := confirm(en, sizeLimit)
	if err != nil {
		return err
	}
	// After confirm so edits during the confirm loop are included.
	if err := prompt.MaybeOpenURLs(args.OAuth2Browser, content); err != nil {
		return err
	}
	uri, err := publish(ctx, args, content)
	if err != nil {
		return err
	}
	colour.Infoln("Posted to Bluesky as", uri)
	return nil
}

// confirm returns the content once it fits sizeLimit and the user agreed to
// post it. Editing in the confirm prompt can make the post too long again,
// so it is checked (and the user asked to shorten it) until both hold.
func confirm(en entry.Entry, sizeLimit int) (string, error) {
	for {
		content, _, err := en.ContentWithLimitFunc(sizeLimit, displayLen)
		if err != nil {
			return "", err
		}
		content, err = prompt.FileAction("Do you want to post this message to Bluesky?",
			content, en.Path, prompt.RandomOption)
		if err != nil {
			return "", err
		}
		if displayLen(content) <= sizeLimit {
			return content, nil
		}
		colour.Warnln("The edited post is too long for Bluesky again")
	}
}

// publish logs in and creates the post with its facets and link card. It
// has no prompts, so tests can drive it against a fake PDS.
func publish(ctx context.Context, args config.Args, content string) (string, error) {
	c := newClient(args.Config.BlueskyPDS)
	if err := c.login(ctx, args.Config.BlueskyHandle, args.Config.BlueskyAppPassword); err != nil {
		return "", err
	}
	text, facets := buildRichText(content)
	rec := postRecord{
		Type:      postCollection,
		Text:      text,
		Facets:    facets,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if uri, ok := firstLinkURI(facets); ok {
		rec.Embed = linkCard(ctx, args, c, uri)
	}
	return c.createPost(ctx, rec)
}

// linkCard builds the link card for uri, or returns nil when the page gives
// nothing usable. Like LinkedIn's preview, nothing here can fail the post:
// a missing thumbnail just means a card without an image.
func linkCard(ctx context.Context, args config.Args, c *client, uri string) *externalEmbed {
	previewCtx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	prev, err := preview.New(previewCtx, args, []string{uri})
	if err != nil {
		colour.Infoln("Skipping Bluesky link card for", uri, "due to", err)
		return nil
	}
	title, url, ok := prev.TitleAndURL()
	if !ok {
		return nil
	}
	embed := &externalEmbed{
		Type:     externalEmbedType,
		External: external{URI: url, Title: title, Description: prev.Description()},
	}
	if path, ok := prev.Thumbnail(); ok {
		blob, err := uploadThumb(ctx, c, path)
		if err != nil {
			colour.Infoln("Bluesky link card without image:", err)
			return embed
		}
		embed.External.Thumb = blob
	}
	return embed
}

// uploadThumb uploads the image at path as a blob, refusing anything that is
// not an image or is larger than Bluesky accepts.
func uploadThumb(ctx context.Context, c *client, path string) (json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) > maxBlobSize {
		return nil, fmt.Errorf("thumbnail %s has %d bytes, over Bluesky's limit of %d", path, len(data), maxBlobSize)
	}
	mimeType := http.DetectContentType(data)
	if !strings.HasPrefix(mimeType, "image/") {
		return nil, fmt.Errorf("thumbnail %s is %s, not an image", path, mimeType)
	}
	return c.uploadBlob(ctx, data, mimeType)
}
