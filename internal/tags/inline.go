package tags

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"git.buetow.org/gos/internal/oi"
	"git.buetow.org/gos/internal/platforms"
)

var inlineTagRE = regexp.MustCompile(`[.,:]`)

// ErrBlank is returned for a draft that has no text besides inline tags.
var ErrBlank = errors.New("blank draft")

// InlineExtract moves the inline tags from the content of filePath into its file
// name and returns the new path. With dryRun it leaves the file alone, and the
// returned path is only where a real run would move it to. It also leaves a blank
// draft alone, as its author may still be writing it, and returns ErrBlank.
func InlineExtract(filePath string, dryRun bool) (string, error) {
	content, err := oi.SlurpAndTrim(filePath)
	if err != nil {
		return "", err
	}

	newFilePath, newContent, err := inlineExtractTagsToFilePath(filePath, content)
	if err != nil {
		return "", err
	}
	if newContent == "" {
		return "", ErrBlank
	}
	if newFilePath == filePath || dryRun {
		return newFilePath, nil
	}

	fmt.Print("\n")
	if err := oi.WriteFile(newFilePath, newContent); err != nil {
		return "", err
	}
	return newFilePath, os.Remove(filePath)
}

func inlineExtractTagsToFilePath(filePath, content string) (string, string, error) {
	tags, newContent, err := inlineExtractTagsFromContent(content)
	if err != nil {
		return filePath, content, err
	}
	if len(tags) == 0 {
		return filePath, content, nil
	}

	parts := strings.Split(strings.TrimSuffix(filePath, filepath.Ext(filePath)), ".")
	parts = append(parts, tags...)
	parts = append(parts, "extracted")
	parts = append(parts, "txt")

	newFilePath := strings.Join(parts, ".")
	return newFilePath, newContent, nil
}

func inlineExtractTagsFromContent(content string) ([]string, string, error) {
	isShare := func(tag string) bool {
		return strings.HasPrefix(tag, "share:")
	}
	parts := strings.Fields(content)
	// First word must contain certain symbols to clarify as (inline) tags. A
	// blank draft has no first word, so it has no tags either.
	if len(parts) == 0 || !inlineTagRE.MatchString(parts[0]) {
		return []string{}, content, nil
	}

	var tags []string
	// String separator either a dot or a comma. Each element will be a tag.
	for _, elem := range strings.Split(parts[0], ".") {
		tags = append(tags, strings.Split(elem, ",")...)
	}
	if len(tags) > 0 {
		for i := range len(tags) {
			if isShare(tags[i]) {
				var err error
				if tags[i], err = platforms.ExpandAliases(tags[i]); err != nil {
					return []string{}, content, err
				}
			}
		}
		content = strings.TrimPrefix(content, parts[0])
		return tags, strings.TrimSpace(content), nil
	}

	return []string{}, content, nil
}
