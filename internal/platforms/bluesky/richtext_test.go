package bluesky

import (
	"strings"
	"testing"
)

// facetText returns the part of text a facet covers, so the tests can check
// offsets by what they select instead of by hand-counted numbers.
func facetText(t *testing.T, text string, f facet) string {
	t.Helper()
	if f.Index.ByteStart < 0 || f.Index.ByteEnd > len(text) || f.Index.ByteStart > f.Index.ByteEnd {
		t.Fatalf("facet %+v out of range for text of %d bytes", f.Index, len(text))
	}
	return text[f.Index.ByteStart:f.Index.ByteEnd]
}

func TestBuildRichTextLinkAndTags(t *testing.T) {
	text, facets := buildRichText("New post #golang https://foo.zone/x #gos")

	if want := "New post #golang foo.zone/x #gos"; text != want {
		t.Fatalf("expected text %q, got %q", want, text)
	}
	if len(facets) != 3 {
		t.Fatalf("expected 3 facets, got %d: %+v", len(facets), facets)
	}
	// Exact offsets once, for an ASCII text.
	if facets[0].Index != (byteSlice{9, 16}) || facets[0].Features[0] != (feature{Type: tagFeatureType, Tag: "golang"}) {
		t.Errorf("unexpected first facet %+v", facets[0])
	}
	if facets[1].Index != (byteSlice{17, 27}) ||
		facets[1].Features[0] != (feature{Type: linkFeatureType, URI: "https://foo.zone/x"}) {
		t.Errorf("unexpected link facet %+v", facets[1])
	}
	if got := facetText(t, text, facets[2]); got != "#gos" {
		t.Errorf("expected last facet to cover #gos, got %q", got)
	}
}

// TestBuildRichTextMultibyte makes sure offsets are UTF-8 byte offsets: with
// umlauts and an emoji before them, rune offsets would be off.
func TestBuildRichTextMultibyte(t *testing.T) {
	text, facets := buildRichText("Grüße 🎉 #Gödel https://foo.zone/ü")
	if len(facets) != 2 {
		t.Fatalf("expected 2 facets, got %+v", facets)
	}
	if got := facetText(t, text, facets[0]); got != "#Gödel" {
		t.Errorf("expected tag facet to cover #Gödel, got %q", got)
	}
	if facets[0].Features[0].Tag != "Gödel" {
		t.Errorf("expected tag Gödel, got %q", facets[0].Features[0].Tag)
	}
	if got := facetText(t, text, facets[1]); got != "foo.zone/ü" {
		t.Errorf("expected link facet to cover foo.zone/ü, got %q", got)
	}
}

func TestBuildRichTextShortensLongURLs(t *testing.T) {
	long := "https://foo.zone/gemfeed/2024-10-24-a-very-long-blog-post-title.html"
	text, facets := buildRichText("a " + long + " b https://short.org")

	if len(facets) != 2 {
		t.Fatalf("expected 2 facets, got %+v", facets)
	}
	shown := facetText(t, text, facets[0])
	if !strings.HasSuffix(shown, "…") || len([]rune(shown)) != maxDisplayURLLen {
		t.Errorf("expected %d characters ending in …, got %q", maxDisplayURLLen, shown)
	}
	if !strings.HasPrefix(long, "https://"+strings.TrimSuffix(shown, "…")) {
		t.Errorf("shortened %q is not a prefix of %q", shown, long)
	}
	if facets[0].Features[0].URI != long {
		t.Errorf("link facet must keep the full URL, got %q", facets[0].Features[0].URI)
	}
	if got := facetText(t, text, facets[1]); got != "short.org" {
		t.Errorf("short URL should only lose its scheme, got %q", got)
	}
	if !strings.HasSuffix(text, " b short.org") {
		t.Errorf("text after the long URL got mangled: %q", text)
	}
}

func TestBuildRichTextTrailingPunctuation(t *testing.T) {
	table := map[string]string{
		"see https://foo.zone.":                          "https://foo.zone",
		"(see https://foo.zone)":                         "https://foo.zone",
		"see https://foo.zone/x?, ok":                    "https://foo.zone/x",
		"see https://en.wikipedia.org/wiki/Go_(game)!":   "https://en.wikipedia.org/wiki/Go_(game)",
		`"https://foo.zone/quoted"`:                      "https://foo.zone/quoted",
		"ftp://files.foo.zone/pub/file.tar.gz; and more": "ftp://files.foo.zone/pub/file.tar.gz",
	}
	for content, wantURI := range table {
		_, facets := buildRichText(content)
		uri, ok := firstLinkURI(facets)
		if !ok || uri != wantURI {
			t.Errorf("%q: expected link %q, got %q (ok=%v)", content, wantURI, uri, ok)
		}
	}
}

func TestBuildRichTextNotATag(t *testing.T) {
	for _, content := range []string{
		"https://foo.zone/page#section", // URL fragment
		"issue#42 and foo#bar",          // no whitespace before #
		"we are #1",                     // all digits
		"#" + strings.Repeat("a", maxTagLen+1),
		"just a # sign",
	} {
		_, facets := buildRichText(content)
		for _, f := range facets {
			if f.Features[0].Type == tagFeatureType {
				t.Errorf("%q: unexpected tag facet %+v", content, f)
			}
		}
	}
	_, facets := buildRichText("(#inbrackets) #" + strings.Repeat("a", maxTagLen))
	if len(facets) != 2 {
		t.Errorf("expected bracketed and max-length tags to count, got %+v", facets)
	}
}

func TestBuildRichTextPlain(t *testing.T) {
	text, facets := buildRichText("Nothing special here.")
	if text != "Nothing special here." || facets != nil {
		t.Errorf("expected plain text unchanged without facets, got %q, %+v", text, facets)
	}
}

func TestDisplayLen(t *testing.T) {
	long := "https://foo.zone/" + strings.Repeat("x", 200)
	// "äöü " is 4 characters, the URL is shown with maxDisplayURLLen.
	if got, want := displayLen("äöü "+long), 4+maxDisplayURLLen; got != want {
		t.Errorf("expected display length %d, got %d", want, got)
	}
}
