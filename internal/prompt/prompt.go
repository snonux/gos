package prompt

import (
	"fmt"
	"os"
	"strings"

	"git.buetow.org/gos/internal/colour"
	"git.buetow.org/gos/internal/table"
)

// readLine consumes just one answer, leaving later input for the next prompt
// or the editor, both of which also read from stdin.
func readLine() (string, error) {
	var line strings.Builder
	var b [1]byte
	for {
		if _, err := os.Stdin.Read(b[:]); err != nil {
			return "", err
		}
		if b[0] == '\n' {
			return line.String(), nil
		}
		line.WriteByte(b[0])
	}
}

func Acknowledge(messages ...string) error {
	if len(messages) > 1 {
		for _, content := range messages[1:] {
			table.New().
				WithBaseColor(colour.AttentionCol).
				WithHeaderColor(colour.AckCol).
				Header(messages[0]).
				TextBox(content).
				MustRender()
		}
	}
	fmt.Printf("  ")
	colour.Ackf("(press enter to acknowlege)")
	_, err := readLine()
	return err
}
