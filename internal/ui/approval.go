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

type ApprovalDecision int

const (
	ApprovalDenied ApprovalDecision = iota
	ApprovalOnce
	ApprovalAlways
)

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

func AskCommandApproval(reader *bufio.Reader, out io.Writer, theme Theme, proposal string, allowAlways bool) (ApprovalDecision, error) {
	if proposal != "" {
		fmt.Fprintln(out, proposal)
	}
	if allowAlways {
		fmt.Fprint(out, theme.Bold(theme.Yellow("Allow? [y/N/a] (a=session): ")))
	} else {
		fmt.Fprint(out, theme.Bold(theme.Yellow("Allow? [y/N]: ")))
	}
	line, ok, err := ReadInputLine(reader)
	if err != nil {
		return ApprovalDenied, err
	}
	if !ok {
		return ApprovalDenied, nil
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return ApprovalOnce, nil
	case "a", "always":
		if allowAlways {
			return ApprovalAlways, nil
		}
		return ApprovalDenied, nil
	default:
		return ApprovalDenied, nil
	}
}
