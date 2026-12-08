package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ansiReset   = "\033[0m"
	ansiBold    = "\033[1m"
	ansiDim     = "\033[2m"
	ansiRed     = "\033[31m"
	ansiGreen   = "\033[32m"
	ansiYellow  = "\033[33m"
	ansiBlue    = "\033[34m"
	ansiMagenta = "\033[35m"
	ansiCyan    = "\033[36m"

	frameMinWidth = 54
)

type Theme struct {
	Color bool
}

func NewTheme(out io.Writer) Theme {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return Theme{Color: false}
	}
	file, ok := out.(*os.File)
	if !ok {
		return Theme{Color: false}
	}
	info, err := file.Stat()
	if err != nil {
		return Theme{Color: false}
	}
	return Theme{Color: (info.Mode() & os.ModeCharDevice) != 0}
}

func (t Theme) paint(code, text string) string {
	if !t.Color {
		return text
	}
	return code + text + ansiReset
}

func (t Theme) Bold(text string) string    { return t.paint(ansiBold, text) }
func (t Theme) Dim(text string) string     { return t.paint(ansiDim, text) }
func (t Theme) Red(text string) string     { return t.paint(ansiRed, text) }
func (t Theme) Green(text string) string   { return t.paint(ansiGreen, text) }
func (t Theme) Yellow(text string) string  { return t.paint(ansiYellow, text) }
func (t Theme) Blue(text string) string    { return t.paint(ansiBlue, text) }
func (t Theme) Magenta(text string) string { return t.paint(ansiMagenta, text) }
func (t Theme) Cyan(text string) string    { return t.paint(ansiCyan, text) }

func VisibleWidth(s string) int {
	width := 0
	inEscape := false
	for i := 0; i < len(s); {
		if inEscape {
			if (s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= 'a' && s[i] <= 'z') {
				inEscape = false
			}
			i++
			continue
		}
		if s[i] == '\033' && i+1 < len(s) && s[i+1] == '[' {
			inEscape = true
			i += 2
			continue
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		width++
		i += size
	}
	return width
}

func RenderBox(title string, rows []string, border func(string) string, theme Theme) string {
	innerWidth := frameMinWidth
	if titleW := VisibleWidth(title) + 4; titleW > innerWidth {
		innerWidth = titleW
	}
	for _, row := range rows {
		if w := VisibleWidth(row) + 2; w > innerWidth {
			innerWidth = w
		}
	}

	var b strings.Builder
	topFill := max(1, innerWidth-VisibleWidth(title)-3)
	b.WriteString(border("╭─ ") + theme.Bold(title) + border(" "+strings.Repeat("─", topFill)+"╮") + "\n")
	for _, row := range rows {
		pad := max(0, innerWidth-VisibleWidth(row)-2)
		b.WriteString(border("│ ") + row + strings.Repeat(" ", pad) + border(" │") + "\n")
	}
	b.WriteString(border("╰" + strings.Repeat("─", innerWidth) + "╯"))
	return b.String()
}

func RenderOpenFrame(title string, body string, border func(string) string, theme Theme) string {
	barWidth := max(frameMinWidth, VisibleWidth(title)+6)
	topFill := max(2, barWidth-VisibleWidth(title)-3)

	var b strings.Builder
	b.WriteString(border("╭─ ") + theme.Bold(title) + border(" "+strings.Repeat("─", topFill)) + "\n")
	if body != "" {
		for _, line := range strings.Split(body, "\n") {
			b.WriteString(border("│ ") + line + "\n")
		}
	}
	b.WriteString(border("╰" + strings.Repeat("─", barWidth)))
	return b.String()
}

func RenderBanner(out io.Writer, theme Theme, model, workdir, sandboxBackend string, maxSteps int) {
	sandboxLabel := theme.Green(sandboxBackend)
	if sandboxBackend == "off" {
		sandboxLabel = theme.Yellow(sandboxBackend)
	}
	rows := []string{
		fmt.Sprintf("%s  %s", theme.Dim("model   "), theme.Bold(SanitizeInline(model))),
		fmt.Sprintf("%s  %s", theme.Dim("workdir "), SanitizeInline(workdir)),
		fmt.Sprintf("%s  %d  %s %s  %s %s", theme.Dim("steps   "), maxSteps, theme.Dim("·  sandbox:"), sandboxLabel, theme.Dim("·  mode:"), theme.Cyan("ask")),
		theme.Dim("commands: /help  /status  /mode  /model  /compact  /undo  /tree  /exit"),
	}
	fmt.Fprintln(out, RenderBox("lazzerex-harness", rows, theme.Cyan, theme))
}

func RenderPrompt(out io.Writer, theme Theme, model, workdir, mode string, turns, tokens int, exactTokens bool) {
	turnWord := "turns"
	if turns == 1 {
		turnWord = "turn"
	}
	tokDisplay := fmt.Sprintf("~%d tok", tokens)
	if exactTokens {
		tokDisplay = fmt.Sprintf("%d tok", tokens)
	}
	status := fmt.Sprintf("%s · %s · %d %s · %s", SanitizeInline(workdir), SanitizeInline(model), turns, turnWord, tokDisplay)
	prefix := ""
	if mode == "plan" {
		prefix = theme.Bold(theme.Cyan("[plan]")) + " "
	}
	fmt.Fprintf(out, "\n%s%s\n%s", prefix, theme.Dim(status), theme.Bold(theme.Cyan("❯ ")))
}

func FormatDurationShort(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

func SanitizeTerminal(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			fmt.Fprintf(&b, "\\x%02x", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func SanitizeInline(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			fmt.Fprintf(&b, "\\x%02x", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func SummarizeOutput(output string) string {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return "empty"
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) == 1 {
		safe := SanitizeInline(lines[0])
		if len(safe) > 64 {
			return safe[:61] + "..."
		}
		return safe
	}
	return fmt.Sprintf("%d lines", len(lines))
}
