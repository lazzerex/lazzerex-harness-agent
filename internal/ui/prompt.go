package ui

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const maxVisibleSuggestions = 6

type SlashCommand struct {
	Name string
	Args string
	Desc string
}

var SlashCommands = []SlashCommand{
	{Name: "/help", Desc: "Show commands and tools"},
	{Name: "/status", Desc: "Show session stats, model, workdir, and context tokens"},
	{Name: "/mode", Args: " [ask|plan]", Desc: "Show or switch permission mode (ask or plan)"},
	{Name: "/model", Args: " [#|name|next]", Desc: "Choose, switch, or rotate Gemini model"},
	{Name: "/compact", Desc: "Summarize conversation history to free context"},
	{Name: "/sessions", Desc: "List recorded session traces"},
	{Name: "/resume", Args: " <id>", Desc: "Resume a recorded session by ID"},
	{Name: "/undo", Desc: "Revert the last approved file write or edit"},
	{Name: "/tree", Desc: "Show working directory tree"},
	{Name: "/clear", Desc: "Clear conversation history"},
	{Name: "/reset", Desc: "Clear conversation history"},
	{Name: "/exit", Desc: "Exit"},
	{Name: "/quit", Desc: "Exit"},
}

func MatchSlashCommands(input string) []SlashCommand {
	if !strings.HasPrefix(input, "/") || strings.Contains(input, " ") {
		return nil
	}
	prefix := strings.ToLower(input)
	var matches []SlashCommand
	for _, cmd := range SlashCommands {
		if strings.HasPrefix(cmd.Name, prefix) {
			matches = append(matches, cmd)
		}
	}
	return matches
}

func isExactSlashCommand(input string) bool {
	lower := strings.ToLower(input)
	for _, cmd := range SlashCommands {
		if cmd.Name == lower {
			return true
		}
	}
	return false
}

func GhostSuffix(input string, selected SlashCommand) string {
	lower := strings.ToLower(input)
	if !strings.HasPrefix(selected.Name, lower) || len(selected.Name) <= len(lower) {
		return ""
	}
	return selected.Name[len(lower):]
}

func SuggestClosestCommand(input string) string {
	lower := strings.ToLower(input)
	if matches := MatchSlashCommands(lower); len(matches) > 0 {
		return matches[0].Name
	}
	bestName := ""
	bestDist := 3
	for _, cmd := range SlashCommands {
		d := editDistance(lower, cmd.Name)
		if d < bestDist {
			bestDist = d
			bestName = cmd.Name
		}
	}
	return bestName
}

func editDistance(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, min(curr[j-1]+1, prev[j-1]+cost))
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}

func runeDisplayWidth(r rune) int {
	if r < 0x20 || r == 0x7f || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
		return 0
	}
	if isWideRune(r) {
		return 2
	}
	return 1
}

func isWideRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115f) ||
		(r >= 0x2e80 && r <= 0xa4cf) ||
		(r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe10 && r <= 0xfe6f) ||
		(r >= 0xff00 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1faff) ||
		(r >= 0x20000 && r <= 0x2fffd)
}

func runesDisplayWidth(rs []rune) int {
	total := 0
	for _, r := range rs {
		total += runeDisplayWidth(r)
	}
	return total
}

func isTerminalFile(w any) (*os.File, bool) {
	file, ok := w.(*os.File)
	if !ok {
		return nil, false
	}
	info, err := file.Stat()
	if err != nil {
		return nil, false
	}
	return file, (info.Mode() & os.ModeCharDevice) != 0
}

func IsInteractiveTerminal(in io.Reader, out io.Writer) bool {
	_, inTTY := isTerminalFile(in)
	_, outTTY := isTerminalFile(out)
	return inTTY && outTTY && os.Getenv("TERM") != "dumb"
}

func ReadPromptLine(in io.Reader, reader *bufio.Reader, out io.Writer, theme Theme, promptHistory []string) (string, bool, error) {
	inFile, inTTY := isTerminalFile(in)
	_, outTTY := isTerminalFile(out)
	if !inTTY || !outTTY || reader.Buffered() > 0 || os.Getenv("TERM") == "dumb" {
		return ReadInputLine(reader)
	}
	return readInteractiveLine(inFile, out, theme, promptHistory)
}

type promptEditor struct {
	inFile        *os.File
	out           io.Writer
	theme         Theme
	promptHistory []string
	buf           []rune
	cursor        int
	selectedIdx   int
	histIdx       int
	savedDraft    string
}

func readInteractiveLine(inFile *os.File, out io.Writer, theme Theme, promptHistory []string) (string, bool, error) {
	fd := int(inFile.Fd())
	orig, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return ReadInputLine(bufio.NewReader(inFile))
	}

	raw := *orig
	raw.Lflag &^= unix.ECHO | unix.ICANON | unix.IEXTEN | unix.ISIG
	raw.Iflag &^= unix.IXON | unix.ICRNL
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &raw); err != nil {
		return ReadInputLine(bufio.NewReader(inFile))
	}
	defer func() {
		_ = unix.IoctlSetTermios(fd, unix.TCSETS, orig)
	}()

	ed := &promptEditor{
		inFile:        inFile,
		out:           out,
		theme:         theme,
		promptHistory: promptHistory,
		histIdx:       len(promptHistory),
	}
	return ed.run()
}

func (e *promptEditor) readByte() (byte, error) {
	var b [1]byte
	_, err := e.inFile.Read(b[:])
	return b[0], err
}

func (e *promptEditor) redraw(showMenu bool) {
	text := string(e.buf)
	var matches []SlashCommand
	if showMenu {
		matches = MatchSlashCommands(text)
		if len(matches) == 0 {
			e.selectedIdx = 0
		} else if e.selectedIdx >= len(matches) {
			e.selectedIdx = len(matches) - 1
		}
	}

	ghost := ""
	if showMenu && e.cursor == len(e.buf) && len(matches) > 0 {
		ghost = GhostSuffix(text, matches[e.selectedIdx])
	}

	promptPrefix := e.theme.Bold(e.theme.Cyan("❯ "))
	fmt.Fprintf(e.out, "\r\033[K%s%s%s\033[J", promptPrefix, text, e.theme.Dim(ghost))

	drawnRows := e.renderMenu(showMenu, matches)
	if drawnRows > 0 {
		fmt.Fprintf(e.out, "\033[%dA", drawnRows)
	}
	col := 2 + runesDisplayWidth(e.buf[:e.cursor])
	fmt.Fprintf(e.out, "\r\033[%dC", col)
}

func (e *promptEditor) renderMenu(showMenu bool, matches []SlashCommand) int {
	if !showMenu || len(matches) == 0 {
		return 0
	}
	visible := matches
	start := 0
	if len(visible) > maxVisibleSuggestions {
		if e.selectedIdx >= maxVisibleSuggestions {
			start = e.selectedIdx - maxVisibleSuggestions + 1
		}
		visible = matches[start : start+maxVisibleSuggestions]
	}

	drawnRows := 0
	for i, cmd := range visible {
		actualIdx := start + i
		label := fmt.Sprintf("%-16s", cmd.Name+cmd.Args)
		if actualIdx == e.selectedIdx {
			fmt.Fprintf(e.out, "\n%s %s %s", e.theme.Cyan("▸"), e.theme.Bold(e.theme.Cyan(label)), cmd.Desc)
		} else {
			fmt.Fprintf(e.out, "\n  %s %s", e.theme.Dim(label), e.theme.Dim(cmd.Desc))
		}
		drawnRows++
	}
	if len(matches) > maxVisibleSuggestions {
		fmt.Fprintf(e.out, "\n  %s", e.theme.Dim(fmt.Sprintf("... (%d matches, Tab to complete, ↑/↓ to select)", len(matches))))
		drawnRows++
	}
	return drawnRows
}

func (e *promptEditor) acceptSuggestion(addSpaceForArgs bool) bool {
	matches := MatchSlashCommands(string(e.buf))
	if len(matches) == 0 {
		return false
	}
	if e.selectedIdx >= len(matches) {
		e.selectedIdx = 0
	}
	chosen := matches[e.selectedIdx]
	replacement := chosen.Name
	if addSpaceForArgs && chosen.Args != "" {
		replacement += " "
	}
	e.buf = []rune(replacement)
	e.cursor = len(e.buf)
	e.selectedIdx = 0
	return true
}

func (e *promptEditor) handleEscape() {
	b1, err1 := e.readByte()
	if err1 != nil || b1 != '[' {
		return
	}
	b2, err2 := e.readByte()
	if err2 != nil {
		return
	}
	matches := MatchSlashCommands(string(e.buf))
	switch b2 {
	case 'A':
		if len(matches) > 0 {
			e.selectedIdx = (e.selectedIdx - 1 + len(matches)) % len(matches)
		} else if e.histIdx > 0 {
			if e.histIdx == len(e.promptHistory) {
				e.savedDraft = string(e.buf)
			}
			e.histIdx--
			e.buf = []rune(e.promptHistory[e.histIdx])
			e.cursor = len(e.buf)
		}
		e.redraw(true)
	case 'B':
		if len(matches) > 0 {
			e.selectedIdx = (e.selectedIdx + 1) % len(matches)
		} else if e.histIdx < len(e.promptHistory) {
			e.histIdx++
			if e.histIdx == len(e.promptHistory) {
				e.buf = []rune(e.savedDraft)
			} else {
				e.buf = []rune(e.promptHistory[e.histIdx])
			}
			e.cursor = len(e.buf)
		}
		e.redraw(true)
	case 'C':
		if e.cursor < len(e.buf) {
			e.cursor++
		} else if len(matches) > 0 {
			e.acceptSuggestion(true)
		}
		e.redraw(true)
	case 'D':
		if e.cursor > 0 {
			e.cursor--
		}
		e.redraw(true)
	}
}

func (e *promptEditor) deletePreviousWord() {
	end := e.cursor
	for e.cursor > 0 && e.buf[e.cursor-1] == ' ' {
		e.cursor--
	}
	for e.cursor > 0 && e.buf[e.cursor-1] != ' ' {
		e.cursor--
	}
	e.buf = append(e.buf[:e.cursor], e.buf[end:]...)
	e.selectedIdx = 0
}

func (e *promptEditor) insertByte(first byte) {
	if first < 32 {
		return
	}
	rawBytes := []byte{first}
	for !utf8.FullRune(rawBytes) && len(rawBytes) < utf8.UTFMax {
		nextB, err := e.readByte()
		if err != nil {
			break
		}
		rawBytes = append(rawBytes, nextB)
	}
	r, _ := utf8.DecodeRune(rawBytes)
	if r == utf8.RuneError && len(rawBytes) == 1 {
		return
	}
	e.buf = append(e.buf[:e.cursor], append([]rune{r}, e.buf[e.cursor:]...)...)
	e.cursor++
	e.selectedIdx = 0
	e.redraw(true)
}

func (e *promptEditor) run() (string, bool, error) {
	e.redraw(true)

	for {
		b, err := e.readByte()
		if err != nil {
			if err == io.EOF {
				fmt.Fprint(e.out, "\033[J\n")
				return "", false, nil
			}
			return "", false, err
		}

		switch b {
		case '\r', '\n':
			text := string(e.buf)
			if strings.HasPrefix(text, "/") && !isExactSlashCommand(text) && !strings.Contains(text, " ") {
				if matches := MatchSlashCommands(text); len(matches) > 0 {
					e.acceptSuggestion(false)
					text = string(e.buf)
				}
			}
			e.redraw(false)
			fmt.Fprint(e.out, "\n")
			return text, true, nil
		case 3:
			if len(e.buf) > 0 {
				e.buf = nil
				e.cursor = 0
				e.selectedIdx = 0
				e.redraw(true)
				continue
			}
			e.redraw(false)
			fmt.Fprint(e.out, "\n")
			return "", false, nil
		case 4:
			if len(e.buf) == 0 {
				e.redraw(false)
				fmt.Fprint(e.out, "\n")
				return "", false, nil
			}
		case '\t':
			if e.acceptSuggestion(true) {
				e.redraw(true)
			}
		case 127, 8:
			if e.cursor > 0 {
				e.buf = append(e.buf[:e.cursor-1], e.buf[e.cursor:]...)
				e.cursor--
				e.selectedIdx = 0
				e.redraw(true)
			}
		case 1:
			e.cursor = 0
			e.redraw(true)
		case 5:
			e.cursor = len(e.buf)
			e.redraw(true)
		case 21:
			e.buf = e.buf[e.cursor:]
			e.cursor = 0
			e.selectedIdx = 0
			e.redraw(true)
		case 23:
			e.deletePreviousWord()
			e.redraw(true)
		case 27:
			e.handleEscape()
		default:
			e.insertByte(b)
		}
	}
}
