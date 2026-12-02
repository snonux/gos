package prompt

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/snonux/gos/internal/colour"
	"github.com/snonux/gos/internal/oi"
	"github.com/snonux/gos/internal/table"
)

var (
	ErrAborted     = errors.New("aborted")
	ErrDeleted     = errors.New("deleted")
	ErrRamdomOther = errors.New("randomOther")
	RandomOption   = true
)

func FileAction(question, content, filePath string, includeRandomOption ...bool) (string, error) {
	table.New().
		WithBaseColor(colour.AttentionCol).
		WithHeaderColor(colour.AckCol).
		Header(question).
		TextBox(content).
		MustRender()
	reader := bufio.NewReader(os.Stdin)

	includeRandom := len(includeRandomOption) > 0 && includeRandomOption[0] == RandomOption
	var randomOption string
	if includeRandom {
		randomOption = "/r=random other"
	}

	for {
		fmt.Print("  ")
		colour.Ackf("(y=yes/n=no/e=edit/d=delete%s):", randomOption)
		input, err := reader.ReadString('\n')
		if err != nil {
			return "", fmt.Errorf("error reading input: %w", err)
		}

		switch strings.ToLower(strings.TrimSpace(input)) {
		case "y", "yes":
			return content, nil
		case "n", "no":
			return content, fmt.Errorf("%w %s", ErrAborted, filePath)
		case "e", "edit":
			if err := EditFile(filePath); err != nil {
				return content, err
			}
			if content, err = oi.SlurpAndTrim(filePath); err != nil {
				return content, err
			}
			return FileAction(question, content, filePath, includeRandomOption...)
		case "d", "delete":
			if err := os.Remove(filePath); err != nil {
				return content, err
			}
			return content, fmt.Errorf("%w %s", ErrDeleted, filePath)
		case "r", "random", "random other":
			if includeRandom {
				return content, fmt.Errorf("%w %s", ErrRamdomOther, filePath)
			}
			fallthrough
		default:
			var r string
			if includeRandom {
				r = "r"
			}
			fmt.Printf("Please respond with one of [yned%s].\n", r)
		}
	}
}

// EditFile opens filePath in $EDITOR. Editors pick syntax and features from
// the file suffix, so a file that does not end in .txt (e.g. a queued entry
// named foo.txt.STAMP.queued) is edited through a temporary .txt copy, which
// is written back to filePath only if the editor exits successfully.
func EditFile(filePath string) error {
	editor, ok := os.LookupEnv("EDITOR")
	if !ok {
		return errors.New("EDITOR environment variable is not set")
	}
	if strings.HasSuffix(filePath, ".txt") {
		return runEditor(editor, filePath)
	}
	return editViaTxtCopy(editor, filePath)
}

// editViaTxtCopy copies filePath to a temporary *.txt file, edits that and
// copies the result back. The temporary file lives in the system temp dir,
// not next to filePath, so gos never picks it up as a new inbox entry.
func editViaTxtCopy(editor, filePath string) error {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "gos-"+filepath.Base(filePath)+"-*.txt")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := runEditor(editor, tmpPath); err != nil {
		return err
	}
	edited, err := os.ReadFile(tmpPath)
	if err != nil {
		return err
	}
	// WriteFile keeps the existing file's permissions.
	return os.WriteFile(filePath, edited, 0o600)
}

// runEditor runs editor on filePath attached to the terminal and returns its
// exit error, if any.
func runEditor(editor, filePath string) error {
	cmd := exec.Command(editor, filePath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	return cmd.Run()
}
