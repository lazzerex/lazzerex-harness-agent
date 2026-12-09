package ui

import (
	"fmt"
	"strings"
	"time"
)

type NoticeLevel int

const (
	NoticeDim NoticeLevel = iota
	NoticeWarn
	NoticeInfo
)

type ToolStatus int

const (
	ToolAuto ToolStatus = iota
	ToolApproved
	ToolSessionAllow
	ToolDenied
	ToolBlocked
	ToolError
)

type ToolBlock struct {
	Tool    string
	Target  string
	Status  ToolStatus
	Summary string
	Elapsed time.Duration
	ErrText string
}

func FormatUserTurn(theme Theme, text string, width int) string {
	clean := strings.TrimSpace(SanitizeTerminal(strings.ReplaceAll(text, "\r\n", "\n")))
	if clean == "" {
		return ""
	}
	wrapWidth := max(20, ClampComposerWidth(width)-2)
	wrapped := WrapText(clean, wrapWidth)
	lines := strings.Split(wrapped, "\n")
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s %s", theme.Bold(theme.Cyan("❯")), theme.Bold(lines[0]))
	for _, line := range lines[1:] {
		fmt.Fprintf(&b, "\n  %s", theme.Bold(line))
	}
	return b.String()
}

func FormatAssistantLive(theme Theme, text string, width int) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	clean := SanitizeTerminal(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	wrapWidth := max(20, ClampComposerWidth(width)-2)
	wrapped := WrapText(clean, wrapWidth)
	lines := strings.Split(wrapped, "\n")
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", theme.Green("●"), lines[0])
	for _, line := range lines[1:] {
		b.WriteByte('\n')
		b.WriteString(line)
	}
	return b.String()
}

func FormatAssistantTurn(theme Theme, markdown string, empty bool, width int) string {
	if empty || strings.TrimSpace(markdown) == "" {
		return fmt.Sprintf("%s %s", theme.Green("●"), theme.Dim("(empty response)"))
	}
	rendered := RenderMarkdown(markdown, theme, max(20, ClampComposerWidth(width)-2))
	if rendered == "" {
		return fmt.Sprintf("%s %s", theme.Green("●"), theme.Dim("(empty response)"))
	}
	trimmedRaw := strings.TrimLeft(markdown, " \t\r\n")
	if strings.HasPrefix(trimmedRaw, "```") || strings.HasPrefix(trimmedRaw, "~~~") {
		return theme.Green("●") + "\n" + rendered
	}
	lines := strings.Split(rendered, "\n")
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", theme.Green("●"), lines[0])
	for _, line := range lines[1:] {
		b.WriteByte('\n')
		b.WriteString(line)
	}
	return b.String()
}

func FormatToolBlock(theme Theme, ev ToolBlock) string {
	toolName := SanitizeInline(ev.Tool)
	label := theme.Bold(toolName)
	if ev.Status == ToolBlocked && ev.Target == "" {
		label = toolName
	}
	if ev.Target != "" {
		label += " " + SanitizeInline(ev.Target)
	}
	dur := FormatDurationShort(ev.Elapsed)
	switch ev.Status {
	case ToolBlocked:
		summary := SanitizeInline(ev.Summary)
		if summary == "" {
			summary = "blocked"
		}
		return fmt.Sprintf("  %s %s %s", theme.Red("✖"), label, theme.Red("· "+summary))
	case ToolDenied:
		return fmt.Sprintf("  %s %s %s", theme.Yellow("○"), label, theme.Dim("· denied"))
	case ToolSessionAllow:
		return fmt.Sprintf("  %s %s %s", theme.Cyan("●"), label, theme.Dim("· session allow"))
	case ToolError:
		errSummary := "error"
		if strings.TrimSpace(ev.ErrText) != "" {
			errSummary = "error: " + SummarizeOutput(ev.ErrText)
		}
		return fmt.Sprintf("  %s %s %s %s", theme.Red("✖"), label, theme.Red("· "+errSummary), theme.Dim("("+dur+")"))
	case ToolApproved:
		return fmt.Sprintf("  %s %s %s", theme.Green("✔"), label, theme.Dim(fmt.Sprintf("· %s (%s)", SanitizeInline(ev.Summary), dur)))
	default:
		return fmt.Sprintf("  %s %s %s", theme.Cyan("●"), label, theme.Dim(fmt.Sprintf("· %s (%s)", SanitizeInline(ev.Summary), dur)))
	}
}

func FormatNotice(theme Theme, level NoticeLevel, text string) string {
	if text == "" {
		return ""
	}
	safe := SanitizeInline(text)
	switch level {
	case NoticeWarn:
		if strings.HasPrefix(safe, "Model rotated:") {
			return "  " + theme.Yellow(safe)
		}
		if strings.HasPrefix(safe, "trace write failed:") {
			return fmt.Sprintf("%s %s", theme.Yellow("Warning:"), safe)
		}
		return theme.Yellow(safe)
	case NoticeDim:
		return theme.Dim(safe)
	default:
		return safe
	}
}

func FormatError(theme Theme, errText string) string {
	if errText == "" {
		return ""
	}
	return fmt.Sprintf("%s %s", theme.Bold(theme.Red("Error:")), SanitizeTerminal(errText))
}

func FormatCancelled(theme Theme) string {
	return theme.Yellow("Cancelled.")
}
