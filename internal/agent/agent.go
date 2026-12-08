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

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/sandbox"
	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
	"google.golang.org/genai"
)

const (
	systemPrompt = "You are a coding assistant working inside one fixed working directory. " +
		"Use only the provided tools (list_dir, read_file, glob_files, search_files, read_output, write_file, edit_file, run_command). " +
		"Use glob_files and search_files to locate code, and pass start_line/end_line to read_file for large files. " +
		"Prefer edit_file for small targeted edits to existing files instead of rewriting whole files with write_file. " +
		"Always use relative paths within the working directory. " +
		"Never invent or assume tool results. " +
		"When an action is denied by the user or a tool returns an error, state that plainly."
	planModePrompt   = "Plan mode is active (read-only). Do not attempt file writes, edits, or shell commands; inspect files and propose a clear plan instead."
	compactPrompt    = "Summarize our conversation so far in concise bullet points. Preserve key file paths, code changes, decisions, denials, and pending tasks. Do not call tools."
	DeniedToolResult = "The user denied this action."
	inlineShuntLimit = 6 * 1024
)

type GenerateFunc func(ctx context.Context, history []*genai.Content, config *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error)

type Agent struct {
	Generate         GenerateFunc
	GetModel         func() string
	SetModel         func(string)
	GetModels        func() []string
	Model            string
	Workdir          string
	MaxSteps         int
	MaxContextTokens int
	Reader           *bufio.Reader
	Out              io.Writer
	Theme            ui.Theme
	APIKey           string
	Turns            int
	ToolCalls        int
	Usage            SessionUsage
	Outputs          *tools.OutputStore
	Checkpoints      *CheckpointStack
	Policy           Policy
	Sandbox          sandbox.Executor
	workspaceContext string
	workspaceLoaded  bool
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

func (a *Agent) AvailableModels() []string {
	if a.GetModels != nil {
		if models := a.GetModels(); len(models) > 0 {
			return models
		}
	}
	if active := a.ActiveModel(); active != "" {
		return []string{active}
	}
	return nil
}

func (a *Agent) notifyModelRotation(prevModel string) {
	curModel := a.ActiveModel()
	if curModel == "" || prevModel == "" || curModel == prevModel {
		return
	}
	a.Model = curModel
	if a.Out != nil {
		fmt.Fprintf(a.Out, "%s\n", a.Theme.Yellow(fmt.Sprintf("Model rotated: %s -> %s", prevModel, curModel)))
	}
}

func (a *Agent) CurrentContextTokens(history []*genai.Content) (int, bool) {
	if len(history) == 0 {
		return 0, a.Usage.HasRealUsage
	}
	if a.Usage.HasRealUsage && a.Usage.LastPromptTokens > 0 {
		return a.Usage.LastPromptTokens, true
	}
	return EstimateHistoryTokens(history), false
}

func (a *Agent) ResetWorkspaceContext() {
	a.workspaceContext = ""
	a.workspaceLoaded = false
}

func (a *Agent) ensureWorkspaceContext() string {
	if !a.workspaceLoaded {
		a.workspaceContext = LoadWorkspaceContext(a.Workdir)
		a.workspaceLoaded = true
	}
	return a.workspaceContext
}

func (a *Agent) generateConfig() *genai.GenerateContentConfig {
	prompt := systemPrompt
	if ctxBlock := a.ensureWorkspaceContext(); ctxBlock != "" {
		prompt += "\n\n" + ctxBlock
	}
	toolDefs := tools.Definitions()
	if a.Policy.IsReadOnly() {
		prompt += "\n\n" + planModePrompt
		toolDefs = tools.ReadOnlyDefinitions()
	}
	return &genai.GenerateContentConfig{
		SystemInstruction: genai.NewContentFromText(prompt, genai.RoleUser),
		Tools:             toolDefs,
	}
}

func (a *Agent) RunTurn(ctx context.Context, history []*genai.Content, input string) []*genai.Content {
	turnCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSig()

	workHistory := append(slices.Clone(history), genai.NewContentFromText(input, genai.RoleUser))
	genConfig := a.generateConfig()

	for step := 0; step < a.MaxSteps; step++ {
		if a.MaxContextTokens > 0 {
			curTokens, _ := a.CurrentContextTokens(workHistory)
			if est := EstimateHistoryTokens(workHistory); est > curTokens {
				curTokens = est
			}
			prunedHistory, prunedCount := PruneHistory(workHistory, a.MaxContextTokens, curTokens)
			if prunedCount > 0 {
				workHistory = prunedHistory
				a.Usage.PrunedOutputs += prunedCount
				fmt.Fprintf(a.Out, "%s\n", a.Theme.Dim(fmt.Sprintf("pruned %d stale tool outputs to fit context budget", prunedCount)))
			}
		}

		prevModel := a.ActiveModel()
		sp := ui.StartSpinner(a.Out, a.Theme, "Thinking...")
		resp, err := a.Generate(turnCtx, workHistory, genConfig)
		sp.Stop()
		a.notifyModelRotation(prevModel)

		if err != nil {
			if errors.Is(err, context.Canceled) {
				fmt.Fprintln(a.Out, a.Theme.Yellow("Cancelled."))
				return history
			}
			safeErr := ui.SanitizeTerminal(llm.RedactSecret(err, a.APIKey).Error())
			fmt.Fprintf(a.Out, "%s %s\n", a.Theme.Bold(a.Theme.Red("Error:")), safeErr)
			return history
		}

		a.Usage.Record(llm.ExtractUsage(resp))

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
	prevModel := a.ActiveModel()
	sp := ui.StartSpinner(a.Out, a.Theme, "Compacting...")
	resp, err := a.Generate(compactCtx, reqHistory, nil)
	sp.Stop()
	a.notifyModelRotation(prevModel)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return history, context.Canceled
		}
		return history, llm.RedactSecret(err, a.APIKey)
	}
	a.Usage.Record(llm.ExtractUsage(resp))
	summary := strings.TrimSpace(llm.RedactText(resp.Text(), a.APIKey))
	if summary == "" {
		return history, fmt.Errorf("empty compaction summary")
	}
	compacted := []*genai.Content{
		genai.NewContentFromText("Previous conversation summary:", genai.RoleUser),
		genai.NewContentFromText(summary, genai.RoleModel),
	}
	a.Usage.LastPromptTokens = EstimateHistoryTokens(compacted)
	return compacted, nil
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
