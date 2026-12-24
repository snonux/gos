package internal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/gos/internal/colour"
	"git.buetow.org/gos/internal/config"
	"git.buetow.org/gos/internal/platforms"
	"git.buetow.org/gos/internal/prompt"
	"git.buetow.org/gos/internal/queue"
	"git.buetow.org/gos/internal/schedule"
	"git.buetow.org/gos/internal/summary"
)

func run(ctx context.Context, args config.Args) error {
	if len(args.GeminiSummaryFor) > 0 {
		return summary.Run(ctx, args)
	}
	now := time.Now().Unix()
	printLogo()

	// A pause skips the whole run, including compose and queue operations.
	if paused, err := checkPauseStatus(args); err != nil || paused {
		return err
	}

	// Handle compose mode
	if args.ComposeMode {
		if err := handleComposeMode(args); err != nil {
			return err
		}
	}

	// Run queue operations
	if err := runQueueOperations(args); err != nil {
		return err
	}

	// Queueing above always happens; posting only once the interval passed.
	// LastRunEpoch is left untouched so the interval keeps counting from the
	// last run that actually posted.
	if !runIntervalReached(args, now) {
		return nil
	}

	// Post to platforms
	if err := postToPlatforms(ctx, args); err != nil {
		return err
	}

	// Only real runs start a new interval. A dry run is just a simulation, so
	// it must not make the next real run hold back its posts.
	if args.DryRun {
		return nil
	}
	return saveLastRun(args, now)
}

// saveLastRun records the time of this run in the config file. It re-reads
// the file first instead of writing args.Config: args.Config is the copy
// loaded at startup, and platforms may have written newer state to disk in
// the meantime (e.g. a fresh LinkedIn OAuth2 token). Writing the startup copy
// would put the old, expired token back and force a new browser login on
// every run.
func saveLastRun(args config.Args, now int64) error {
	conf, err := config.New(args.ConfigPath, false)
	if err != nil {
		return err
	}
	conf.LastRunEpoch = now
	return conf.WriteToDisk(args.ConfigPath)
}

func runPlatform(ctx context.Context, args config.Args, platform platforms.Platform, sizeLimit int) error {
	en, err := schedule.Run(args, platform)
	switch {
	case errors.Is(err, schedule.ErrNothingToSchedule):
		colour.Infoln("Nothing to be scheduled for", platform)
		return nil
	case errors.Is(err, schedule.ErrNothingQueued):
		colour.Infoln("Nothing queued for", platform)
		return nil
	case err != nil:
		return err
	}

	err = platform.Post(ctx, args, sizeLimit, en)
	if errors.Is(err, prompt.ErrRamdomOther) || errors.Is(err, prompt.ErrDeleted) {
		return runPlatform(ctx, args, platform, sizeLimit)
	}
	return err
}

// checkPauseStatus reports whether posting is paused by the config's
// PauseStart/PauseEnd period, so that run can stop early.
func checkPauseStatus(args config.Args) (bool, error) {
	paused, err := args.Config.IsPaused()
	if err != nil {
		return false, fmt.Errorf("error checking pause status: %w", err)
	}
	if paused {
		colour.Infoln("Posting is paused until", args.Config.PauseEnd, "- skipping all posts")
	}
	return paused, nil
}

func handleComposeMode(args config.Args) error {
	entryPath := fmt.Sprintf("%s/%d.ask.txt", args.GosDir, time.Now().Unix())
	if err := prompt.EditFile(entryPath); err != nil {
		return err
	}
	return nil
}

func runQueueOperations(args config.Args) error {
	if err := queue.Run(args); err != nil {
		if !softError(err) {
			return err
		}
		colour.Infoln(err)
	}
	return nil
}

// runIntervalReached reports whether at least args.RunInterval has passed
// since the last run that posted, so that run may post now.
func runIntervalReached(args config.Args, now int64) bool {
	sinceLastRun := time.Duration(now-args.Config.LastRunEpoch) * time.Second
	if sinceLastRun < args.RunInterval {
		colour.Infoln("Run interval of", args.RunInterval, "with", sinceLastRun, "not yet reached. Not posting anything!")
		return false
	}
	return true
}

func postToPlatforms(ctx context.Context, args config.Args) error {
	for platformStr, sizeLimit := range args.Platforms {
		platform, err := platforms.New(platformStr)
		if err != nil {
			return err
		}
		if err := runPlatform(ctx, args, platform, sizeLimit); err != nil {
			if softError(err) {
				colour.Infoln(err)
				continue
			}
			return err
		}
	}
	return nil
}

func softError(err error) bool {
	return errors.Is(err, prompt.ErrAborted)
}
