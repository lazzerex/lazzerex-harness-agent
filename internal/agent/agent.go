package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
	"google.golang.org/genai"
)

const (
	systemPrompt = "You are a coding assistant working inside one fixed working directory. " +
		"Use only the provided tools (list_dir, read_file, search_files, write_file, edit_file, run_command). " +
		"Prefer edit_file for small targeted edits to existing files instead of rewriting whole files with write_file. " +
		"Always use relative paths within the working directory. " +
		"Never invent or assume tool results. " +
		"When an action is denied by the user or a tool returns an error, state that plainly."
	compactPrompt    = "Summarize our conversation so far in concise bullet points. Preserve key file paths, code changes, decisions, denials, and pending tasks. Do not call tools."
	DeniedToolResult = "The user denied this action."
)

type GenerateFunc func(ctx context.Context, history []*genai.Content, config *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error)

type Agent struct {
	Generate  GenerateFunc
	GetModel  func() string
	SetModel  func(string)
	Model     string
	Workdir   string
	MaxSteps  int
	Reader    *bufio.Reader
	Out       io.Writer
	Theme     ui.Theme
	APIKey    string
	Turns     int
	ToolCalls int
}

func (a *Agent) ActiveModel() string {
	if a.GetModel != nil {
		return a.GetModel()
	}
	return a.Model
}

func (a *Agent) UpdateModel(model string) {
	a.Model = model
	if a.SetModel != nil {
		a.SetModel(model)
	}
}

func (a *Agent) generateConfig() *genai.GenerateContentConfig {
	return &genai.GenerateContentConfig{
		SystemInstruction: genai.NewContentFromText(systemPrompt, genai.RoleUser),
		Tools:             tools.Definitions(),
	}
}

func (a *Agent) RunTurn(ctx context.Context, history []*genai.Content, input string) []*genai.Content {
	turnCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSig()

	workHistory := append(slices.Clone(history), genai.NewContentFromText(input, genai.RoleUser))
	genConfig := a.generateConfig()

	for step := 0; step < a.MaxSteps; step++ {
		sp := ui.StartSpinner(a.Out, a.Theme, "Thinking...")
		resp, err := a.Generate(turnCtx, workHistory, genConfig)
		sp.Stop()

		if err != nil {
			if errors.Is(err, context.Canceled) {
				fmt.Fprintln(a.Out, a.Theme.Yellow("Cancelled."))
				return history
			}
			safeErr := ui.SanitizeTerminal(llm.RedactSecret(err, a.APIKey).Error())
			fmt.Fprintf(a.Out, "%s %s\n", a.Theme.Bold(a.Theme.Red("Error:")), safeErr)
			return history
		}

		if modelContent := llm.ResponseContent(resp); modelContent != nil {
			workHistory = append(workHistory, modelContent)
		}

		calls := resp.FunctionCalls()
		if len(calls) == 0 {
			a.Turns++
			reply := strings.TrimSpace(llm.RedactText(resp.Text(), a.APIKey))
			if reply == "" {
				fmt.Fprintf(a.Out, "%s %s\n", a.Theme.Bold(a.Theme.Green("Agent:")), a.Theme.Dim("(empty response)"))
			} else {
				rendered := ui.RenderMarkdown(reply, a.Theme)
				if strings.Contains(rendered, "\n") {
					fmt.Fprintf(a.Out, "%s\n%s\n", a.Theme.Bold(a.Theme.Green("Agent:")), rendered)
				} else {
					fmt.Fprintf(a.Out, "%s %s\n", a.Theme.Bold(a.Theme.Green("Agent:")), rendered)
				}
			}
			return workHistory
		}

		responseParts := make([]*genai.Part, 0, len(calls))
		for _, call := range calls {
			a.ToolCalls++
			result := a.handleToolCall(turnCtx, call)
			if turnCtx.Err() != nil {
				fmt.Fprintln(a.Out, a.Theme.Yellow("Cancelled."))
				return history
			}
			result = llm.RedactText(result, a.APIKey)
			responseParts = append(responseParts, &genai.Part{
				FunctionResponse: &genai.FunctionResponse{
					ID:       call.ID,
					Name:     call.Name,
					Response: map[string]any{"output": result},
				},
			})
		}
		workHistory = append(workHistory, genai.NewContentFromParts(responseParts, genai.RoleUser))
	}

	a.Turns++
	fmt.Fprintln(a.Out, a.Theme.Yellow("stopped: step limit reached"))
	workHistory = append(workHistory, genai.NewContentFromText("stopped: step limit reached", genai.RoleModel))
	return workHistory
}

func (a *Agent) CompactHistory(ctx context.Context, history []*genai.Content) ([]*genai.Content, error) {
	compactCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSig()

	reqHistory := append(slices.Clone(history), genai.NewContentFromText(compactPrompt, genai.RoleUser))
	sp := ui.StartSpinner(a.Out, a.Theme, "Compacting...")
	resp, err := a.Generate(compactCtx, reqHistory, nil)
	sp.Stop()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return history, context.Canceled
		}
		return history, llm.RedactSecret(err, a.APIKey)
	}
	summary := strings.TrimSpace(llm.RedactText(resp.Text(), a.APIKey))
	if summary == "" {
		return history, fmt.Errorf("empty compaction summary")
	}
	compacted := []*genai.Content{
		genai.NewContentFromText("Previous conversation summary:", genai.RoleUser),
		genai.NewContentFromText(summary, genai.RoleModel),
	}
	return compacted, nil
}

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

func (a *Agent) handleToolCall(ctx context.Context, call *genai.FunctionCall) string {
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
		start := time.Now()
		res, err := tools.ReadFile(a.Workdir, path)
		return a.logToolResult(a.Theme.Cyan("●"), fmt.Sprintf("%s %q", a.Theme.Bold("read_file"), ui.SanitizeInline(path)), res, err, time.Since(start))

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
			return tools.WriteFileChecked(a.Workdir, path, content, snap)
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
			return tools.EditFileChecked(a.Workdir, path, oldText, newText, snap)
		})

	case "run_command":
		command, ok := requiredStringArg(call.Args, "command")
		if !ok {
			return "ERROR: missing or invalid command argument"
		}
		label := a.Theme.Bold("run_command")
		proposal, propErr := tools.FormatCommandProposal(command, a.Theme)
		return a.runApprovalTool(label, proposal, propErr, func() (string, error) {
			sp := ui.StartSpinner(a.Out, a.Theme, "Running command...")
			res, err := tools.RunCommand(ctx, a.Workdir, command)
			sp.Stop()
			return res, err
		})

	default:
		fmt.Fprintf(a.Out, "%s %s %s\n", a.Theme.Red("✖"), ui.SanitizeInline(call.Name), a.Theme.Red("· unknown tool"))
		return fmt.Sprintf("ERROR: unknown tool %q", call.Name)
	}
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

func EstimateHistoryTokens(history []*genai.Content) int {
	chars := 0
	for _, msg := range history {
		if msg == nil {
			continue
		}
		for _, part := range msg.Parts {
			if part == nil {
				continue
			}
			chars += len(part.Text)
			if part.FunctionCall != nil {
				chars += len(part.FunctionCall.Name)
				for k, v := range part.FunctionCall.Args {
					chars += len(k) + len(fmt.Sprint(v))
				}
			}
			if part.FunctionResponse != nil {
				chars += len(part.FunctionResponse.Name)
				for k, v := range part.FunctionResponse.Response {
					chars += len(k) + len(fmt.Sprint(v))
				}
			}
		}
	}
	return chars / 4
}
