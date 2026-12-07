package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
	"google.golang.org/genai"
)

const historyWarnThreshold = 40

func handleSlashCommand(ctx context.Context, ag *Agent, history []*genai.Content, input string, out io.Writer, theme ui.Theme) ([]*genai.Content, bool) {
	fields := strings.Fields(input)
	cmd := fields[0]

	switch cmd {
	case "/exit", "/quit":
		return history, true

	case "/reset", "/clear":
		if ag != nil {
			ag.Turns = 0
			ag.ToolCalls = 0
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
			"  auto:  list_dir, read_file, search_files",
			"  y/n:   write_file, edit_file, run_command",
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
		body := fmt.Sprintf("model: %s\nworkdir: %s\nmax_steps: %d\nturns: %d\ntool_calls: %d\nhistory_messages: %d (~%d tokens)",
			ag.ActiveModel(), ag.Workdir, ag.MaxSteps, ag.Turns, ag.ToolCalls, len(history), EstimateHistoryTokens(history))
		fmt.Fprintln(out, ui.RenderOpenFrame("Status", body, theme.Cyan, theme))
		return history, false

	case "/model":
		if ag == nil {
			return history, false
		}
		if len(fields) == 1 {
			fmt.Fprintf(out, "Current model: %s\n", ag.ActiveModel())
			return history, false
		}
		if len(fields) > 2 {
			fmt.Fprintln(out, theme.Red("Usage: /model <model-name>"))
			return history, false
		}
		ag.UpdateModel(fields[1])
		fmt.Fprintf(out, "Model switched to: %s\n", ag.ActiveModel())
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
		fmt.Fprintln(out, ui.RenderOpenFrame("Workspace: "+ag.Workdir, tree, theme.Cyan, theme))
		return history, false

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

func RunChatLoop(ctx context.Context, ag *Agent, in io.Reader, out io.Writer) error {
	reader := bufio.NewReader(in)
	theme := ui.NewTheme(out)
	if ag != nil {
		ag.Reader = reader
		ag.Out = out
		ag.Theme = theme
	}
	var history []*genai.Content
	var promptHistory []string

	for {
		if ag != nil {
			ui.RenderPrompt(out, theme, ag.ActiveModel(), ag.Workdir, ag.Turns, EstimateHistoryTokens(history))
		} else {
			fmt.Fprint(out, "\n"+theme.Bold(theme.Cyan("❯ ")))
		}
		line, ok, err := ui.ReadPromptLine(in, reader, out, theme, promptHistory)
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
			history, shouldExit = handleSlashCommand(ctx, ag, history, input, out, theme)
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
