package agent

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

func (a *Agent) logToolResult(icon, label, result string, err error, elapsed time.Duration) string {
	dur := ui.FormatDurationShort(elapsed)
	if err != nil {
		fmt.Fprintf(a.Out, "%s %s %s\n", a.Theme.Red("✖"), label, a.Theme.Dim("· error ("+dur+")"))
		return "ERROR: " + err.Error()
	}
	summary := ui.SummarizeOutput(result)
	fmt.Fprintf(a.Out, "%s %s %s\n", icon, label, a.Theme.Dim(fmt.Sprintf("· %s (%s)", summary, dur)))
	return result
}

func (a *Agent) runApprovalTool(label, proposal string, propErr error, exec func() (string, error)) string {
	if propErr != nil {
		fmt.Fprintf(a.Out, "%s %s %s\n", a.Theme.Red("✖"), label, a.Theme.Red("· blocked"))
		return "ERROR: " + propErr.Error()
	}
	approved, err := ui.AskApproval(a.Reader, a.Out, a.Theme, proposal)
	if err != nil {
		return "ERROR: read approval: " + err.Error()
	}
	if !approved {
		fmt.Fprintf(a.Out, "%s %s %s\n", a.Theme.Yellow("○"), label, a.Theme.Dim("· denied"))
		return DeniedToolResult
	}
	start := time.Now()
	res, err := exec()
	return a.logToolResult(a.Theme.Green("✔"), label, res, err, time.Since(start))
}

func (a *Agent) shuntOutput(result string) string {
	if a.Outputs == nil || strings.HasPrefix(result, "ERROR:") {
		return result
	}
	return a.Outputs.Shunt(result, inlineShuntLimit)
}

func (a *Agent) runCommandTool(ctx context.Context, label, command, proposal string, propErr error) string {
	if propErr != nil {
		fmt.Fprintf(a.Out, "%s %s %s\n", a.Theme.Red("✖"), label, a.Theme.Red("· blocked"))
		return "ERROR: " + propErr.Error()
	}
	risky := tools.CommandRiskWarning(command) != ""
	if !risky && a.Policy.IsCommandAllowed(command) {
		fmt.Fprintf(a.Out, "%s %s %s\n", a.Theme.Cyan("●"), label, a.Theme.Dim("· session allow"))
	} else {
		decision, err := ui.AskCommandApproval(a.Reader, a.Out, a.Theme, proposal, !risky)
		if err != nil {
			return "ERROR: read approval: " + err.Error()
		}
		if decision == ui.ApprovalDenied {
			fmt.Fprintf(a.Out, "%s %s %s\n", a.Theme.Yellow("○"), label, a.Theme.Dim("· denied"))
			return DeniedToolResult
		}
		if decision == ui.ApprovalAlways && !risky {
			a.Policy.AllowCommand(command)
		}
	}
	start := time.Now()
	sp := ui.StartSpinner(a.Out, a.Theme, "Running command...")
	res, err := tools.RunCommandWithSandbox(ctx, a.Workdir, command, a.Sandbox)
	sp.Stop()
	return a.logToolResult(a.Theme.Green("✔"), label, res, err, time.Since(start))
}

func (a *Agent) handleToolCall(ctx context.Context, call llm.ToolCall) string {
	if !a.Policy.IsToolAllowed(call.Name) {
		fmt.Fprintf(a.Out, "%s %s %s\n", a.Theme.Red("✖"), ui.SanitizeInline(call.Name), a.Theme.Red("· blocked (plan mode)"))
		return fmt.Sprintf("ERROR: tool %q is disabled in plan mode (read-only)", call.Name)
	}
	switch call.Name {
	case "list_dir":
		path, ok := optionalStringArg(call.Args, "path")
		if !ok {
			return "ERROR: invalid path argument"
		}
		display := path
		if strings.TrimSpace(display) == "" {
			display = "."
		}
		start := time.Now()
		res, err := tools.ListDir(a.Workdir, path)
		return a.logToolResult(a.Theme.Cyan("●"), fmt.Sprintf("%s %q", a.Theme.Bold("list_dir"), ui.SanitizeInline(display)), res, err, time.Since(start))

	case "read_file":
		path, ok := requiredStringArg(call.Args, "path")
		if !ok {
			return "ERROR: missing or invalid path argument"
		}
		startLine, ok := optionalIntArg(call.Args, "start_line")
		if !ok {
			return "ERROR: invalid start_line argument"
		}
		endLine, ok := optionalIntArg(call.Args, "end_line")
		if !ok {
			return "ERROR: invalid end_line argument"
		}
		label := fmt.Sprintf("%s %q", a.Theme.Bold("read_file"), ui.SanitizeInline(path))
		if startLine > 0 || endLine > 0 {
			label = fmt.Sprintf("%s %q (L%d-L%d)", a.Theme.Bold("read_file"), ui.SanitizeInline(path), startLine, endLine)
		}
		start := time.Now()
		res, err := tools.ReadFileRange(a.Workdir, path, startLine, endLine)
		return a.logToolResult(a.Theme.Cyan("●"), label, res, err, time.Since(start))

	case "glob_files":
		pattern, ok := requiredStringArg(call.Args, "pattern")
		if !ok {
			return "ERROR: missing or invalid pattern argument"
		}
		path, ok := optionalStringArg(call.Args, "path")
		if !ok {
			return "ERROR: invalid path argument"
		}
		displayPath := path
		if strings.TrimSpace(displayPath) == "" {
			displayPath = "."
		}
		start := time.Now()
		res, err := tools.GlobFiles(a.Workdir, pattern, path)
		label := fmt.Sprintf("%s %q in %q", a.Theme.Bold("glob_files"), ui.SanitizeInline(pattern), ui.SanitizeInline(displayPath))
		return a.logToolResult(a.Theme.Cyan("●"), label, res, err, time.Since(start))

	case "search_files":
		query, ok := requiredStringArg(call.Args, "query")
		if !ok {
			return "ERROR: missing or invalid query argument"
		}
		path, ok := optionalStringArg(call.Args, "path")
		if !ok {
			return "ERROR: invalid path argument"
		}
		displayPath := path
		if strings.TrimSpace(displayPath) == "" {
			displayPath = "."
		}
		start := time.Now()
		res, err := tools.SearchFiles(a.Workdir, query, path)
		label := fmt.Sprintf("%s %q in %q", a.Theme.Bold("search_files"), ui.SanitizeInline(query), ui.SanitizeInline(displayPath))
		out := a.logToolResult(a.Theme.Cyan("●"), label, res, err, time.Since(start))
		return a.shuntOutput(out)

	case "read_output":
		id, ok := requiredStringArg(call.Args, "id")
		if !ok {
			return "ERROR: missing or invalid id argument"
		}
		startLine, ok := optionalIntArg(call.Args, "start_line")
		if !ok {
			return "ERROR: invalid start_line argument"
		}
		endLine, ok := optionalIntArg(call.Args, "end_line")
		if !ok {
			return "ERROR: invalid end_line argument"
		}
		start := time.Now()
		res, err := a.Outputs.ReadSlice(id, startLine, endLine)
		label := fmt.Sprintf("%s %q", a.Theme.Bold("read_output"), ui.SanitizeInline(id))
		return a.logToolResult(a.Theme.Cyan("●"), label, res, err, time.Since(start))

	case "write_file":
		path, ok := requiredStringArg(call.Args, "path")
		if !ok {
			return "ERROR: missing or invalid path argument"
		}
		content, ok := requiredStringArg(call.Args, "content")
		if !ok {
			return "ERROR: missing or invalid content argument"
		}
		label := fmt.Sprintf("%s %q", a.Theme.Bold("write_file"), ui.SanitizeInline(path))
		proposal, snap, propErr := tools.FormatWriteProposal(a.Workdir, path, content, a.Theme)
		return a.runApprovalTool(label, proposal, propErr, func() (string, error) {
			return a.writeWithCheckpoint(path, func() (string, error) {
				return tools.WriteFileChecked(a.Workdir, path, content, snap)
			})
		})

	case "edit_file":
		path, ok := requiredStringArg(call.Args, "path")
		if !ok {
			return "ERROR: missing or invalid path argument"
		}
		oldText, ok := requiredStringArg(call.Args, "old_text")
		if !ok {
			return "ERROR: missing or invalid old_text argument"
		}
		newText, ok := requiredStringArg(call.Args, "new_text")
		if !ok {
			return "ERROR: missing or invalid new_text argument"
		}
		label := fmt.Sprintf("%s %q", a.Theme.Bold("edit_file"), ui.SanitizeInline(path))
		proposal, snap, propErr := tools.FormatEditProposal(a.Workdir, path, oldText, newText, a.Theme)
		return a.runApprovalTool(label, proposal, propErr, func() (string, error) {
			return a.writeWithCheckpoint(path, func() (string, error) {
				return tools.EditFileChecked(a.Workdir, path, oldText, newText, snap)
			})
		})

	case "run_command":
		command, ok := requiredStringArg(call.Args, "command")
		if !ok {
			return "ERROR: missing or invalid command argument"
		}
		label := a.Theme.Bold("run_command")
		proposal, propErr := tools.FormatCommandProposalWithSandbox(command, a.Sandbox.ActiveBackend(), a.Theme)
		out := a.runCommandTool(ctx, label, command, proposal, propErr)
		return a.shuntOutput(out)

	default:
		fmt.Fprintf(a.Out, "%s %s %s\n", a.Theme.Red("✖"), ui.SanitizeInline(call.Name), a.Theme.Red("· unknown tool"))
		return fmt.Sprintf("ERROR: unknown tool %q", call.Name)
	}
}

func (a *Agent) writeWithCheckpoint(path string, fn func() (string, error)) (string, error) {
	captured := false
	if a.Checkpoints != nil {
		if err := a.Checkpoints.Capture(a.Workdir, path); err == nil {
			captured = true
		}
	}
	res, err := fn()
	if err != nil && captured && len(a.Checkpoints.items) > 0 {
		last := a.Checkpoints.items[len(a.Checkpoints.items)-1]
		a.Checkpoints.items = a.Checkpoints.items[:len(a.Checkpoints.items)-1]
		a.Checkpoints.totalBytes -= len(last.Content)
	}
	return res, err
}

func requiredStringArg(args map[string]any, key string) (string, bool) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return "", false
	}
	val, ok := raw.(string)
	return val, ok
}

func optionalStringArg(args map[string]any, key string) (string, bool) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return "", true
	}
	val, ok := raw.(string)
	return val, ok
}

func optionalIntArg(args map[string]any, key string) (int, bool) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return 0, true
	}
	switch v := raw.(type) {
	case int:
		return v, true
	case int32:
		return int(v), true
	case int64:
		return int(v), true
	case float64:
		if math.Trunc(v) != v {
			return 0, false
		}
		return int(v), true
	default:
		return 0, false
	}
}
