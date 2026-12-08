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
	"github.com/lazzerex/lazzerex-harness-agent/internal/sandbox"
	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"github.com/lazzerex/lazzerex-harness-agent/internal/trace"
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
	Trace            *trace.Recorder
	Events           EventSink
	traceWarned      bool
	workspaceContext string
	workspaceLoaded  bool
}

func (a *Agent) getSink() EventSink {
	if a.Events != nil {
		return a.Events
	}
	return newPlainSink(a.Reader, a.Out, a.Theme)
}

func (a *Agent) ensureSink() (EventSink, func()) {
	if a.Events != nil {
		return a.Events, func() {}
	}
	s := newPlainSink(a.Reader, a.Out, a.Theme)
	a.Events = s
	return s, func() {
		s.stopSpinner()
		a.Events = nil
	}
}

func (a *Agent) recordTrace(ev trace.Event) {
	if a.Trace == nil {
		return
	}
	if err := a.Trace.Record(ev); err != nil && !a.traceWarned {
		a.traceWarned = true
		a.getSink().OnNotice(NoticeWarn, "trace write failed: "+llm.RedactSecret(err, a.APIKey).Error())
	}
}

func (a *Agent) recordCommittedMessages(msgs []llm.Message) {
	if a.Trace == nil {
		return
	}
	for i := range msgs {
		msg := msgs[i]
		a.recordTrace(trace.Event{Type: trace.EventMessage, Message: &msg})
	}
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
	a.getSink().OnNotice(NoticeWarn, fmt.Sprintf("Model rotated: %s -> %s", prevModel, curModel))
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

func (a *Agent) pruneWorkHistory(workHistory []llm.Message) []llm.Message {
	if a.MaxContextTokens <= 0 {
		return workHistory
	}
	curTokens, _ := a.CurrentContextTokens(workHistory)
	if est := EstimateHistoryTokens(workHistory); est > curTokens {
		curTokens = est
	}
	prunedHistory, prunedCount := PruneHistory(workHistory, a.MaxContextTokens, curTokens)
	if prunedCount > 0 {
		a.Usage.PrunedOutputs += prunedCount
		a.getSink().OnNotice(NoticeDim, fmt.Sprintf("pruned %d stale tool outputs to fit context budget", prunedCount))
		return prunedHistory
	}
	return workHistory
}

func (a *Agent) streamStep(ctx context.Context, req llm.GenerateRequest) (*llm.Response, bool, error) {
	sink := a.getSink()
	prevModel := a.ActiveModel()
	rotationNotified := false
	notifyOnce := func() {
		if rotationNotified {
			return
		}
		rotationNotified = true
		a.notifyModelRotation(prevModel)
	}

	sink.OnStatus("Thinking…")
	redactor := &streamRedactor{
		secret: a.APIKey,
		onFirst: func() {
			notifyOnce()
		},
		onChunk: func(chunk string) {
			sink.OnTextDelta(chunk)
		},
	}

	callStart := time.Now()
	resp, err := a.Provider.GenerateStream(ctx, req, func(ev llm.StreamEvent) {
		if ev.TextDelta != "" {
			redactor.Write(ev.TextDelta)
		}
	})
	callDur := time.Since(callStart)

	if err != nil {
		a.recordTrace(trace.Event{
			Type:       trace.EventLLMCall,
			Model:      a.ActiveModel(),
			DurationMS: callDur.Milliseconds(),
			Error:      llm.RedactSecret(err, a.APIKey).Error(),
		})
		sink.OnTextEnd()
		notifyOnce()
		return nil, redactor.started, err
	}

	redactor.Flush()
	sink.OnTextEnd()
	notifyOnce()
	if resp != nil {
		u := resp.Usage
		a.recordTrace(trace.Event{
			Type:       trace.EventLLMCall,
			Model:      a.ActiveModel(),
			DurationMS: callDur.Milliseconds(),
			Usage:      &u,
		})
		a.Usage.Record(resp.Usage)
	}
	return resp, redactor.started, nil
}

func (a *Agent) executeToolCalls(ctx context.Context, calls []llm.ToolCall) (llm.Message, bool) {
	sink := a.getSink()
	responseParts := make([]llm.Part, 0, len(calls))
	for _, call := range calls {
		a.ToolCalls++
		result := a.handleToolCall(ctx, call)
		if ctx.Err() != nil {
			sink.OnCancelled()
			return llm.Message{}, false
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
	return llm.Message{Role: llm.RoleUser, Parts: responseParts}, true
}

func (a *Agent) RunTurn(ctx context.Context, history []llm.Message, input string) []llm.Message {
	sink, cleanup := a.ensureSink()
	defer cleanup()

	turnCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSig()

	workHistory := append(slices.Clone(history), llm.NewTextMessage(llm.RoleUser, input))

	for step := 0; step < a.MaxSteps; step++ {
		workHistory = a.pruneWorkHistory(workHistory)
		resp, streamed, err := a.streamStep(turnCtx, a.buildGenerateRequest(workHistory))
		if err != nil {
			if errors.Is(err, context.Canceled) || turnCtx.Err() != nil {
				sink.OnCancelled()
				return history
			}
			sink.OnError(llm.RedactSecret(err, a.APIKey))
			return history
		}
		if resp != nil && len(resp.Message.Parts) > 0 {
			workHistory = append(workHistory, resp.Message)
		}

		calls := resp.ToolCalls()
		if len(calls) == 0 {
			a.Turns++
			if !streamed {
				reply := strings.TrimSpace(llm.RedactText(resp.Text(), a.APIKey))
				sink.OnTextFallback(reply, reply == "")
			}
			a.recordCommittedMessages(workHistory[len(history):])
			return workHistory
		}

		toolMsg, ok := a.executeToolCalls(turnCtx, calls)
		if !ok {
			return history
		}
		workHistory = append(workHistory, toolMsg)
	}

	a.Turns++
	sink.OnNotice(NoticeWarn, "stopped: step limit reached")
	workHistory = append(workHistory, llm.NewTextMessage(llm.RoleModel, "stopped: step limit reached"))
	a.recordCommittedMessages(workHistory[len(history):])
	return workHistory
}

func (a *Agent) CompactHistory(ctx context.Context, history []llm.Message) ([]llm.Message, error) {
	sink, cleanup := a.ensureSink()
	defer cleanup()

	compactCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSig()

	reqHistory := append(slices.Clone(history), llm.NewTextMessage(llm.RoleUser, compactPrompt))
	prevModel := a.ActiveModel()
	sink.OnStatus("Compacting…")
	callStart := time.Now()
	resp, err := a.Provider.Generate(compactCtx, llm.GenerateRequest{Messages: reqHistory})
	callDur := time.Since(callStart)
	sink.OnStatus("")
	a.notifyModelRotation(prevModel)
	if err != nil {
		a.recordTrace(trace.Event{
			Type:       trace.EventLLMCall,
			Model:      a.ActiveModel(),
			DurationMS: callDur.Milliseconds(),
			Error:      llm.RedactSecret(err, a.APIKey).Error(),
		})
		if errors.Is(err, context.Canceled) || compactCtx.Err() != nil {
			return history, context.Canceled
		}
		return history, llm.RedactSecret(err, a.APIKey)
	}
	u := resp.Usage
	a.recordTrace(trace.Event{
		Type:       trace.EventLLMCall,
		Model:      a.ActiveModel(),
		DurationMS: callDur.Milliseconds(),
		Usage:      &u,
	})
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
	a.recordTrace(trace.Event{Type: trace.EventCompact, History: compacted})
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
