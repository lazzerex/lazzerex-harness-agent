package agent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/trace"
)

type mockProvider struct {
	model    string
	models   []string
	generate func(ctx context.Context, req llm.GenerateRequest) (*llm.Response, error)
	stream   func(ctx context.Context, req llm.GenerateRequest, onEvent func(llm.StreamEvent)) (*llm.Response, error)
}

func (m *mockProvider) Model() string {
	return m.model
}

func (m *mockProvider) Models() []string {
	return m.models
}

func (m *mockProvider) SetModel(model string) {
	m.model = model
}

func (m *mockProvider) Generate(ctx context.Context, req llm.GenerateRequest) (*llm.Response, error) {
	return m.generate(ctx, req)
}

func (m *mockProvider) GenerateStream(ctx context.Context, req llm.GenerateRequest, onEvent func(llm.StreamEvent)) (*llm.Response, error) {
	if m.stream != nil {
		return m.stream(ctx, req, onEvent)
	}
	resp, err := m.generate(ctx, req)
	if err != nil {
		return nil, err
	}
	if onEvent != nil {
		if text := resp.Text(); text != "" {
			onEvent(llm.StreamEvent{TextDelta: text})
		}
		onEvent(llm.StreamEvent{Done: true, Response: resp})
	}
	return resp, nil
}

func toolCallResponse(id, name string, args map[string]any) *llm.Response {
	return &llm.Response{
		Message: llm.Message{
			Role: llm.RoleModel,
			Parts: []llm.Part{
				{
					ToolCall: &llm.ToolCall{
						ID:   id,
						Name: name,
						Args: args,
					},
				},
			},
		},
	}
}

func textResponse(text string) *llm.Response {
	return &llm.Response{
		Message: llm.NewTextMessage(llm.RoleModel, text),
	}
}

func lastToolOutput(t *testing.T, history []llm.Message) (string, string) {
	t.Helper()
	if len(history) == 0 {
		t.Fatal("empty history")
	}
	last := history[len(history)-1]
	if len(last.Parts) == 0 || last.Parts[0].ToolResult == nil {
		t.Fatalf("expected ToolResult in last history item, got %+v", last)
	}
	tr := last.Parts[0].ToolResult
	return tr.ID, tr.Output
}

func TestAgentMultiStepFlowWithApprovedWrite(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "main.py"), []byte("print('hi')\n"), 0o644); err != nil {
		t.Fatalf("write sample: %v", err)
	}

	step := 0
	var out bytes.Buffer
	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 10,
		Reader:   bufio.NewReader(strings.NewReader("y\n")),
		Out:      &out,
		Provider: &mockProvider{
			generate: func(_ context.Context, req llm.GenerateRequest) (*llm.Response, error) {
				if len(req.Tools) != 8 {
					t.Fatalf("expected 8 tool declarations in request, got %d", len(req.Tools))
				}
				step++
				switch step {
				case 1:
					return toolCallResponse("c1", "list_dir", map[string]any{}), nil
				case 2:
					id, res := lastToolOutput(t, req.Messages)
					if id != "c1" || !strings.Contains(res, "main.py") {
						t.Fatalf("unexpected list_dir result: id=%q out=%q", id, res)
					}
					return toolCallResponse("c2", "read_file", map[string]any{"path": "main.py"}), nil
				case 3:
					id, res := lastToolOutput(t, req.Messages)
					if id != "c2" || !strings.Contains(res, "print('hi')") {
						t.Fatalf("unexpected read_file result: id=%q out=%q", id, res)
					}
					return toolCallResponse("c3", "write_file", map[string]any{"path": "README.md", "content": "# Demo\n"}), nil
				default:
					id, res := lastToolOutput(t, req.Messages)
					if id != "c3" || !strings.Contains(res, "Wrote") {
						t.Fatalf("unexpected write_file result: id=%q out=%q", id, res)
					}
					return textResponse("Created README.md."), nil
				}
			},
		},
	}

	history := ag.RunTurn(context.Background(), nil, "read dir and write README")
	if len(history) == 0 {
		t.Fatal("expected non-empty history")
	}
	data, err := os.ReadFile(filepath.Join(workdir, "README.md"))
	if err != nil || string(data) != "# Demo\n" {
		t.Fatalf("README.md = (%q, %v), want # Demo\\n", string(data), err)
	}
	logged := out.String()
	for _, want := range []string{`● list_dir "."`, `● read_file "main.py"`, `Proposal: write_file "README.md"`, `✔ write_file "README.md"`, `● Created README.md.`} {
		if !strings.Contains(logged, want) {
			t.Fatalf("output missing %q:\n%s", want, logged)
		}
	}
}

func TestAgentSearchAndEditFileFlow(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "main.py"), []byte("name = 'old'\n"), 0o644); err != nil {
		t.Fatalf("write sample: %v", err)
	}

	step := 0
	var out bytes.Buffer
	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 10,
		Reader:   bufio.NewReader(strings.NewReader("y\n")),
		Out:      &out,
		Provider: &mockProvider{
			generate: func(_ context.Context, req llm.GenerateRequest) (*llm.Response, error) {
				step++
				switch step {
				case 1:
					return toolCallResponse("s1", "search_files", map[string]any{"query": "old"}), nil
				case 2:
					id, res := lastToolOutput(t, req.Messages)
					if id != "s1" || !strings.Contains(res, "main.py:1:") {
						t.Fatalf("unexpected search_files result: id=%q out=%q", id, res)
					}
					return toolCallResponse("e1", "edit_file", map[string]any{"path": "main.py", "old_text": "'old'", "new_text": "'new'"}), nil
				default:
					id, res := lastToolOutput(t, req.Messages)
					if id != "e1" || !strings.Contains(res, "Edited main.py") {
						t.Fatalf("unexpected edit_file result: id=%q out=%q", id, res)
					}
					return textResponse("Updated main.py."), nil
				}
			},
		},
	}

	ag.RunTurn(context.Background(), nil, "replace old with new")
	data, err := os.ReadFile(filepath.Join(workdir, "main.py"))
	if err != nil || string(data) != "name = 'new'\n" {
		t.Fatalf("main.py = (%q, %v)", string(data), err)
	}
	if !strings.Contains(out.String(), "- name = 'old'") || !strings.Contains(out.String(), "+ name = 'new'") {
		t.Fatalf("expected diff preview in output:\n%s", out.String())
	}
}

func TestAgentDeniedWriteAndCommandDoNotExecute(t *testing.T) {
	workdir := t.TempDir()
	var seenWriteResult, seenCmdResult string

	step := 0
	var out bytes.Buffer
	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 10,
		Reader:   bufio.NewReader(strings.NewReader("n\n\n")),
		Out:      &out,
		Provider: &mockProvider{
			generate: func(_ context.Context, req llm.GenerateRequest) (*llm.Response, error) {
				step++
				switch step {
				case 1:
					return toolCallResponse("w1", "write_file", map[string]any{"path": "nope.txt", "content": "bad"}), nil
				case 2:
					_, seenWriteResult = lastToolOutput(t, req.Messages)
					return toolCallResponse("r1", "run_command", map[string]any{"command": "touch ran.txt"}), nil
				default:
					_, seenCmdResult = lastToolOutput(t, req.Messages)
					return textResponse("Both actions were denied."), nil
				}
			},
		},
	}

	ag.RunTurn(context.Background(), nil, "write and run")

	if seenWriteResult != DeniedToolResult {
		t.Fatalf("write result = %q, want %q", seenWriteResult, DeniedToolResult)
	}
	if seenCmdResult != DeniedToolResult {
		t.Fatalf("command result = %q, want %q", seenCmdResult, DeniedToolResult)
	}
	if _, err := os.Stat(filepath.Join(workdir, "nope.txt")); !os.IsNotExist(err) {
		t.Fatal("denied write_file must not create file")
	}
	if _, err := os.Stat(filepath.Join(workdir, "ran.txt")); !os.IsNotExist(err) {
		t.Fatal("denied run_command must not execute")
	}
}

func TestAgentBlocksPathAttackBeforeApproval(t *testing.T) {
	workdir := t.TempDir()
	var seenResult string

	step := 0
	var out bytes.Buffer
	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 5,
		Reader:   bufio.NewReader(strings.NewReader("y\n")),
		Out:      &out,
		Provider: &mockProvider{
			generate: func(_ context.Context, req llm.GenerateRequest) (*llm.Response, error) {
				step++
				if step == 1 {
					return toolCallResponse("e1", "write_file", map[string]any{"path": "../escape.txt", "content": "pwn"}), nil
				}
				_, seenResult = lastToolOutput(t, req.Messages)
				return textResponse("Cannot write outside workspace."), nil
			},
		},
	}

	ag.RunTurn(context.Background(), nil, "write outside")

	if !strings.HasPrefix(seenResult, "ERROR:") {
		t.Fatalf("expected ERROR prefix, got %q", seenResult)
	}
	if strings.Contains(out.String(), "Allow? [y/N]:") {
		t.Fatalf("blocked path attack must not prompt for approval:\n%s", out.String())
	}
}

func TestAgentMaxStepsExhausted(t *testing.T) {
	workdir := t.TempDir()
	calls := 0
	var out bytes.Buffer
	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 2,
		Reader:   bufio.NewReader(strings.NewReader("")),
		Out:      &out,
		Provider: &mockProvider{
			generate: func(_ context.Context, _ llm.GenerateRequest) (*llm.Response, error) {
				calls++
				return toolCallResponse("loop", "list_dir", map[string]any{"path": "."}), nil
			},
		},
	}

	ag.RunTurn(context.Background(), nil, "loop forever")

	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	if !strings.Contains(out.String(), "stopped: step limit reached") {
		t.Fatalf("expected step limit message, got:\n%s", out.String())
	}
}

func TestAgentAPIErrorDoesNotExitAndRedactsKey(t *testing.T) {
	secret := "test-secret-api-key-999"
	workdir := t.TempDir()
	calls := 0
	var out bytes.Buffer

	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 5,
		APIKey:   secret,
		Provider: &mockProvider{
			generate: func(_ context.Context, _ llm.GenerateRequest) (*llm.Response, error) {
				calls++
				if calls == 1 {
					return nil, errors.New("upstream failed with key=" + secret)
				}
				return textResponse("Recovered without leaking " + secret), nil
			},
		},
	}

	in := strings.NewReader("first\nsecond\n/exit\n")
	if err := RunChatLoop(context.Background(), ag, in, &out); err != nil {
		t.Fatalf("RunChatLoop error: %v", err)
	}
	logged := out.String()
	if strings.Contains(logged, secret) {
		t.Fatalf("API key leaked in terminal output:\n%s", logged)
	}
	if !strings.Contains(logged, "Error:") || !strings.Contains(logged, "● Recovered without leaking [REDACTED]") {
		t.Fatalf("expected recovery after API error:\n%s", logged)
	}
}

func TestAgentStreamingDeltasSplitSecretAndMidStreamCancel(t *testing.T) {
	secret := "AIzaSecretKey987"
	workdir := t.TempDir()
	turn := 0
	var out bytes.Buffer

	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 5,
		APIKey:   secret,
		Out:      &out,
		Provider: &mockProvider{
			stream: func(_ context.Context, _ llm.GenerateRequest, onEvent func(llm.StreamEvent)) (*llm.Response, error) {
				turn++
				switch turn {
				case 1:
					deltas := []string{"  \n", "Hello ", "token AIzaSe", "cretKey987 ", "\x1b[31mred\x1b[0m"}
					for _, d := range deltas {
						onEvent(llm.StreamEvent{TextDelta: d})
					}
					resp := textResponse(strings.Join(deltas, ""))
					onEvent(llm.StreamEvent{Done: true, Response: resp})
					return resp, nil
				case 2:
					onEvent(llm.StreamEvent{TextDelta: "Partial text AIzaSe"})
					return nil, context.Canceled
				default:
					onEvent(llm.StreamEvent{TextDelta: "   \n\t "})
					resp := textResponse("   \n\t ")
					onEvent(llm.StreamEvent{Done: true, Response: resp})
					return resp, nil
				}
			},
		},
	}

	h1 := ag.RunTurn(context.Background(), nil, "stream one")
	if len(h1) != 2 {
		t.Fatalf("history len after turn 1 = %d, want 2", len(h1))
	}

	h2 := ag.RunTurn(context.Background(), h1, "cancel mid stream")
	if len(h2) != len(h1) {
		t.Fatalf("cancelled turn mutated history: got %d, want %d", len(h2), len(h1))
	}

	_ = ag.RunTurn(context.Background(), h2, "empty reply")

	logged := out.String()
	if strings.Contains(logged, secret) || strings.Contains(logged, "AIzaSe") {
		t.Fatalf("secret or held prefix leaked in stream output:\n%s", logged)
	}
	if strings.Contains(logged, "\x1b[31m") {
		t.Fatalf("raw ANSI escape leaked in stream output:\n%s", logged)
	}
	for _, want := range []string{
		"● Hello token [REDACTED] \\x1b[31mred\\x1b[0m\n",
		"● Partial text \nCancelled.\n",
		"● (empty response)\n",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("output missing %q:\n%q", want, logged)
		}
	}
}

func TestStreamPrinterWordWrapAndHyphenatedForcedBreak(t *testing.T) {
	var buf bytes.Buffer
	p := &streamPrinter{
		out:      &buf,
		maxWidth: 12,
	}
	input := "see project superlongwordname ok"
	for _, r := range input {
		p.Write(string(r))
	}
	p.Flush()
	p.FinishLine()

	want := "● see\nproject\nsuperlongwo-\nrdname ok\n"
	if buf.String() != want {
		t.Fatalf("stream wrap = %q, want %q", buf.String(), want)
	}
}

func TestSlashCommandsInChatLoop(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "demo.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatalf("write demo: %v", err)
	}

	prov := &mockProvider{model: "model-a"}
	calls := 0
	prov.generate = func(_ context.Context, req llm.GenerateRequest) (*llm.Response, error) {
		calls++
		if len(req.Tools) == 0 && req.SystemPrompt == "" {
			return textResponse("- user greeted\n- demo.txt present"), nil
		}
		return textResponse("Hello!"), nil
	}

	var out bytes.Buffer
	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 15,
		Model:    "model-a",
		Provider: prov,
	}

	script := strings.Join([]string{
		"/help",
		"/model",
		"/model model-b",
		"/tree",
		"hello",
		"/status",
		"/compact",
		"/compct",
		"/unknown",
		"/clear",
		"/quit",
	}, "\n") + "\n"

	if err := RunChatLoop(context.Background(), ag, strings.NewReader(script), &out); err != nil {
		t.Fatalf("RunChatLoop: %v", err)
	}
	logged := out.String()
	for _, want := range []string{
		"Commands:",
		"Current model: model-a",
		"Model switched to: model-b",
		"demo.txt",
		"model: model-b",
		"turns: 1",
		"Compacted history: 2 -> 2 messages.",
		"Did you mean /compact?",
		`Unknown command "/unknown"`,
		"Conversation history cleared.",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("output missing %q:\n%s", want, logged)
		}
	}
	if prov.model != "model-b" {
		t.Fatalf("model = %q, want model-b", prov.model)
	}
	if calls != 2 {
		t.Fatalf("generate calls = %d, want 2 (chat + compact)", calls)
	}
}

func TestAgentCancelledTurnPrintsCancelledAndRecovers(t *testing.T) {
	workdir := t.TempDir()
	calls := 0
	var out bytes.Buffer

	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 5,
		Provider: &mockProvider{
			generate: func(_ context.Context, _ llm.GenerateRequest) (*llm.Response, error) {
				calls++
				if calls == 1 {
					return nil, context.Canceled
				}
				return textResponse("Back online."), nil
			},
		},
	}

	in := strings.NewReader("first\nsecond\n/exit\n")
	if err := RunChatLoop(context.Background(), ag, in, &out); err != nil {
		t.Fatalf("RunChatLoop: %v", err)
	}
	logged := out.String()
	if !strings.Contains(logged, "Cancelled.") || !strings.Contains(logged, "● Back online.") {
		t.Fatalf("expected cancellation and recovery:\n%s", logged)
	}
}

func TestRunChatLoopResetAndExit(t *testing.T) {
	in := strings.NewReader("\n/reset\n/exit\n")
	var out bytes.Buffer

	if err := RunChatLoop(context.Background(), nil, in, &out); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out.String(), "Conversation history cleared.") {
		t.Fatalf("expected reset confirmation, got %q", out.String())
	}
}

func TestAgentReadFileRangeGlobAndWorkspaceContext(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "AGENTS.md"), []byte("Always run tests.\n"), 0o644); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workdir, "code.py"), []byte("a = 1\nb = 2\nc = 3\n"), 0o644); err != nil {
		t.Fatalf("write code.py: %v", err)
	}

	step := 0
	var seenSys string
	var out bytes.Buffer
	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 6,
		Reader:   bufio.NewReader(strings.NewReader("")),
		Out:      &out,
		Provider: &mockProvider{
			generate: func(_ context.Context, req llm.GenerateRequest) (*llm.Response, error) {
				step++
				if step == 1 {
					seenSys = req.SystemPrompt
					return toolCallResponse("g1", "glob_files", map[string]any{"pattern": "*.py"}), nil
				}
				if step == 2 {
					_, res := lastToolOutput(t, req.Messages)
					if res != "code.py" {
						t.Fatalf("glob_files output = %q, want code.py", res)
					}
					return toolCallResponse("r1", "read_file", map[string]any{"path": "code.py", "start_line": float64(2), "end_line": float64(3)}), nil
				}
				_, res := lastToolOutput(t, req.Messages)
				if res != "2: b = 2\n3: c = 3" {
					t.Fatalf("sliced read_file output = %q", res)
				}
				resp := textResponse("Inspected lines 2-3.")
				resp.Usage = llm.Usage{
					PromptTokens: 150,
					OutputTokens: 25,
					TotalTokens:  175,
				}
				return resp, nil
			},
		},
	}

	history := ag.RunTurn(context.Background(), nil, "find and read python file")
	if !strings.Contains(seenSys, "Always run tests.") || !strings.Contains(seenSys, "code.py") {
		t.Fatalf("system prompt missing workspace context:\n%s", seenSys)
	}
	tokens, exact := ag.CurrentContextTokens(history)
	if !exact || tokens != 150 {
		t.Fatalf("CurrentContextTokens = (%d, %v), want (150, true)", tokens, exact)
	}
}

func TestPruneHistoryStubsOldBulkyToolOutputs(t *testing.T) {
	bigOutput := strings.Repeat("x", 1200)
	history := []llm.Message{
		llm.NewTextMessage(llm.RoleUser, "turn 1"),
		{
			Role: llm.RoleUser,
			Parts: []llm.Part{
				{ToolResult: &llm.ToolResult{Name: "read_file", Output: bigOutput}},
			},
		},
	}
	for i := 0; i < keepRecentMessages; i++ {
		history = append(history, llm.NewTextMessage(llm.RoleModel, "recent"))
	}

	pruned, count := PruneHistory(history, 100, 500)
	if count != 1 {
		t.Fatalf("pruned count = %d, want 1", count)
	}
	got := pruned[1].Parts[0].ToolResult.Output
	if !strings.HasPrefix(got, "[pruned tool output: read_file,") {
		t.Fatalf("expected pruned stub, got %q", got)
	}
	orig := history[1].Parts[0].ToolResult.Output
	if orig != bigOutput {
		t.Fatal("PruneHistory must not mutate input history slice")
	}
}

func TestAgentUndoRevertsEditAndCreation(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "app.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatalf("write app.txt: %v", err)
	}

	step := 0
	var out bytes.Buffer
	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 6,
		Provider: &mockProvider{
			generate: func(_ context.Context, _ llm.GenerateRequest) (*llm.Response, error) {
				step++
				switch step {
				case 1:
					return toolCallResponse("e1", "edit_file", map[string]any{"path": "app.txt", "old_text": "v1", "new_text": "v2"}), nil
				case 2:
					return toolCallResponse("w1", "write_file", map[string]any{"path": "new.txt", "content": "fresh\n"}), nil
				default:
					return textResponse("Done."), nil
				}
			},
		},
	}

	script := "update files\ny\ny\n/undo\n/undo\n/undo\n/exit\n"
	if err := RunChatLoop(context.Background(), ag, strings.NewReader(script), &out); err != nil {
		t.Fatalf("RunChatLoop: %v", err)
	}

	if _, err := os.Stat(filepath.Join(workdir, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("first /undo should remove newly created new.txt")
	}
	data, err := os.ReadFile(filepath.Join(workdir, "app.txt"))
	if err != nil || string(data) != "v1\n" {
		t.Fatalf("second /undo should restore app.txt to v1, got (%q, %v)", string(data), err)
	}
	logged := out.String()
	if !strings.Contains(logged, `Undid creation of "new.txt"`) || !strings.Contains(logged, `Undid edit: "app.txt"`) || !strings.Contains(logged, "nothing to undo") {
		t.Fatalf("unexpected undo output:\n%s", logged)
	}
}

func TestAgentPlanModeMasksSchemaAndBlocksForcedMutatingCalls(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "note.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write note.txt: %v", err)
	}

	var planToolNames []string
	var askToolCount int
	var seenWriteErr, seenCmdErr string
	step := 0
	var out bytes.Buffer

	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 8,
		Provider: &mockProvider{
			generate: func(_ context.Context, req llm.GenerateRequest) (*llm.Response, error) {
				step++
				switch step {
				case 1:
					for _, decl := range req.Tools {
						planToolNames = append(planToolNames, decl.Name)
					}
					return toolCallResponse("r1", "read_file", map[string]any{"path": "note.txt"}), nil
				case 2:
					return toolCallResponse("w1", "write_file", map[string]any{"path": "blocked.txt", "content": "nope"}), nil
				case 3:
					_, seenWriteErr = lastToolOutput(t, req.Messages)
					return toolCallResponse("c1", "run_command", map[string]any{"command": "touch ran.txt"}), nil
				case 4:
					_, seenCmdErr = lastToolOutput(t, req.Messages)
					return textResponse("Planned safely."), nil
				default:
					askToolCount = len(req.Tools)
					return textResponse("Back in ask mode."), nil
				}
			},
		},
	}

	script := "/mode plan\ninspect and plan\n/mode ask\nready\n/exit\n"
	if err := RunChatLoop(context.Background(), ag, strings.NewReader(script), &out); err != nil {
		t.Fatalf("RunChatLoop: %v", err)
	}

	if len(planToolNames) != 5 {
		t.Fatalf("plan mode tool count = %d (%v), want 5", len(planToolNames), planToolNames)
	}
	for _, forbidden := range []string{"write_file", "edit_file", "run_command"} {
		for _, got := range planToolNames {
			if got == forbidden {
				t.Fatalf("plan mode exposed mutating tool %q", forbidden)
			}
		}
	}
	if !strings.Contains(seenWriteErr, "disabled in plan mode") {
		t.Fatalf("expected plan mode write block, got %q", seenWriteErr)
	}
	if !strings.Contains(seenCmdErr, "disabled in plan mode") {
		t.Fatalf("expected plan mode command block, got %q", seenCmdErr)
	}
	if _, err := os.Stat(filepath.Join(workdir, "blocked.txt")); !os.IsNotExist(err) {
		t.Fatal("plan mode must not allow write_file to create files")
	}
	if _, err := os.Stat(filepath.Join(workdir, "ran.txt")); !os.IsNotExist(err) {
		t.Fatal("plan mode must not allow run_command to execute")
	}
	if askToolCount != 8 {
		t.Fatalf("ask mode tool count = %d, want 8", askToolCount)
	}
	if !strings.Contains(out.String(), "[plan] ") {
		t.Fatalf("expected [plan] badge in output:\n%s", out.String())
	}
}

func TestAgentCommandSessionAllowRulesAndRiskyRejection(t *testing.T) {
	workdir := t.TempDir()
	step := 0
	var secondRes, chainedRes, riskyRes string
	var out bytes.Buffer

	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 8,
		Reader:   bufio.NewReader(strings.NewReader("a\nn\na\n")),
		Out:      &out,
		Provider: &mockProvider{
			generate: func(_ context.Context, req llm.GenerateRequest) (*llm.Response, error) {
				step++
				switch step {
				case 1:
					return toolCallResponse("c1", "run_command", map[string]any{"command": "echo ok"}), nil
				case 2:
					return toolCallResponse("c2", "run_command", map[string]any{"command": "  echo ok  "}), nil
				case 3:
					_, secondRes = lastToolOutput(t, req.Messages)
					return toolCallResponse("c3", "run_command", map[string]any{"command": "echo ok && touch pwned"}), nil
				case 4:
					_, chainedRes = lastToolOutput(t, req.Messages)
					return toolCallResponse("c4", "run_command", map[string]any{"command": "sudo rm -rf /tmp/never"}), nil
				default:
					_, riskyRes = lastToolOutput(t, req.Messages)
					return textResponse("Done."), nil
				}
			},
		},
	}

	ag.RunTurn(context.Background(), nil, "run commands")

	if !strings.Contains(secondRes, "exit_code: 0") || !strings.Contains(secondRes, "ok") {
		t.Fatalf("expected second exact command to auto-run, got %q", secondRes)
	}
	if chainedRes != DeniedToolResult {
		t.Fatalf("chained command must not match exact allow rule, got %q", chainedRes)
	}
	if riskyRes != DeniedToolResult {
		t.Fatalf("risky command must reject 'a' approval, got %q", riskyRes)
	}
	if _, err := os.Stat(filepath.Join(workdir, "pwned")); !os.IsNotExist(err) {
		t.Fatal("denied chained command must not execute")
	}
	if ag.Policy.AllowedCommandCount() != 1 {
		t.Fatalf("AllowedCommandCount = %d, want 1", ag.Policy.AllowedCommandCount())
	}
	if !strings.Contains(out.String(), "session allow") {
		t.Fatalf("expected session allow indicator in output:\n%s", out.String())
	}
}

func TestSlashModelPickerRotateAndAutoRotationNotice(t *testing.T) {
	workdir := t.TempDir()
	prov := &mockProvider{
		model:  "model-c",
		models: []string{"model-a", "model-b", "model-c", "model-d"},
	}
	prov.generate = func(_ context.Context, _ llm.GenerateRequest) (*llm.Response, error) {
		prov.model = "model-c"
		return textResponse("Handled after rotation."), nil
	}

	var out bytes.Buffer
	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 5,
		Model:    prov.model,
		Provider: prov,
	}

	script := strings.Join([]string{
		"/model",
		"/model 1",
		"/model next",
		"/model 99",
		"/model ../escape",
		"/model bad/path",
		"hello",
		"/exit",
	}, "\n") + "\n"

	if err := RunChatLoop(context.Background(), ag, strings.NewReader(script), &out); err != nil {
		t.Fatalf("RunChatLoop: %v", err)
	}
	logged := out.String()
	for _, want := range []string{
		"1. model-a",
		"4. model-d",
		"Model switched to: model-a",
		"Model switched to: model-b",
		"Usage: /model [1-4|name|next]",
		"invalid model name",
		"Model rotated: model-b -> model-c",
		"● Handled after rotation.",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("output missing %q:\n%s", want, logged)
		}
	}
	if ag.ActiveModel() != "model-c" {
		t.Fatalf("active model = %q, want model-c", ag.ActiveModel())
	}
	rotIdx := strings.Index(logged, "Model rotated: model-b -> model-c")
	agentIdx := strings.Index(logged, "● Handled after rotation.")
	if rotIdx < 0 || agentIdx < 0 || rotIdx > agentIdx {
		t.Fatalf("expected rotation notice before streamed Agent reply:\n%s", logged)
	}
}

func TestSessionsAndResumeRoundTripWithRedaction(t *testing.T) {
	workdir := t.TempDir()
	traceDir := filepath.Join(t.TempDir(), "traces")
	secret := "AIzaTraceSecret456"

	rec1, err := trace.NewRecorder(traceDir, "sess-alpha", "model-a", workdir, secret)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	defer rec1.Close()

	var out1 bytes.Buffer
	ag1 := &Agent{
		Workdir:  workdir,
		MaxSteps: 5,
		Model:    "model-a",
		APIKey:   secret,
		Trace:    rec1,
		Provider: &mockProvider{
			model: "model-a",
			generate: func(_ context.Context, _ llm.GenerateRequest) (*llm.Response, error) {
				resp := textResponse("Saved reply " + secret)
				resp.Usage = llm.Usage{PromptTokens: 40, OutputTokens: 10, TotalTokens: 50}
				return resp, nil
			},
		},
	}

	if err := RunChatLoop(context.Background(), ag1, strings.NewReader("hello "+secret+"\n/sessions\n/exit\n"), &out1); err != nil {
		t.Fatalf("RunChatLoop 1: %v", err)
	}
	if !strings.Contains(out1.String(), "sess-alpha") {
		t.Fatalf("expected sess-alpha in /sessions output:\n%s", out1.String())
	}

	rawTrace, err := os.ReadFile(filepath.Join(traceDir, "sess-alpha.jsonl"))
	if err != nil {
		t.Fatalf("read trace file: %v", err)
	}
	if strings.Contains(string(rawTrace), secret) {
		t.Fatalf("secret leaked in trace file:\n%s", string(rawTrace))
	}

	rec2, err := trace.NewRecorder(traceDir, "sess-beta", "model-a", workdir, secret)
	if err != nil {
		t.Fatalf("NewRecorder 2: %v", err)
	}
	defer rec2.Close()

	var seenHistoryLen int
	var out2 bytes.Buffer
	ag2 := &Agent{
		Workdir:  workdir,
		MaxSteps: 5,
		Model:    "model-a",
		APIKey:   secret,
		Trace:    rec2,
		Provider: &mockProvider{
			model: "model-a",
			generate: func(_ context.Context, req llm.GenerateRequest) (*llm.Response, error) {
				seenHistoryLen = len(req.Messages)
				return textResponse("Continued cleanly."), nil
			},
		},
	}

	script := "/resume ../escape\n/resume sess-alpha\nfollow up\n/exit\n"
	if err := RunChatLoop(context.Background(), ag2, strings.NewReader(script), &out2); err != nil {
		t.Fatalf("RunChatLoop 2: %v", err)
	}
	logged2 := out2.String()
	for _, want := range []string{
		"invalid session ID",
		"Resumed session sess-alpha (2 messages).",
		"● Continued cleanly.",
	} {
		if !strings.Contains(logged2, want) {
			t.Fatalf("output missing %q:\n%s", want, logged2)
		}
	}
	if seenHistoryLen != 3 {
		t.Fatalf("history len sent after /resume = %d, want 3 (2 resumed + 1 follow up)", seenHistoryLen)
	}

	_ = rec2.Close()
	var warnOut bytes.Buffer
	ag2.Out = &warnOut
	ag2.recordTrace(trace.Event{Type: trace.EventHistoryReset})
	ag2.recordTrace(trace.Event{Type: trace.EventHistoryReset})
	if strings.Count(warnOut.String(), "trace write failed:") != 1 {
		t.Fatalf("expected single trace write warning, got %q", warnOut.String())
	}
}

func BenchmarkAgentTurnMockedTools(b *testing.B) {
	root := b.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.py"), []byte("print('hello')\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	var out bytes.Buffer

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		out.Reset()
		step := 0
		ag := &Agent{
			Workdir:  root,
			MaxSteps: 10,
			Reader:   bufio.NewReader(strings.NewReader("")),
			Out:      &out,
			Provider: &mockProvider{
				generate: func(_ context.Context, _ llm.GenerateRequest) (*llm.Response, error) {
					step++
					switch step {
					case 1:
						return toolCallResponse("c1", "list_dir", map[string]any{"path": "."}), nil
					case 2:
						return toolCallResponse("c2", "read_file", map[string]any{"path": "main.py"}), nil
					default:
						return textResponse("Done."), nil
					}
				},
			},
		}
		_ = ag.RunTurn(ctx, nil, "inspect workspace")
	}
}
