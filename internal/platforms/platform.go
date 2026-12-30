package platforms

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"git.buetow.org/gos/internal/colour"
	"git.buetow.org/gos/internal/config"
	"git.buetow.org/gos/internal/entry"
	"git.buetow.org/gos/internal/platforms/bluesky"
	"git.buetow.org/gos/internal/platforms/linkedin"
	"git.buetow.org/gos/internal/platforms/mastodon"
	"git.buetow.org/gos/internal/platforms/noop"
	"git.buetow.org/gos/internal/platforms/snonux"
	"git.buetow.org/gos/internal/prompt"
)

type Platform string

var aliases = map[string]string{
	"bluesky":  "bluesky",
	"bsky":     "bluesky",
	"bs":       "bluesky",
	"linkedin": "linkedin",
	"li":       "linkedin",
	"mastodon": "mastodon",
	"ma":       "mastodon",
	"no":       "noop",
	"noop":     "noop",
	"snonux":   "snonux",
	"sno":      "snonux",
	"sn":       "snonux",
	"xcom":     "xcom",
	"x":        "xcom",
	"twitter":  "xcom",
	"tw":       "xcom",
}

func New(platformStr string) (Platform, error) {
	var p Platform
	name, ok := aliases[strings.ToLower(platformStr)]
	if !ok {
		return p, fmt.Errorf("no such platform: '%s'", platformStr)
	}
	return Platform(name), nil
}

func (p Platform) String() string {
	return string(p)
}

func (p Platform) Post(ctx context.Context, args config.Args, sizeLimit int, en entry.Entry) (err error) {
	colour.Infoln("Posting", en)
	switch p.String() {
	case "mastodon":
		err = mastodon.Post(ctx, args, sizeLimit, en)
	case "linkedin":
		err = linkedin.Post(ctx, args, sizeLimit, en)
	case "bluesky":
		err = bluesky.Post(ctx, args, sizeLimit, en)
	case "noop":
		err = noop.Post(ctx, args, sizeLimit, en)
	case "snonux":
		err = snonux.Post(ctx, args, sizeLimit, en)
	default:
		err = fmt.Errorf("Platform '%s' (not yet) implemented", p)
	}

	if errors.Is(err, prompt.ErrAborted) {
		remove, askErr := prompt.YesNo(fmt.Sprintf("Delete this post from the %s queue?", p))
		if askErr != nil {
			return askErr
		}
		if !remove {
			return err
		}
		if err := en.Remove(); err != nil {
			return err
		}
		return fmt.Errorf("%w %s", prompt.ErrDeleted, en.Path)
	}
	if err != nil {
		return err
	}
	if args.DryRun {
		// Nothing was posted, so keep the entry queued for the next real run.
		return nil
	}
	if err := en.MarkPosted(); err != nil {
		return err
	}

	colour.Successfln("Successfully posted message to %s", p)
	return nil
}

func ExpandAliases(shareTag string) (string, error) {
	parts := strings.Split(shareTag, ":")
	if parts[0] != "share" {
		return "", fmt.Errorf("expected share tag, but got '%s' in '%s'", parts[0], shareTag)
	}

	elems := []string{"share"}
	dedup := make(map[string]struct{}, len(aliases))

	for _, alias := range parts[1:] {
		platformStr, ok := aliases[strings.ToLower(alias)]
		if !ok {
			return "", fmt.Errorf("invalid platform alias '%s' in '%s'", alias, shareTag)
		}
		if _, ok := dedup[platformStr]; ok {
			// Duplicate, ignore
			continue
		}
		elems = append(elems, platformStr)
		dedup[platformStr] = struct{}{}
	}

	return strings.Join(elems, ":"), nil
}
