package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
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

	frameMinWidth    = 54
	minComposerWidth = 40
	maxComposerWidth = 120
	defComposerWidth = 80
)

type PromptMeta struct {
	Model       string
	Workdir     string
	Mode        string
	Sandbox     string
	Turns       int
	Tokens      int
	ExactTokens bool
}

func TerminalWidth(out io.Writer) int {
	file, ok := out.(*os.File)
	if !ok {
		return defComposerWidth
	}
	ws, err := unix.IoctlGetWinsize(int(file.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 {
		return defComposerWidth
	}
	w := int(ws.Col)
	if w < minComposerWidth {
		return minComposerWidth
	}
	if w > maxComposerWidth {
		return maxComposerWidth
	}
	return w
}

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

func StripOSC(s string) string {
	if !strings.Contains(s, "\033]") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\033' && i+1 < len(s) && s[i+1] == ']' {
			i += 2
			for i < len(s) {
				if s[i] == '\x07' {
					i++
					break
				}
				if s[i] == '\033' && i+1 < len(s) && s[i+1] == '\\' {
					i += 2
					break
				}
				i++
			}
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func StripANSI(s string) string {
	s = StripOSC(s)
	var b strings.Builder
	b.Grow(len(s))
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
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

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
		r, size := utf8.DecodeRuneInString(s[i:])
		width += runeDisplayWidth(r)
		i += size
	}
	return width
}

func TruncateVisible(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if VisibleWidth(s) <= maxWidth {
		return s
	}
	var b strings.Builder
	width := 0
	inEscape := false
	hasANSI := false
	for i := 0; i < len(s); {
		if inEscape {
			b.WriteByte(s[i])
			if (s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= 'a' && s[i] <= 'z') {
				inEscape = false
			}
			i++
			continue
		}
		if s[i] == '\033' && i+1 < len(s) && s[i+1] == '[' {
			inEscape = true
			hasANSI = true
			b.WriteString("\033[")
			i += 2
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := runeDisplayWidth(r)
		if width+rw > maxWidth {
			break
		}
		b.WriteString(s[i : i+size])
		width += rw
		i += size
	}
	if hasANSI {
		b.WriteString(ansiReset)
	}
	return b.String()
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
		theme.Dim("commands: /help  /model  /mode  /sessions  /undo  /compact  /exit"),
	}
	fmt.Fprintln(out, RenderBox("lazzerex-harness", rows, theme.Cyan, theme))
}

func FormatStatusBar(theme Theme, meta PromptMeta, width int) string {
	return FormatStatusBarWithHint(theme, meta, width, "Enter send · Ctrl+J newline · /help")
}

func FormatStatusBarWithHint(theme Theme, meta PromptMeta, width int, hint string) string {
	turnWord := "turns"
	if meta.Turns == 1 {
		turnWord = "turn"
	}
	tokDisplay := fmt.Sprintf("~%d tok", meta.Tokens)
	if meta.ExactTokens {
		tokDisplay = fmt.Sprintf("%d tok", meta.Tokens)
	}
	modeBadge := theme.Dim("ask")
	if meta.Mode == "plan" {
		modeBadge = theme.Bold(theme.Cyan("[plan]"))
	}
	sep := theme.Dim(" · ")
	left := modeBadge + sep +
		theme.Bold(SanitizeInline(meta.Model)) + sep +
		theme.Dim(fmt.Sprintf("%s · %d %s · %s", SanitizeInline(meta.Workdir), meta.Turns, turnWord, tokDisplay))

	sandboxName := SanitizeInline(meta.Sandbox)
	if sandboxName == "" {
		sandboxName = "off"
	}
	sandboxStyled := theme.Dim(sandboxName)
	if sandboxName == "off" {
		sandboxStyled = theme.Yellow("sandbox: off")
	}
	rightFull := sandboxStyled
	if hint != "" {
		rightFull = sandboxStyled + sep + theme.Dim(hint)
	}
	rightShort := sandboxStyled + sep + theme.Dim("/help")

	if width > 0 {
		if gap := width - VisibleWidth(left) - VisibleWidth(rightFull); gap >= 2 {
			return left + strings.Repeat(" ", gap) + rightFull
		}
		if gap := width - VisibleWidth(left) - VisibleWidth(rightShort); gap >= 2 {
			return left + strings.Repeat(" ", gap) + rightShort
		}
		return TruncateVisible(left, width)
	}
	return left
}

func RenderPrompt(out io.Writer, theme Theme, meta PromptMeta) {
	turnWord := "turns"
	if meta.Turns == 1 {
		turnWord = "turn"
	}
	tokDisplay := fmt.Sprintf("~%d tok", meta.Tokens)
	if meta.ExactTokens {
		tokDisplay = fmt.Sprintf("%d tok", meta.Tokens)
	}
	status := fmt.Sprintf("%s · %s · %d %s · %s", SanitizeInline(meta.Workdir), SanitizeInline(meta.Model), meta.Turns, turnWord, tokDisplay)
	prefix := ""
	if meta.Mode == "plan" {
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

func FormatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	mins := int(d.Minutes())
	secs := int(d.Seconds()) % 60
	return fmt.Sprintf("%dm %02ds", mins, secs)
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
