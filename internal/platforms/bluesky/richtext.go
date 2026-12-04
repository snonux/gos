package bluesky

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Bluesky does not detect links or hashtags in a post's text itself: they
// are only clickable when the record carries "facets", each marking a span
// of the text by UTF-8 *byte* offsets (not character offsets) and saying
// what it is. See https://docs.bsky.app/docs/advanced-guides/post-richtext.

const (
	linkFeatureType = "app.bsky.richtext.facet#link"
	tagFeatureType  = "app.bsky.richtext.facet#tag"

	// maxDisplayURLLen is how many characters of a URL (without its scheme)
	// are shown in the post text. Longer ones are cut and end in "…"; the
	// link facet still points to the full URL. Bluesky counts the displayed
	// text against its 300 character limit, so this keeps link-heavy posts
	// short, like the official app does.
	maxDisplayURLLen = 30
	// maxTagLen is Bluesky's limit for a hashtag (without the "#").
	maxTagLen = 64
)

var (
	// urlRe matches the same URLs as entry.extractURLs, so the link card and
	// the facets agree with what gos considers a URL elsewhere.
	urlRe = regexp.MustCompile(`(http://|https://|ftp://)[^\s]+`)
	// tagRe matches hashtags including non-ASCII letters (e.g. #Gödel);
	// Go's \w would stop at the "ö".
	tagRe = regexp.MustCompile(`#[\p{L}\p{M}\p{N}_]+`)
)

type facet struct {
	Index    byteSlice `json:"index"`
	Features []feature `json:"features"`
}

type byteSlice struct {
	ByteStart int `json:"byteStart"`
	ByteEnd   int `json:"byteEnd"`
}

type feature struct {
	Type string `json:"$type"`
	URI  string `json:"uri,omitempty"`
	Tag  string `json:"tag,omitempty"`
}

// span is a link or hashtag found in the original content, by byte offsets
// into that content.
type span struct {
	start, end int
	link       bool
}

// buildRichText turns a post's content into the text that is actually
// posted, plus its facets. URLs are shortened for display (see
// shortenURL) and get a link facet pointing to the full URL; hashtags get a
// tag facet. Facet offsets refer to the returned text.
func buildRichText(content string) (string, []facet) {
	spans := findURLSpans(content)
	spans = append(spans, findTagSpans(content, spans)...)
	slices.SortFunc(spans, func(a, b span) int { return a.start - b.start })

	var (
		b      strings.Builder
		facets []facet
		last   int
	)
	for _, s := range spans {
		b.WriteString(content[last:s.start])
		start := b.Len()
		matched := content[s.start:s.end]
		var feat feature
		if s.link {
			b.WriteString(shortenURL(matched))
			feat = feature{Type: linkFeatureType, URI: matched}
		} else {
			b.WriteString(matched)
			feat = feature{Type: tagFeatureType, Tag: strings.TrimPrefix(matched, "#")}
		}
		facets = append(facets, facet{
			Index:    byteSlice{ByteStart: start, ByteEnd: b.Len()},
			Features: []feature{feat},
		})
		last = s.end
	}
	b.WriteString(content[last:])
	return b.String(), facets
}

// displayLen is the length Bluesky will count for content once it has been
// posted: the characters of the text with shortened URLs. It counts runes,
// which is an upper bound for Bluesky's graphemes (an emoji made of several
// runes counts more than once), so it never lets a too-long post through.
func displayLen(content string) int {
	text, _ := buildRichText(content)
	return utf8.RuneCountInString(text)
}

// firstLinkURI returns the full URL of the first link facet, if any; it is
// the URL the link card is built for.
func firstLinkURI(facets []facet) (string, bool) {
	for _, f := range facets {
		for _, feat := range f.Features {
			if feat.Type == linkFeatureType {
				return feat.URI, true
			}
		}
	}
	return "", false
}

// findURLSpans finds the URLs in content. Trailing punctuation is not part
// of a URL, so "see https://foo.zone." links to https://foo.zone.
func findURLSpans(content string) []span {
	var spans []span
	for _, loc := range urlRe.FindAllStringIndex(content, -1) {
		end := loc[0] + len(trimURLPunctuation(content[loc[0]:loc[1]]))
		spans = append(spans, span{start: loc[0], end: end, link: true})
	}
	return spans
}

// trimURLPunctuation strips trailing sentence punctuation and quotes from a
// URL. A closing parenthesis is kept if the URL itself opened one, as in
// Wikipedia links like https://en.wikipedia.org/wiki/Go_(game).
func trimURLPunctuation(url string) string {
	for url != "" {
		last := url[len(url)-1]
		switch {
		case strings.IndexByte(".,;:!?'\"", last) >= 0:
		case last == ')' && strings.Count(url, "(") < strings.Count(url, ")"):
		default:
			return url
		}
		url = url[:len(url)-1]
	}
	return url
}

// findTagSpans finds the hashtags in content which are not inside one of the
// given URL spans (e.g. a #fragment). A hashtag must start the text or
// follow whitespace or an opening bracket, so "foo#bar" is not one, and it
// must not be all digits ("#1") or longer than Bluesky allows.
func findTagSpans(content string, urls []span) []span {
	var spans []span
	for _, loc := range tagRe.FindAllStringIndex(content, -1) {
		if insideAny(loc[0], urls) {
			continue
		}
		if prev, _ := utf8.DecodeLastRuneInString(content[:loc[0]]); loc[0] > 0 &&
			!unicode.IsSpace(prev) && prev != '(' && prev != '[' {
			continue
		}
		tag := content[loc[0]+1 : loc[1]]
		if utf8.RuneCountInString(tag) > maxTagLen || strings.TrimFunc(tag, unicode.IsDigit) == "" {
			continue
		}
		spans = append(spans, span{start: loc[0], end: loc[1]})
	}
	return spans
}

func insideAny(pos int, spans []span) bool {
	for _, s := range spans {
		if pos >= s.start && pos < s.end {
			return true
		}
	}
	return false
}

// shortenURL returns how a URL is displayed in the post text: without its
// scheme, and cut to maxDisplayURLLen characters ending in "…" when longer.
func shortenURL(url string) string {
	if i := strings.Index(url, "://"); i >= 0 {
		url = url[i+3:]
	}
	if utf8.RuneCountInString(url) <= maxDisplayURLLen {
		return url
	}
	runes := []rune(url)
	return string(runes[:maxDisplayURLLen-1]) + "…"
}
