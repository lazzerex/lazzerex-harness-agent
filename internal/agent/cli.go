package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"github.com/lazzerex/lazzerex-harness-agent/internal/trace"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

const historyWarnThreshold = 40

func handleSlashCommand(ctx context.Context, ag *Agent, history []llm.Message, input string, in io.Reader, out io.Writer, theme ui.Theme, interactive bool) ([]llm.Message, bool) {
	fields := strings.Fields(input)
	cmd := fields[0]

	switch cmd {
	case "/exit", "/quit":
		return history, true

	case "/reset", "/clear":
		if ag != nil {
			ag.Turns = 0
			ag.ToolCalls = 0
			ag.Usage.Reset()
			ag.Outputs.Clear()
			ag.ResetWorkspaceContext()
			ag.recordTrace(trace.Event{Type: trace.EventHistoryReset})
		}
		fmt.Fprintln(out, theme.Dim("Conversation history cleared."))
		return nil, false

	case "/help":
		lines := []string{theme.Bold("Commands:")}
		for _, item := range ui.SlashCommands {
			lines = append(lines, fmt.Sprintf("  %-17s %s", item.Name+item.Args, item.Desc))
		}
		lines = append(lines,
			"",
			theme.Bold("Tools:"),
			"  auto:   list_dir, read_file, glob_files, search_files, read_output",
			"  y/n:    write_file, edit_file (blocked in /mode plan)",
			"  y/n/a:  run_command (a = session allow; blocked in /mode plan)",
			"",
			theme.Dim("Tips: type / for live suggestions (Tab/→ accept, ↑/↓ select), Ctrl+C cancels active turn."),
		)
		fmt.Fprintln(out, ui.RenderOpenFrame("Help", strings.Join(lines, "\n"), theme.Cyan, theme))
		return history, false

	case "/status":
		if ag == nil {
			fmt.Fprintln(out, "No active session.")
			return history, false
		}
		ctxTokens, exact := ag.CurrentContextTokens(history)
		tokLabel := fmt.Sprintf("~%d tokens", ctxTokens)
		if exact {
			tokLabel = fmt.Sprintf("%d tokens", ctxTokens)
		}
		body := fmt.Sprintf("model: %s\nmode: %s\nsandbox: %s\nworkdir: %s\nmax_steps: %d\nturns: %d\ntool_calls: %d\nhistory_messages: %d (%s)\nusage: prompt=%d output=%d cached=%d\npruned_outputs: %d\nundo_checkpoints: %d\nsession_allow_rules: %d",
			ui.SanitizeInline(ag.ActiveModel()), ag.Policy.ActiveMode(), ag.Sandbox.ActiveBackend(), ui.SanitizeInline(ag.Workdir), ag.MaxSteps, ag.Turns, ag.ToolCalls, len(history), tokLabel,
			ag.Usage.TotalPromptTokens, ag.Usage.TotalOutputTokens, ag.Usage.TotalCachedTokens,
			ag.Usage.PrunedOutputs, ag.Checkpoints.Len(), ag.Policy.AllowedCommandCount())
		if ag.Trace != nil {
			body += "\nsession_id: " + ag.Trace.SessionID()
		}
		fmt.Fprintln(out, ui.RenderOpenFrame("Status", body, theme.Cyan, theme))
		return history, false

	case "/mode":
		if ag == nil {
			return history, false
		}
		if len(fields) == 1 {
			cur := ag.Policy.ActiveMode()
			if cur == ModePlan {
				fmt.Fprintln(out, "Current mode: plan (read-only)")
			} else {
				fmt.Fprintln(out, "Current mode: ask")
			}
			return history, false
		}
		if len(fields) > 2 {
			fmt.Fprintln(out, theme.Red("Usage: /mode [ask|plan]"))
			return history, false
		}
		mode, err := ParseMode(fields[1])
		if err != nil {
			fmt.Fprintln(out, theme.Red("Usage: /mode [ask|plan]"))
			return history, false
		}
		ag.Policy.SetMode(mode)
		if mode == ModePlan {
			fmt.Fprintln(out, "Mode switched to: plan (read-only)")
		} else {
			fmt.Fprintln(out, "Mode switched to: ask")
		}
		return history, false

	case "/model":
		handleModelCommand(ag, fields, in, out, theme, interactive)
		return history, false

	case "/tree":
		if ag == nil {
			return history, false
		}
		tree, err := tools.TreeSummary(ag.Workdir)
		if err != nil {
			fmt.Fprintf(out, "%s %v\n", theme.Bold(theme.Red("Error:")), err)
			return history, false
		}
		fmt.Fprintln(out, ui.RenderOpenFrame("Workspace: "+ui.SanitizeInline(ag.Workdir), tree, theme.Cyan, theme))
		return history, false

	case "/undo":
		if ag == nil || ag.Checkpoints == nil {
			fmt.Fprintln(out, theme.Dim("Nothing to undo."))
			return history, false
		}
		summary, err := ag.Checkpoints.Undo(ag.Workdir, theme)
		if err != nil {
			fmt.Fprintf(out, "%s %v\n", theme.Yellow("Note:"), err)
			return history, false
		}
		fmt.Fprintln(out, summary)
		return history, false

	case "/sessions":
		handleSessionsCommand(ag, out, theme)
		return history, false

	case "/resume":
		return handleResumeCommand(ag, history, fields, out, theme), false

	case "/compact":
		if ag == nil || len(history) == 0 {
			fmt.Fprintln(out, theme.Dim("Nothing to compact."))
			return history, false
		}
		before := len(history)
		compacted, err := ag.CompactHistory(ctx, history)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				fmt.Fprintln(out, theme.Yellow("Cancelled."))
				return history, false
			}
			fmt.Fprintf(out, "%s %v\n", theme.Bold(theme.Red("Error:")), err)
			return history, false
		}
		fmt.Fprintf(out, "%s\n", theme.Dim(fmt.Sprintf("Compacted history: %d -> %d messages.", before, len(compacted))))
		return compacted, false

	default:
		if suggestion := ui.SuggestClosestCommand(cmd); suggestion != "" {
			fmt.Fprintf(out, "%s Unknown command %q. Did you mean %s?\n", theme.Yellow("Note:"), cmd, theme.Bold(theme.Cyan(suggestion)))
		} else {
			fmt.Fprintf(out, "%s Unknown command %q. Type /help for available commands.\n", theme.Yellow("Note:"), cmd)
		}
		return history, false
	}
}

func handleSessionsCommand(ag *Agent, out io.Writer, theme ui.Theme) {
	if ag == nil || ag.Trace == nil {
		fmt.Fprintln(out, theme.Dim("Session tracing is disabled."))
		return
	}
	sessions, err := trace.ListSessions(ag.Trace.Dir(), 20)
	if err != nil {
		fmt.Fprintf(out, "%s %s\n", theme.Bold(theme.Red("Error:")), ui.SanitizeInline(err.Error()))
		return
	}
	if len(sessions) == 0 {
		fmt.Fprintln(out, theme.Dim("No recorded sessions."))
		return
	}
	currentID := ag.Trace.SessionID()
	lines := make([]string, 0, len(sessions))
	for _, s := range sessions {
		marker := "  "
		if s.ID == currentID {
			marker = theme.Cyan("▸ ")
		}
		line := fmt.Sprintf("%s%s  %d msgs", marker, theme.Bold(s.ID), s.Messages)
		if s.Model != "" {
			line += "  " + theme.Dim(ui.SanitizeInline(s.Model))
		}
		if s.Preview != "" {
			line += "  " + ui.SanitizeInline(s.Preview)
		}
		lines = append(lines, line)
	}
	fmt.Fprintln(out, ui.RenderOpenFrame("Sessions", strings.Join(lines, "\n"), theme.Cyan, theme))
	fmt.Fprintln(out, theme.Dim("Use /resume <session-id> to load a session."))
}

func handleResumeCommand(ag *Agent, history []llm.Message, fields []string, out io.Writer, theme ui.Theme) []llm.Message {
	if ag == nil || ag.Trace == nil {
		fmt.Fprintln(out, theme.Dim("Session tracing is disabled."))
		return history
	}
	if len(fields) != 2 {
		fmt.Fprintln(out, theme.Red("Usage: /resume <session-id>"))
		return history
	}
	loaded, meta, err := trace.LoadSession(ag.Trace.Dir(), fields[1])
	if err != nil {
		fmt.Fprintf(out, "%s %s\n", theme.Bold(theme.Red("Error:")), ui.SanitizeInline(err.Error()))
		return history
	}
	if err := ag.Trace.SwitchSession(meta.ID); err != nil {
		fmt.Fprintf(out, "%s %s\n", theme.Bold(theme.Red("Error:")), ui.SanitizeInline(err.Error()))
		return history
	}
	ag.Turns = meta.Turns
	ag.ToolCalls = meta.ToolCalls
	ag.Usage = SessionUsage{
		LastPromptTokens:  meta.LastPromptTokens,
		TotalPromptTokens: meta.TotalUsage.PromptTokens,
		TotalOutputTokens: meta.TotalUsage.OutputTokens,
		TotalCachedTokens: meta.TotalUsage.CachedTokens,
		HasRealUsage:      meta.HasUsage,
	}
	if ag.Outputs != nil {
		ag.Outputs.Clear()
	}
	if ag.Checkpoints != nil {
		*ag.Checkpoints = CheckpointStack{}
	}
	fmt.Fprintf(out, "Resumed session %s (%d messages).\n", meta.ID, len(loaded))
	return loaded
}

func handleModelCommand(ag *Agent, fields []string, in io.Reader, out io.Writer, theme ui.Theme, interactive bool) {
	if ag == nil {
		return
	}
	models := ag.AvailableModels()
	if len(fields) == 1 {
		if interactive && len(models) > 0 {
			chosen, changed, err := ui.SelectModelInteractive(in, out, theme, models, ag.ActiveModel())
			if err != nil {
				fmt.Fprintf(out, "%s %v\n", theme.Red("Error:"), err)
				return
			}
			if changed {
				ag.UpdateModel(chosen)
				fmt.Fprintf(out, "Model switched to: %s\n", ag.ActiveModel())
			} else {
				fmt.Fprintf(out, "%s\n", theme.Dim("Model unchanged: "+ag.ActiveModel()))
			}
			return
		}
		fmt.Fprintf(out, "Current model: %s\n", ag.ActiveModel())
		fmt.Fprintln(out, ui.FormatModelList(models, ag.ActiveModel(), theme))
		fmt.Fprintln(out, theme.Dim("Use /model <number|name|next> to switch."))
		return
	}
	if len(fields) > 2 {
		fmt.Fprintf(out, "%s\n", theme.Red(fmt.Sprintf("Usage: /model [1-%d|name|next]", len(models))))
		return
	}
	applyModelArg(ag, models, fields[1], out, theme)
}

func applyModelArg(ag *Agent, models []string, arg string, out io.Writer, theme ui.Theme) {
	lowerArg := strings.ToLower(strings.TrimSpace(arg))
	if lowerArg == "next" || lowerArg == "rotate" {
		next, ok := llm.NextModel(ag.ActiveModel(), models)
		if !ok {
			fmt.Fprintln(out, theme.Dim("Only one model in rotation pool."))
			return
		}
		ag.UpdateModel(next)
		fmt.Fprintf(out, "Model switched to: %s\n", ag.ActiveModel())
		return
	}
	if idx, err := strconv.Atoi(arg); err == nil {
		if idx < 1 || idx > len(models) {
			fmt.Fprintf(out, "%s\n", theme.Red(fmt.Sprintf("Usage: /model [1-%d|name|next]", len(models))))
			return
		}
		ag.UpdateModel(models[idx-1])
		fmt.Fprintf(out, "Model switched to: %s\n", ag.ActiveModel())
		return
	}
	if err := llm.ValidateModelName(arg); err != nil {
		fmt.Fprintf(out, "%s %s\n", theme.Red("Error:"), ui.SanitizeInline(err.Error()))
		return
	}
	ag.UpdateModel(arg)
	fmt.Fprintf(out, "Model switched to: %s\n", ag.ActiveModel())
}

func RunChatLoop(ctx context.Context, ag *Agent, in io.Reader, out io.Writer) error {
	reader := bufio.NewReader(in)
	theme := ui.NewTheme(out)
	interactive := ui.IsInteractiveTerminal(in, out)
	if ag != nil {
		ag.Reader = reader
		ag.Out = out
		ag.Theme = theme
		if ag.Outputs == nil {
			ag.Outputs = tools.NewOutputStore()
		}
		if ag.Checkpoints == nil {
			ag.Checkpoints = &CheckpointStack{}
		}
	}
	var history []llm.Message
	var promptHistory []string

	for {
		var meta ui.PromptMeta
		if ag != nil {
			tokens, exact := ag.CurrentContextTokens(history)
			meta = ui.PromptMeta{
				Model:       ag.ActiveModel(),
				Workdir:     ag.Workdir,
				Mode:        string(ag.Policy.ActiveMode()),
				Sandbox:     ag.Sandbox.ActiveBackend(),
				Turns:       ag.Turns,
				Tokens:      tokens,
				ExactTokens: exact,
			}
		}
		if !interactive {
			if ag != nil {
				ui.RenderPrompt(out, theme, meta)
			} else {
				fmt.Fprint(out, "\n"+theme.Bold(theme.Cyan("❯ ")))
			}
		}
		line, ok, err := ui.ReadPromptLine(in, reader, out, theme, meta, promptHistory)
		if err != nil {
			return err
		}
		if !ok {
			break
		}

		input := strings.TrimSpace(line)
		if input == "" {
			continue
		}
		promptHistory = append(promptHistory, input)
		if strings.HasPrefix(input, "/") {
			var shouldExit bool
			history, shouldExit = handleSlashCommand(ctx, ag, history, input, in, out, theme, interactive)
			if shouldExit {
				break
			}
			continue
		}

		history = ag.RunTurn(ctx, history, input)

		if len(history) >= historyWarnThreshold {
			fmt.Fprintln(out, theme.Yellow("Note: conversation history is getting long; run /compact or /clear."))
		}
	}

	return nil
}
