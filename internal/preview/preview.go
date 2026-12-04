// Package preview builds link preview cards (title, description, thumbnail)
// for the first URL of a post. It is shared by the platforms that render
// such cards themselves: LinkedIn (article content) and Bluesky
// (app.bsky.embed.external). Every failure while scraping is non-fatal: the
// caller still gets a usable Preview, falling back to the bare URL as title.
package preview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/snonux/gos/internal/colour"
	"github.com/snonux/gos/internal/config"
	"github.com/snonux/gos/internal/oi"
	"golang.org/x/net/html"
)

var (
	errNoTitleElementFound = errors.New("no title element found")
	errNoImageElementFound = errors.New("no image element found")
)

// Preview describes the link card for a post's first URL. The zero value
// means "no card" (the post had no URL).
type Preview struct {
	title, description, thumbnailURL, thumbnailDownloadPath, url string
}

// pageMeta is what extract scrapes from a page's HTML.
type pageMeta struct {
	title, description, imageURL string
}

// New scrapes the first of urls for a title, a description and the first
// image, and downloads that image into args.CacheDir. A missing title falls
// back to the URL; any other scraping or download error just leaves the
// respective field empty, so posting never fails because of a preview.
func New(ctx context.Context, args config.Args, urls []string) (Preview, error) {
	var p Preview
	if len(urls) == 0 {
		return p, nil
	}
	p.url = urls[0]

	meta, err := extractFromURL(ctx, urls[0])
	p.title, p.description, p.thumbnailURL = meta.title, meta.description, meta.imageURL
	if err != nil {
		if errors.Is(err, errNoTitleElementFound) || p.title == "" {
			colour.Infoln("Setting title to", urls[0])
			p.title = urls[0]
		}
		if errors.Is(err, errNoImageElementFound) {
			colour.Infoln("URL", urls[0], "is without any image, that's fine, though.")
		}
		if !errors.Is(err, errNoTitleElementFound) && !errors.Is(err, errNoImageElementFound) {
			colour.Infoln("Skipping preview metadata for", urls[0], "due to", err)
			return p, nil
		}
	}

	if p.thumbnailURL != "" {
		if p.thumbnailDownloadPath, err = p.DownloadImage(ctx, args.CacheDir); err != nil {
			colour.Infoln("Skipping preview image for", urls[0], "due to", err)
			p.thumbnailDownloadPath = ""
			return p, nil
		}
		colour.Infoln("Downloaded preview image to ", p.thumbnailDownloadPath)
	}
	return p, nil
}

func (p Preview) String() string {
	if p.thumbnailURL != "" {
		return fmt.Sprintf("Title: %s; URL: %s, Image: %s", p.title, p.url, p.thumbnailURL)
	}
	return fmt.Sprintf("Title: %s; URL: %s", p.title, p.url)
}

// TitleAndURL returns the card's title and URL; ok is false when there is no
// card to render.
func (p Preview) TitleAndURL() (string, string, bool) {
	return p.title, p.url, p.url != "" && p.title != ""
}

// Description returns the page's meta/og description, or "" if it has none.
func (p Preview) Description() string {
	return p.description
}

// Thumbnail returns the local path of the downloaded preview image, if any.
func (p Preview) Thumbnail() (string, bool) {
	return p.thumbnailDownloadPath, p.thumbnailDownloadPath != ""
}

// DownloadImage downloads the thumbnail into destPath and returns the local
// file path. Data URIs are skipped (returning "" and no error).
func (p Preview) DownloadImage(ctx context.Context, destPath string) (string, error) {
	// Skip data URIs - they can't be downloaded and don't provide meaningful images
	if u, err := url.Parse(p.thumbnailURL); err == nil && u.Scheme == "data" {
		colour.Infoln("Skipping data URI image, using article metadata instead")
		return "", nil
	}
	if destPath == "" {
		// Without this guard the image would be written to "/<name>".
		return "", errors.New("no cache directory configured for preview images")
	}

	if err := oi.EnsureDir(destPath); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.thumbnailURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log the error but don't fail the operation since we've already read the data
			colour.Errorln("Error closing response body:", err)
		}
	}()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("bad status while trying to download image: %s", resp.Status)
	}

	return saveBody(resp.Body, filepath.Join(destPath, filepath.Base(p.thumbnailURL)))
}

// saveBody writes body to destFile and returns destFile.
func saveBody(body io.Reader, destFile string) (string, error) {
	out, err := os.Create(destFile)
	if err != nil {
		return destFile, fmt.Errorf("%s: %w", destFile, err)
	}
	defer func() {
		if err := out.Close(); err != nil {
			// Log the error but don't fail the operation since we've already written the data
			colour.Errorln("Error closing output file:", err)
		}
	}()
	_, err = io.Copy(out, body)
	return destFile, err
}

func findTitle(n *html.Node) (string, error) {
	var title string
	var traverse func(*html.Node)
	traverse = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "title" {
			if n.FirstChild != nil {
				title = n.FirstChild.Data
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			traverse(c)
		}
	}
	traverse(n)
	if title == "" {
		return "", errNoTitleElementFound
	}
	return title, nil
}

// findDescription returns the content of <meta property="og:description">,
// or else of <meta name="description">. A page without either is fine, so
// there is no error: the result is just "".
func findDescription(n *html.Node) string {
	var ogDesc, metaDesc string
	var traverse func(*html.Node)
	traverse = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "meta" {
			key, content := metaKeyAndContent(n)
			switch {
			case key == "og:description" && ogDesc == "":
				ogDesc = content
			case key == "description" && metaDesc == "":
				metaDesc = content
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			traverse(c)
		}
	}
	traverse(n)
	if ogDesc != "" {
		return ogDesc
	}
	return metaDesc
}

// metaKeyAndContent returns a <meta> element's name (or property, as used by
// Open Graph), lowercased, and its trimmed content attribute.
func metaKeyAndContent(n *html.Node) (string, string) {
	var key, content string
	for _, attr := range n.Attr {
		switch attr.Key {
		case "name", "property":
			key = strings.ToLower(attr.Val)
		case "content":
			content = strings.TrimSpace(attr.Val)
		}
	}
	return key, content
}

func findFirstImage(n *html.Node) (string, error) {
	var imageURL string
	var traverse func(*html.Node) bool
	traverse = func(n *html.Node) bool {
		if n.Type == html.ElementNode && n.Data == "img" {
			for _, attr := range n.Attr {
				if attr.Key == "src" {
					imageURL = attr.Val
					return true // Stop searching when the first image's URL is found
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if traverse(c) {
				return true
			}
		}
		return false
	}
	if !traverse(n) {
		return "", errNoImageElementFound
	}
	return imageURL, nil
}

func resolveURL(baseURL, rawURL string) (string, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return "", fmt.Errorf("failed to parse base URL: %w", err)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("failed to parse raw URL: %w", err)
	}
	return base.ResolveReference(u).String(), nil
}

func extractFromURL(ctx context.Context, url string) (pageMeta, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return pageMeta{}, fmt.Errorf("failed to create request: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return pageMeta{}, fmt.Errorf("failed to get URL: %w", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log the error but don't fail the operation since we've already read the data
			colour.Errorln("Error closing response body:", err)
		}
	}()

	if resp.StatusCode != http.StatusOK {
		return pageMeta{}, fmt.Errorf("failed to get a successful response: %v", resp.StatusCode)
	}

	return extract(url, resp.Body)
}

// extract parses htmlBody and returns whatever metadata it found. A missing
// title or image is reported via errNoTitleElementFound/errNoImageElementFound
// (joined), but the other fields are still filled in.
func extract(url string, htmlBody io.Reader) (pageMeta, error) {
	var meta pageMeta
	doc, err := html.Parse(htmlBody)
	if err != nil {
		return meta, fmt.Errorf("failed to parse HTML: %w", err)
	}

	var errs error
	if meta.title, err = findTitle(doc); err != nil {
		errs = errors.Join(errs, err)
	}
	meta.description = findDescription(doc)

	imageURL, err := findFirstImage(doc)
	if err != nil {
		errs = errors.Join(errs, err)
	} else if imageURL != "" {
		if imageURL, err = resolveURL(url, imageURL); err != nil {
			errs = errors.Join(errs, err)
		}
	}
	meta.imageURL = imageURL

	return meta, errs
}
