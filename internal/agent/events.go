package agent

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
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

type ApprovalDecision int

const (
	ApprovalDenied ApprovalDecision = iota
	ApprovalOnce
	ApprovalAlways
)

type ApprovalRequest struct {
	Tool        string
	Target      string
	Proposal    string
	AllowAlways bool
}

type ToolResultEvent struct {
	Tool    string
	Target  string
	Status  ToolStatus
	Summary string
	Elapsed time.Duration
	Err     error
}

type EventSink interface {
	OnStatus(status string)
	OnTextDelta(delta string)
	OnTextEnd()
	OnTextFallback(reply string, empty bool)
	OnToolStart(tool, target string)
	OnToolResult(ev ToolResultEvent)
	OnNotice(level NoticeLevel, text string)
	OnError(err error)
	OnCancelled()
	RequestApproval(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)
}

type plainSink struct {
	reader  *bufio.Reader
	out     io.Writer
	theme   ui.Theme
	spinner *ui.Spinner
	printer *streamPrinter
}

func newPlainSink(reader *bufio.Reader, out io.Writer, theme ui.Theme) *plainSink {
	return &plainSink{
		reader: reader,
		out:    out,
		theme:  theme,
	}
}

func (s *plainSink) stopSpinner() {
	if s.spinner != nil {
		s.spinner.Stop()
		s.spinner = nil
	}
}

func (s *plainSink) OnStatus(status string) {
	s.stopSpinner()
	if status == "" || s.out == nil {
		return
	}
	s.spinner = ui.StartSpinner(s.out, s.theme, status)
}

func (s *plainSink) OnTextDelta(delta string) {
	if delta == "" || s.out == nil {
		return
	}
	if s.printer == nil {
		wrapWidth := 0
		if ui.IsTerminalOutput(s.out) {
			wrapWidth = ui.TerminalWidth(s.out)
		}
		s.printer = &streamPrinter{
			out:      s.out,
			theme:    s.theme,
			maxWidth: wrapWidth,
			onFirst: func() {
				s.stopSpinner()
			},
		}
	}
	s.printer.emit(delta)
}

func (s *plainSink) OnTextEnd() {
	s.stopSpinner()
	if s.printer != nil {
		s.printer.flushWord()
		s.printer.FinishLine()
		s.printer = nil
	}
}

func (s *plainSink) OnTextFallback(reply string, empty bool) {
	s.stopSpinner()
	if s.out == nil {
		return
	}
	if empty || strings.TrimSpace(reply) == "" {
		fmt.Fprintf(s.out, "%s %s\n", s.theme.Green("●"), s.theme.Dim("(empty response)"))
		return
	}
	fmt.Fprintf(s.out, "%s %s\n", s.theme.Green("●"), ui.SanitizeTerminal(reply))
}

func (s *plainSink) OnToolStart(_, _ string) {}

func (s *plainSink) OnToolResult(ev ToolResultEvent) {
	s.stopSpinner()
	if s.out == nil {
		return
	}
	fmt.Fprintln(s.out, FormatToolResultLine(s.theme, ev))
}

func FormatNoticeLine(theme ui.Theme, level NoticeLevel, text string) string {
	if text == "" {
		return ""
	}
	safe := ui.SanitizeInline(text)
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

func (s *plainSink) OnNotice(level NoticeLevel, text string) {
	s.stopSpinner()
	if s.out == nil || text == "" {
		return
	}
	fmt.Fprintln(s.out, FormatNoticeLine(s.theme, level, text))
}

func (s *plainSink) OnError(err error) {
	s.stopSpinner()
	if s.out == nil || err == nil {
		return
	}
	safeErr := ui.SanitizeTerminal(err.Error())
	fmt.Fprintf(s.out, "%s %s\n", s.theme.Bold(s.theme.Red("Error:")), safeErr)
}

func (s *plainSink) OnCancelled() {
	s.stopSpinner()
	if s.out == nil {
		return
	}
	fmt.Fprintln(s.out, s.theme.Yellow("Cancelled."))
}

func (s *plainSink) RequestApproval(_ context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	s.stopSpinner()
	if req.Tool == "run_command" {
		dec, err := ui.AskCommandApproval(s.reader, s.out, s.theme, req.Proposal, req.AllowAlways)
		if err != nil {
			return ApprovalDenied, err
		}
		switch dec {
		case ui.ApprovalOnce:
			return ApprovalOnce, nil
		case ui.ApprovalAlways:
			return ApprovalAlways, nil
		default:
			return ApprovalDenied, nil
		}
	}
	approved, err := ui.AskApproval(s.reader, s.out, s.theme, req.Proposal)
	if err != nil {
		return ApprovalDenied, err
	}
	if approved {
		return ApprovalOnce, nil
	}
	return ApprovalDenied, nil
}

func FormatToolResultLine(theme ui.Theme, ev ToolResultEvent) string {
	toolName := ui.SanitizeInline(ev.Tool)
	label := theme.Bold(toolName)
	if ev.Status == ToolBlocked && ev.Target == "" {
		label = toolName
	}
	if ev.Target != "" {
		label += " " + ev.Target
	}
	dur := ui.FormatDurationShort(ev.Elapsed)
	switch ev.Status {
	case ToolBlocked:
		return fmt.Sprintf("  %s %s %s", theme.Red("✖"), label, theme.Red("· "+ev.Summary))
	case ToolDenied:
		return fmt.Sprintf("  %s %s %s", theme.Yellow("○"), label, theme.Dim("· denied"))
	case ToolSessionAllow:
		return fmt.Sprintf("  %s %s %s", theme.Cyan("●"), label, theme.Dim("· session allow"))
	case ToolError:
		return fmt.Sprintf("  %s %s %s", theme.Red("✖"), label, theme.Dim("· error ("+dur+")"))
	case ToolApproved:
		return fmt.Sprintf("  %s %s %s", theme.Green("✔"), label, theme.Dim(fmt.Sprintf("· %s (%s)", ev.Summary, dur)))
	default:
		return fmt.Sprintf("  %s %s %s", theme.Cyan("●"), label, theme.Dim(fmt.Sprintf("· %s (%s)", ev.Summary, dur)))
	}
}
