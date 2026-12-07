package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

func ReadInputLine(reader *bufio.Reader) (string, bool, error) {
	line, err := reader.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) {
			if len(line) == 0 {
				return "", false, nil
			}
			return strings.TrimRight(line, "\r\n"), true, nil
		}
		return "", false, err
	}
	return strings.TrimRight(line, "\r\n"), true, nil
}

func AskApproval(reader *bufio.Reader, out io.Writer, theme Theme, proposal string) (bool, error) {
	if proposal != "" {
		fmt.Fprintln(out, proposal)
	}
	fmt.Fprint(out, theme.Bold(theme.Yellow("Allow? [y/N]: ")))
	line, ok, err := ReadInputLine(reader)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}
