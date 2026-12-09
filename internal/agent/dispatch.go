package agent

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"github.com/lazzerex/lazzerex-harness-agent/internal/trace"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

func (a *Agent) recordToolTrace(tool, decision string, dur time.Duration, err error) {
	errMsg := ""
	if err != nil {
		errMsg = llm.RedactSecret(err, a.APIKey).Error()
	}
	a.recordTrace(trace.Event{
		Type:       trace.EventToolCall,
		Tool:       tool,
		Decision:   decision,
		DurationMS: dur.Milliseconds(),
		Error:      errMsg,
	})
}

func (a *Agent) emitToolResult(tool, target string, status ToolStatus, result string, err error, elapsed time.Duration) string {
	sink := a.getSink()
	if err != nil {
		safeErr := llm.RedactSecret(err, a.APIKey)
		sink.OnToolResult(ToolResultEvent{
			Tool:    tool,
			Target:  target,
			Status:  ToolError,
			Elapsed: elapsed,
			Err:     safeErr,
		})
		return "ERROR: " + err.Error()
	}
	sink.OnToolResult(ToolResultEvent{
		Tool:    tool,
		Target:  target,
		Status:  status,
		Summary: ui.SummarizeOutput(result),
		Elapsed: elapsed,
	})
	return result
}

func (a *Agent) runApprovalTool(ctx context.Context, tool, target, proposal string, propErr error, exec func() (string, error)) string {
	sink := a.getSink()
	if propErr != nil {
		a.recordToolTrace(tool, "blocked", 0, propErr)
		sink.OnToolResult(ToolResultEvent{
			Tool:    tool,
			Target:  target,
			Status:  ToolBlocked,
			Summary: "blocked",
			Err:     propErr,
		})
		return "ERROR: " + propErr.Error()
	}
	decision, err := sink.RequestApproval(ctx, ApprovalRequest{
		Tool:        tool,
		Target:      target,
		Proposal:    proposal,
		AllowAlways: false,
	})
	if err != nil {
		a.recordToolTrace(tool, "denied", 0, err)
		return "ERROR: read approval: " + err.Error()
	}
	if decision == ApprovalDenied {
		a.recordToolTrace(tool, "denied", 0, nil)
		sink.OnToolResult(ToolResultEvent{
			Tool:    tool,
			Target:  target,
			Status:  ToolDenied,
			Summary: "denied",
		})
		return DeniedToolResult
	}
	sink.OnToolStart(tool, target)
	start := time.Now()
	res, err := exec()
	elapsed := time.Since(start)
	a.recordToolTrace(tool, "approved", elapsed, err)
	return a.emitToolResult(tool, target, ToolApproved, res, err, elapsed)
}

func (a *Agent) shuntOutput(result string) string {
	if a.Outputs == nil || strings.HasPrefix(result, "ERROR:") {
		return result
	}
	return a.Outputs.Shunt(result, inlineShuntLimit)
}

func (a *Agent) runCommandTool(ctx context.Context, command, proposal string, propErr error) string {
	sink := a.getSink()
	if propErr != nil {
		a.recordToolTrace("run_command", "blocked", 0, propErr)
		sink.OnToolResult(ToolResultEvent{
			Tool:    "run_command",
			Status:  ToolBlocked,
			Summary: "blocked",
			Err:     propErr,
		})
		return "ERROR: " + propErr.Error()
	}
	risky := tools.CommandRiskWarning(command) != ""
	decisionLabel := "approved"
	if !risky && a.Policy.IsCommandAllowed(command) {
		decisionLabel = "session_allow"
		sink.OnToolResult(ToolResultEvent{
			Tool:    "run_command",
			Status:  ToolSessionAllow,
			Summary: "session allow",
		})
	} else {
		decision, err := sink.RequestApproval(ctx, ApprovalRequest{
			Tool:        "run_command",
			Proposal:    proposal,
			AllowAlways: !risky,
		})
		if err != nil {
			a.recordToolTrace("run_command", "denied", 0, err)
			return "ERROR: read approval: " + err.Error()
		}
		if decision == ApprovalDenied {
			a.recordToolTrace("run_command", "denied", 0, nil)
			sink.OnToolResult(ToolResultEvent{
				Tool:    "run_command",
				Status:  ToolDenied,
				Summary: "denied",
			})
			return DeniedToolResult
		}
		if decision == ApprovalAlways && !risky {
			a.Policy.AllowCommand(command)
		}
	}
	start := time.Now()
	sink.OnStatus("Running command…")
	res, err := tools.RunCommandWithSandbox(ctx, a.Workdir, command, a.Sandbox)
	sink.OnStatus("")
	elapsed := time.Since(start)
	a.recordToolTrace("run_command", decisionLabel, elapsed, err)
	return a.emitToolResult("run_command", "", ToolApproved, res, err, elapsed)
}

func (a *Agent) handleToolCall(ctx context.Context, call llm.ToolCall) string {
	sink := a.getSink()
	if !a.Policy.IsToolAllowed(call.Name) {
		a.recordToolTrace(call.Name, "blocked", 0, fmt.Errorf("disabled in plan mode"))
		sink.OnToolResult(ToolResultEvent{
			Tool:    call.Name,
			Status:  ToolBlocked,
			Summary: "blocked (plan mode)",
		})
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
		target := fmt.Sprintf("%q", ui.SanitizeInline(display))
		sink.OnToolStart("list_dir", target)
		start := time.Now()
		res, err := tools.ListDir(a.Workdir, path)
		elapsed := time.Since(start)
		a.recordToolTrace("list_dir", "auto", elapsed, err)
		return a.emitToolResult("list_dir", target, ToolAuto, res, err, elapsed)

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
		target := fmt.Sprintf("%q", ui.SanitizeInline(path))
		if startLine > 0 || endLine > 0 {
			target = fmt.Sprintf("%q (L%d-L%d)", ui.SanitizeInline(path), startLine, endLine)
		}
		sink.OnToolStart("read_file", target)
		start := time.Now()
		res, err := tools.ReadFileRange(a.Workdir, path, startLine, endLine)
		elapsed := time.Since(start)
		a.recordToolTrace("read_file", "auto", elapsed, err)
		return a.emitToolResult("read_file", target, ToolAuto, res, err, elapsed)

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
		target := fmt.Sprintf("%q in %q", ui.SanitizeInline(pattern), ui.SanitizeInline(displayPath))
		sink.OnToolStart("glob_files", target)
		start := time.Now()
		res, err := tools.GlobFiles(a.Workdir, pattern, path)
		elapsed := time.Since(start)
		a.recordToolTrace("glob_files", "auto", elapsed, err)
		return a.emitToolResult("glob_files", target, ToolAuto, res, err, elapsed)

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
		target := fmt.Sprintf("%q in %q", ui.SanitizeInline(query), ui.SanitizeInline(displayPath))
		sink.OnToolStart("search_files", target)
		start := time.Now()
		res, err := tools.SearchFiles(a.Workdir, query, path)
		elapsed := time.Since(start)
		a.recordToolTrace("search_files", "auto", elapsed, err)
		out := a.emitToolResult("search_files", target, ToolAuto, res, err, elapsed)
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
		target := fmt.Sprintf("%q", ui.SanitizeInline(id))
		sink.OnToolStart("read_output", target)
		start := time.Now()
		res, err := a.Outputs.ReadSlice(id, startLine, endLine)
		elapsed := time.Since(start)
		a.recordToolTrace("read_output", "auto", elapsed, err)
		return a.emitToolResult("read_output", target, ToolAuto, res, err, elapsed)

	case "write_file":
		path, ok := requiredStringArg(call.Args, "path")
		if !ok {
			return "ERROR: missing or invalid path argument"
		}
		content, ok := requiredStringArg(call.Args, "content")
		if !ok {
			return "ERROR: missing or invalid content argument"
		}
		target := fmt.Sprintf("%q", ui.SanitizeInline(path))
		proposal, snap, propErr := tools.FormatWriteProposal(a.Workdir, path, content, a.Theme)
		return a.runApprovalTool(ctx, "write_file", target, proposal, propErr, func() (string, error) {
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
		target := fmt.Sprintf("%q", ui.SanitizeInline(path))
		proposal, snap, propErr := tools.FormatEditProposal(a.Workdir, path, oldText, newText, a.Theme)
		return a.runApprovalTool(ctx, "edit_file", target, proposal, propErr, func() (string, error) {
			return a.writeWithCheckpoint(path, func() (string, error) {
				return tools.EditFileChecked(a.Workdir, path, oldText, newText, snap)
			})
		})

	case "run_command":
		command, ok := requiredStringArg(call.Args, "command")
		if !ok {
			return "ERROR: missing or invalid command argument"
		}
		proposal, propErr := tools.FormatCommandProposalWithSandbox(command, a.Sandbox.ActiveBackend(), a.Theme)
		out := a.runCommandTool(ctx, command, proposal, propErr)
		return a.shuntOutput(out)

	default:
		a.recordToolTrace(call.Name, "blocked", 0, fmt.Errorf("unknown tool"))
		sink.OnToolResult(ToolResultEvent{
			Tool:    call.Name,
			Status:  ToolBlocked,
			Summary: "unknown tool",
		})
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
