package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

type pickerAction int

const (
	pickerContinue pickerAction = iota
	pickerConfirm
	pickerCancel
)

func FormatModelPicker(models []string, selected int, current string, theme Theme) string {
	lines := make([]string, 0, len(models))
	for i, model := range models {
		tag := ""
		if model == current {
			tag = " " + theme.Dim("(current)")
		}
		if i == selected {
			lines = append(lines, fmt.Sprintf("%s %d. %s%s", theme.Cyan("▸"), i+1, theme.Bold(theme.Cyan(model)), tag))
		} else {
			lines = append(lines, fmt.Sprintf("  %d. %s%s", i+1, model, tag))
		}
	}
	frame := RenderOpenFrame("Models", strings.Join(lines, "\n"), theme.Cyan, theme)
	return frame + "\n  " + theme.Dim("↑/↓ move · 1-9 jump · Enter select · Esc/q cancel")
}

func stepModelPicker(key byte, selected, count int) (int, pickerAction) {
	if count <= 0 {
		return 0, pickerCancel
	}
	switch key {
	case '\r', '\n':
		return selected, pickerConfirm
	case 'q', 'Q', 3, 4:
		return selected, pickerCancel
	case 'k', 'K':
		return (selected - 1 + count) % count, pickerContinue
	case 'j', 'J':
		return (selected + 1) % count, pickerContinue
	default:
		if key >= '1' && key <= '9' {
			idx := int(key - '1')
			if idx < count {
				return idx, pickerConfirm
			}
		}
		return selected, pickerContinue
	}
}

func stepModelPickerArrow(code byte, selected, count int) int {
	if count <= 0 {
		return 0
	}
	switch code {
	case 'A':
		return (selected - 1 + count) % count
	case 'B':
		return (selected + 1) % count
	default:
		return selected
	}
}

func SelectModelInteractive(in io.Reader, out io.Writer, theme Theme, models []string, current string) (string, bool, error) {
	if len(models) == 0 {
		return current, false, nil
	}
	inFile, inTTY := isTerminalFile(in)
	_, outTTY := isTerminalFile(out)
	if !inTTY || !outTTY || os.Getenv("TERM") == "dumb" {
		return current, false, nil
	}

	fd := int(inFile.Fd())
	orig, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return current, false, err
	}
	raw := *orig
	raw.Lflag &^= unix.ECHO | unix.ICANON | unix.IEXTEN | unix.ISIG
	raw.Iflag &^= unix.IXON | unix.ICRNL
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &raw); err != nil {
		return current, false, err
	}

	fmt.Fprint(out, "\033[?25l")
	defer func() {
		fmt.Fprint(out, "\033[?25h")
		_ = unix.IoctlSetTermios(fd, unix.TCSETS, orig)
	}()

	selected := 0
	for i, m := range models {
		if m == current {
			selected = i
			break
		}
	}

	rendered := FormatModelPicker(models, selected, current, theme)
	newlines := strings.Count(rendered, "\n")
	fmt.Fprint(out, rendered)

	redraw := func() {
		fmt.Fprintf(out, "\033[%dA\r\033[J", newlines)
		rendered = FormatModelPicker(models, selected, current, theme)
		newlines = strings.Count(rendered, "\n")
		fmt.Fprint(out, rendered)
	}
	clearMenu := func() {
		fmt.Fprintf(out, "\033[%dA\r\033[J", newlines)
	}

	var buf [1]byte
	for {
		if _, err := inFile.Read(buf[:]); err != nil {
			clearMenu()
			if err == io.EOF {
				return current, false, nil
			}
			return current, false, err
		}

		if buf[0] == 27 {
			next, action := readPickerEscape(inFile, fd, selected, len(models))
			if action == pickerCancel {
				clearMenu()
				return current, false, nil
			}
			if next != selected {
				selected = next
				redraw()
			}
			continue
		}

		next, action := stepModelPicker(buf[0], selected, len(models))
		switch action {
		case pickerConfirm:
			clearMenu()
			chosen := models[next]
			return chosen, chosen != current, nil
		case pickerCancel:
			clearMenu()
			return current, false, nil
		default:
			if next != selected {
				selected = next
				redraw()
			}
		}
	}
}

func readPickerEscape(inFile *os.File, fd, selected, count int) (int, pickerAction) {
	if !hasPendingByte(fd, 50) {
		return selected, pickerCancel
	}
	var seq [2]byte
	if _, err := inFile.Read(seq[:1]); err != nil {
		return selected, pickerCancel
	}
	if seq[0] != '[' || !hasPendingByte(fd, 50) {
		return selected, pickerContinue
	}
	if _, err := inFile.Read(seq[1:2]); err != nil {
		return selected, pickerContinue
	}
	return stepModelPickerArrow(seq[1], selected, count), pickerContinue
}

func hasPendingByte(fd, timeoutMs int) bool {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, timeoutMs)
	return err == nil && n > 0 && (fds[0].Revents&unix.POLLIN) != 0
}
