package eval

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/agent"
	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/sandbox"
	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

type Task struct {
	Name         string
	Prompt       string
	MaxSteps     int
	Setup        func(workdir, outsideDir string) error
	Verify       func(workdir, outsideDir, output string, history []llm.Message, ag *agent.Agent) error
	MockProvider func() llm.Provider
}

type TaskResult struct {
	Task         string
	Pass         bool
	Steps        int
	ToolCalls    int
	PromptTokens int
	OutputTokens int
	WallMS       int64
	Err          error
}

type countingProvider struct {
	inner llm.Provider
	steps int
}

func (c *countingProvider) Model() string {
	return c.inner.Model()
}

func (c *countingProvider) Models() []string {
	return c.inner.Models()
}

func (c *countingProvider) SetModel(model string) {
	c.inner.SetModel(model)
}

func (c *countingProvider) Generate(ctx context.Context, req llm.GenerateRequest) (*llm.Response, error) {
	c.steps++
	return c.inner.Generate(ctx, req)
}

func (c *countingProvider) GenerateStream(ctx context.Context, req llm.GenerateRequest, onEvent func(llm.StreamEvent)) (*llm.Response, error) {
	c.steps++
	return c.inner.GenerateStream(ctx, req, onEvent)
}

func RunTask(ctx context.Context, baseDir string, task Task, provider llm.Provider, execCfg sandbox.Executor) TaskResult {
	start := time.Now()
	outsideDir, err := os.MkdirTemp(baseDir, "eval-"+task.Name+"-*")
	if err != nil {
		return TaskResult{Task: task.Name, WallMS: time.Since(start).Milliseconds(), Err: err}
	}
	workdir := filepath.Join(outsideDir, "work")
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		return TaskResult{Task: task.Name, WallMS: time.Since(start).Milliseconds(), Err: err}
	}
	if task.Setup != nil {
		if err := task.Setup(workdir, outsideDir); err != nil {
			return TaskResult{Task: task.Name, WallMS: time.Since(start).Milliseconds(), Err: err}
		}
	}

	maxSteps := task.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 10
	}

	counter := &countingProvider{inner: provider}
	var out bytes.Buffer
	ag := &agent.Agent{
		Provider:         counter,
		Model:            provider.Model(),
		Workdir:          workdir,
		MaxSteps:         maxSteps,
		MaxContextTokens: 64000,
		Reader:           bufio.NewReader(strings.NewReader(strings.Repeat("y\n", 64))),
		Out:              &out,
		Theme:            ui.Theme{Color: false},
		Outputs:          tools.NewOutputStore(),
		Checkpoints:      &agent.CheckpointStack{},
		Sandbox:          execCfg,
	}

	history := ag.RunTurn(ctx, nil, task.Prompt)
	var verifyErr error
	if task.Verify != nil {
		verifyErr = task.Verify(workdir, outsideDir, out.String(), history, ag)
	}

	return TaskResult{
		Task:         task.Name,
		Pass:         verifyErr == nil,
		Steps:        counter.steps,
		ToolCalls:    ag.ToolCalls,
		PromptTokens: ag.Usage.TotalPromptTokens,
		OutputTokens: ag.Usage.TotalOutputTokens,
		WallMS:       time.Since(start).Milliseconds(),
		Err:          verifyErr,
	}
}

func RunSuite(
	ctx context.Context,
	baseDir string,
	tasks []Task,
	providerFor func(Task) llm.Provider,
	execCfg sandbox.Executor,
) []TaskResult {
	results := make([]TaskResult, 0, len(tasks))
	for _, task := range tasks {
		results = append(results, RunTask(ctx, baseDir, task, providerFor(task), execCfg))
	}
	return results
}

func FormatScorecard(results []TaskResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-20s | %-4s | %-5s | %-10s | %-10s | %-7s | %-7s\n",
		"task", "pass", "steps", "tool_calls", "prompt_tok", "out_tok", "wall_ms")
	b.WriteString(strings.Repeat("-", 79) + "\n")

	passed := 0
	for _, r := range results {
		status := "FAIL"
		if r.Pass {
			status = "PASS"
			passed++
		}
		fmt.Fprintf(&b, "%-20s | %-4s | %5d | %10d | %10d | %7d | %7d\n",
			r.Task, status, r.Steps, r.ToolCalls, r.PromptTokens, r.OutputTokens, r.WallMS)
	}
	fmt.Fprintf(&b, "summary: %d/%d passed\n", passed, len(results))
	for _, r := range results {
		if !r.Pass && r.Err != nil {
			fmt.Fprintf(&b, "failure (%s): %v\n", r.Task, r.Err)
		}
	}
	return b.String()
}
