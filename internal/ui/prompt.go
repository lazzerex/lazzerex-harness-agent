package ui

import (
	"bufio"
	"io"
	"os"
	"strings"
	"unicode"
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

func IsTerminalOutput(out io.Writer) bool {
	_, ok := isTerminalFile(out)
	return ok
}

func IsInteractiveTerminal(in io.Reader, out io.Writer) bool {
	_, inTTY := isTerminalFile(in)
	_, outTTY := isTerminalFile(out)
	return inTTY && outTTY && os.Getenv("TERM") != "dumb"
}

func ReadPromptLine(in io.Reader, reader *bufio.Reader, out io.Writer, theme Theme, meta PromptMeta, promptHistory []string) (string, bool, error) {
	inFile, inTTY := isTerminalFile(in)
	_, outTTY := isTerminalFile(out)
	if !inTTY || !outTTY || reader.Buffered() > 0 || os.Getenv("TERM") == "dumb" {
		return ReadInputLine(reader)
	}
	return readComposerLine(inFile, out, theme, meta, promptHistory)
}
