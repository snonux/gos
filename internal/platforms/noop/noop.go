package noop

import (
	"context"

	"git.buetow.org/gos/internal/colour"
	"git.buetow.org/gos/internal/config"
	"git.buetow.org/gos/internal/entry"
	"git.buetow.org/gos/internal/prompt"
)

// Psudo platform, not posting really anything.
func Post(ctx context.Context, args config.Args, sizeLimit int, en entry.Entry) error {
	content, _, err := en.ContentWithLimit(sizeLimit, args.DryRun)
	if err != nil {
		return err
	}
	if args.DryRun {
		colour.Infoln("Not posting", en, "to Noop as dry-run enabled")
		return nil
	}
	if _, err = prompt.FileAction("Do you want to post this message to Noop?",
		content, en.Path, prompt.RandomOption); err != nil {
		return err
	}
	return nil
}
