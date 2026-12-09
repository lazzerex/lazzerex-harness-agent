package agent

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

type tuiSink struct {
	theme ui.Theme
	emit  func(ui.AppEvent)
}

func (s *tuiSink) OnStatus(status string) {
	s.emit(ui.AppEvent{Kind: ui.AppEventStatus, Text: status})
}

func (s *tuiSink) OnTextDelta(delta string) {
	if delta == "" {
		return
	}
	s.emit(ui.AppEvent{Kind: ui.AppEventTextDelta, Text: delta})
}

func (s *tuiSink) OnTextEnd() {
	s.emit(ui.AppEvent{Kind: ui.AppEventTextEnd})
}

func (s *tuiSink) OnTextFallback(reply string, empty bool) {
	s.emit(ui.AppEvent{Kind: ui.AppEventTextFallback, Text: reply, EmptyReply: empty})
}

func (s *tuiSink) OnToolStart(tool, _ string) {
	s.emit(ui.AppEvent{Kind: ui.AppEventStatus, Text: fmt.Sprintf("Running %s…", ui.SanitizeInline(tool))})
}

func (s *tuiSink) OnToolResult(ev ToolResultEvent) {
	tb := toUIToolBlock(ev)
	s.emit(ui.AppEvent{Kind: ui.AppEventToolResult, Tool: &tb})
}

func (s *tuiSink) OnNotice(level NoticeLevel, text string) {
	if text == "" {
		return
	}
	s.emit(ui.AppEvent{Kind: ui.AppEventNotice, Notice: toUINoticeLevel(level), Text: text})
}

func (s *tuiSink) OnError(err error) {
	if err == nil {
		return
	}
	s.emit(ui.AppEvent{Kind: ui.AppEventError, Text: err.Error()})
}

func (s *tuiSink) OnCancelled() {
	s.emit(ui.AppEvent{Kind: ui.AppEventCancelled})
}

func (s *tuiSink) RequestApproval(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	var (
		decision ApprovalDecision
		askErr   error
	)
	done := make(chan error, 1)
	s.emit(ui.AppEvent{
		Kind: ui.AppEventExec,
		ExecFn: func(in io.Reader, out io.Writer) error {
			r := bufio.NewReader(in)
			if req.Tool == "run_command" {
				dec, err := ui.AskCommandApproval(r, out, s.theme, req.Proposal, req.AllowAlways)
				if err != nil {
					askErr = err
					return nil
				}
				switch dec {
				case ui.ApprovalOnce:
					decision = ApprovalOnce
				case ui.ApprovalAlways:
					decision = ApprovalAlways
				default:
					decision = ApprovalDenied
				}
				return nil
			}
			approved, err := ui.AskApproval(r, out, s.theme, req.Proposal)
			if err != nil {
				askErr = err
				return nil
			}
			if approved {
				decision = ApprovalOnce
			}
			return nil
		},
		ExecDone: done,
	})
	select {
	case err := <-done:
		if err != nil {
			return ApprovalDenied, err
		}
		return decision, askErr
	case <-ctx.Done():
		return ApprovalDenied, ctx.Err()
	}
}

func buildPromptMeta(ag *Agent, history []llm.Message) ui.PromptMeta {
	if ag == nil {
		return ui.PromptMeta{}
	}
	tokens, exact := ag.CurrentContextTokens(history)
	return ui.PromptMeta{
		Model:       ag.ActiveModel(),
		Workdir:     ag.Workdir,
		Mode:        string(ag.Policy.ActiveMode()),
		Sandbox:     ag.Sandbox.ActiveBackend(),
		Turns:       ag.Turns,
		Tokens:      tokens,
		ExactTokens: exact,
	}
}

func runInteractiveModelPicker(ctx context.Context, ag *Agent, theme ui.Theme, emit func(ui.AppEvent)) {
	models := ag.AvailableModels()
	var (
		chosen  string
		changed bool
		pickErr error
	)
	done := make(chan error, 1)
	emit(ui.AppEvent{
		Kind: ui.AppEventExec,
		ExecFn: func(in io.Reader, out io.Writer) error {
			chosen, changed, pickErr = ui.SelectModelInteractive(in, out, theme, models, ag.ActiveModel())
			return nil
		},
		ExecDone: done,
	})
	select {
	case err := <-done:
		if err != nil {
			emit(ui.AppEvent{Kind: ui.AppEventPrint, Text: fmt.Sprintf("%s %s", theme.Red("Error:"), ui.SanitizeInline(err.Error()))})
			return
		}
	case <-ctx.Done():
		return
	}
	if pickErr != nil {
		emit(ui.AppEvent{Kind: ui.AppEventPrint, Text: fmt.Sprintf("%s %s", theme.Red("Error:"), ui.SanitizeInline(pickErr.Error()))})
		return
	}
	if changed {
		ag.UpdateModel(chosen)
		emit(ui.AppEvent{Kind: ui.AppEventPrint, Text: fmt.Sprintf("Model switched to: %s", ag.ActiveModel())})
		return
	}
	emit(ui.AppEvent{Kind: ui.AppEventPrint, Text: theme.Dim("Model unchanged: " + ag.ActiveModel())})
}

func runInteractiveApp(ctx context.Context, ag *Agent, in io.Reader, out io.Writer, theme ui.Theme) error {
	var history []llm.Message
	initialMeta := buildPromptMeta(ag, history)

	return ui.RunApp(ctx, in, out, theme, initialMeta, func(turnCtx context.Context, input string, emit func(ui.AppEvent)) (ui.PromptMeta, bool) {
		trimmed := strings.TrimSpace(input)
		if trimmed == "" {
			return buildPromptMeta(ag, history), false
		}

		sink := &tuiSink{theme: theme, emit: emit}
		if ag != nil {
			ag.Events = sink
			defer func() { ag.Events = nil }()
		}

		if strings.HasPrefix(trimmed, "/") {
			fields := strings.Fields(trimmed)
			if len(fields) == 1 && fields[0] == "/model" && ag != nil && len(ag.AvailableModels()) > 0 {
				runInteractiveModelPicker(turnCtx, ag, theme, emit)
				return buildPromptMeta(ag, history), false
			}
			var buf bytes.Buffer
			var shouldExit bool
			history, shouldExit = handleSlashCommand(turnCtx, ag, history, trimmed, nil, &buf, theme, false)
			if buf.Len() > 0 {
				emit(ui.AppEvent{Kind: ui.AppEventPrint, Text: buf.String()})
			}
			return buildPromptMeta(ag, history), shouldExit
		}

		if ag != nil {
			history = ag.RunTurn(turnCtx, history, trimmed)
			if len(history) >= historyWarnThreshold {
				sink.OnNotice(NoticeWarn, "Note: conversation history is getting long; run /compact or /clear.")
			}
		}
		return buildPromptMeta(ag, history), false
	})
}
