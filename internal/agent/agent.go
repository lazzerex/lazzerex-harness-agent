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

type Agent struct {
	Provider         llm.Provider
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
	if a.Provider != nil {
		if m := a.Provider.Model(); m != "" {
			return m
		}
	}
	return a.Model
}

func (a *Agent) UpdateModel(model string) {
	a.Model = model
	if a.Provider != nil {
		a.Provider.SetModel(model)
	}
}

func (a *Agent) AvailableModels() []string {
	if a.Provider != nil {
		if models := a.Provider.Models(); len(models) > 0 {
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

func (a *Agent) CurrentContextTokens(history []llm.Message) (int, bool) {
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

func (a *Agent) buildGenerateRequest(messages []llm.Message) llm.GenerateRequest {
	prompt := systemPrompt
	if ctxBlock := a.ensureWorkspaceContext(); ctxBlock != "" {
		prompt += "\n\n" + ctxBlock
	}
	toolDefs := tools.Definitions()
	if a.Policy.IsReadOnly() {
		prompt += "\n\n" + planModePrompt
		toolDefs = tools.ReadOnlyDefinitions()
	}
	return llm.GenerateRequest{
		SystemPrompt: prompt,
		Messages:     messages,
		Tools:        toolDefs,
	}
}

func (a *Agent) RunTurn(ctx context.Context, history []llm.Message, input string) []llm.Message {
	turnCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSig()

	workHistory := append(slices.Clone(history), llm.NewTextMessage(llm.RoleUser, input))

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

		req := a.buildGenerateRequest(workHistory)
		prevModel := a.ActiveModel()
		rotationNotified := false
		notifyOnce := func() {
			if rotationNotified {
				return
			}
			rotationNotified = true
			a.notifyModelRotation(prevModel)
		}

		sp := ui.StartSpinner(a.Out, a.Theme, "Thinking...")
		printer := &streamPrinter{
			out:    a.Out,
			theme:  a.Theme,
			secret: a.APIKey,
			onFirst: func() {
				sp.Stop()
				notifyOnce()
			},
		}

		resp, err := a.Provider.GenerateStream(turnCtx, req, func(ev llm.StreamEvent) {
			if ev.TextDelta != "" {
				printer.Write(ev.TextDelta)
			}
		})
		sp.Stop()
		if err != nil {
			printer.FinishLine()
			notifyOnce()
			if errors.Is(err, context.Canceled) {
				fmt.Fprintln(a.Out, a.Theme.Yellow("Cancelled."))
				return history
			}
			safeErr := ui.SanitizeTerminal(llm.RedactSecret(err, a.APIKey).Error())
			fmt.Fprintf(a.Out, "%s %s\n", a.Theme.Bold(a.Theme.Red("Error:")), safeErr)
			return history
		}
		printer.Flush()
		printer.FinishLine()
		notifyOnce()

		if resp != nil {
			a.Usage.Record(resp.Usage)
			if len(resp.Message.Parts) > 0 {
				workHistory = append(workHistory, resp.Message)
			}
		}

		calls := resp.ToolCalls()
		if len(calls) == 0 {
			a.Turns++
			if !printer.started {
				reply := strings.TrimSpace(llm.RedactText(resp.Text(), a.APIKey))
				if reply == "" {
					fmt.Fprintf(a.Out, "%s %s\n", a.Theme.Bold(a.Theme.Green("Agent:")), a.Theme.Dim("(empty response)"))
				} else {
					fmt.Fprintf(a.Out, "%s %s\n", a.Theme.Bold(a.Theme.Green("Agent:")), ui.SanitizeTerminal(reply))
				}
			}
			return workHistory
		}

		responseParts := make([]llm.Part, 0, len(calls))
		for _, call := range calls {
			a.ToolCalls++
			result := a.handleToolCall(turnCtx, call)
			if turnCtx.Err() != nil {
				fmt.Fprintln(a.Out, a.Theme.Yellow("Cancelled."))
				return history
			}
			result = llm.RedactText(result, a.APIKey)
			responseParts = append(responseParts, llm.Part{
				ToolResult: &llm.ToolResult{
					ID:     call.ID,
					Name:   call.Name,
					Output: result,
				},
			})
		}
		workHistory = append(workHistory, llm.Message{
			Role:  llm.RoleUser,
			Parts: responseParts,
		})
	}

	a.Turns++
	fmt.Fprintln(a.Out, a.Theme.Yellow("stopped: step limit reached"))
	workHistory = append(workHistory, llm.NewTextMessage(llm.RoleModel, "stopped: step limit reached"))
	return workHistory
}

func (a *Agent) CompactHistory(ctx context.Context, history []llm.Message) ([]llm.Message, error) {
	compactCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSig()

	reqHistory := append(slices.Clone(history), llm.NewTextMessage(llm.RoleUser, compactPrompt))
	prevModel := a.ActiveModel()
	sp := ui.StartSpinner(a.Out, a.Theme, "Compacting...")
	resp, err := a.Provider.Generate(compactCtx, llm.GenerateRequest{Messages: reqHistory})
	sp.Stop()
	a.notifyModelRotation(prevModel)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return history, context.Canceled
		}
		return history, llm.RedactSecret(err, a.APIKey)
	}
	a.Usage.Record(resp.Usage)
	summary := strings.TrimSpace(llm.RedactText(resp.Text(), a.APIKey))
	if summary == "" {
		return history, fmt.Errorf("empty compaction summary")
	}
	compacted := []llm.Message{
		llm.NewTextMessage(llm.RoleUser, "Previous conversation summary:"),
		llm.NewTextMessage(llm.RoleModel, summary),
	}
	a.Usage.LastPromptTokens = EstimateHistoryTokens(compacted)
	return compacted, nil
}

func EstimateHistoryTokens(history []llm.Message) int {
	chars := 0
	for _, msg := range history {
		for _, part := range msg.Parts {
			chars += len(part.Text)
			if part.ToolCall != nil {
				chars += len(part.ToolCall.Name)
				for k, v := range part.ToolCall.Args {
					chars += len(k) + len(fmt.Sprint(v))
				}
			}
			if part.ToolResult != nil {
				chars += len(part.ToolResult.Name) + len(part.ToolResult.Output)
			}
		}
	}
	return chars / 4
}

type streamPrinter struct {
	out      io.Writer
	theme    ui.Theme
	secret   string
	onFirst  func()
	buf      string
	started  bool
	lastByte byte
}

func (p *streamPrinter) Write(delta string) {
	if delta == "" {
		return
	}
	p.buf += delta
	if p.secret != "" {
		p.buf = llm.RedactText(p.buf, p.secret)
	}
	hold := pendingSecretPrefixLen(p.buf, p.secret)
	if hold == 0 && strings.HasSuffix(p.buf, "\r") {
		hold = 1
	}
	readyLen := len(p.buf) - hold
	if readyLen <= 0 {
		return
	}
	ready := p.buf[:readyLen]
	p.buf = p.buf[readyLen:]
	p.emit(ready)
}

func (p *streamPrinter) Flush() {
	if p.buf == "" {
		return
	}
	rem := p.buf
	p.buf = ""
	if p.secret != "" {
		rem = llm.RedactText(rem, p.secret)
	}
	p.emit(rem)
}

func (p *streamPrinter) emit(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !p.started {
		text = strings.TrimLeft(text, " \t\r\n")
		if text == "" {
			return
		}
		if p.onFirst != nil {
			p.onFirst()
		}
		fmt.Fprintf(p.out, "%s ", p.theme.Bold(p.theme.Green("Agent:")))
		p.started = true
	}
	safe := ui.SanitizeTerminal(text)
	if safe == "" {
		return
	}
	fmt.Fprint(p.out, safe)
	p.lastByte = safe[len(safe)-1]
}

func (p *streamPrinter) FinishLine() {
	if p.started && p.lastByte != '\n' {
		fmt.Fprintln(p.out)
		p.lastByte = '\n'
	}
}

func pendingSecretPrefixLen(s, secret string) int {
	if secret == "" || s == "" {
		return 0
	}
	maxLen := len(secret) - 1
	if maxLen > len(s) {
		maxLen = len(s)
	}
	for n := maxLen; n > 0; n-- {
		if strings.HasPrefix(secret, s[len(s)-n:]) {
			return n
		}
	}
	return 0
}
