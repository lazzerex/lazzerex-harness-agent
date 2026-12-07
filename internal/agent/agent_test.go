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

	"google.golang.org/genai"
)

func toolCallResponse(id, name string, args map[string]any) *genai.GenerateContentResponse {
	return &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{
				Content: &genai.Content{
					Role: genai.RoleModel,
					Parts: []*genai.Part{
						{
							FunctionCall: &genai.FunctionCall{
								ID:   id,
								Name: name,
								Args: args,
							},
						},
					},
				},
			},
		},
	}
}

func textResponse(text string) *genai.GenerateContentResponse {
	return &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{Content: genai.NewContentFromText(text, genai.RoleModel)},
		},
	}
}

func lastToolOutput(t *testing.T, history []*genai.Content) (string, string) {
	t.Helper()
	if len(history) == 0 {
		t.Fatal("empty history")
	}
	last := history[len(history)-1]
	if len(last.Parts) == 0 || last.Parts[0].FunctionResponse == nil {
		t.Fatalf("expected FunctionResponse in last history item, got %+v", last)
	}
	fr := last.Parts[0].FunctionResponse
	out, _ := fr.Response["output"].(string)
	return fr.ID, out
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
		Generate: func(_ context.Context, history []*genai.Content, cfg *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
			if cfg == nil || len(cfg.Tools) != 1 || len(cfg.Tools[0].FunctionDeclarations) != 6 {
				t.Fatalf("expected 6 tool declarations in config")
			}
			step++
			switch step {
			case 1:
				return toolCallResponse("c1", "list_dir", map[string]any{}), nil
			case 2:
				id, res := lastToolOutput(t, history)
				if id != "c1" || !strings.Contains(res, "main.py") {
					t.Fatalf("unexpected list_dir result: id=%q out=%q", id, res)
				}
				return toolCallResponse("c2", "read_file", map[string]any{"path": "main.py"}), nil
			case 3:
				id, res := lastToolOutput(t, history)
				if id != "c2" || !strings.Contains(res, "print('hi')") {
					t.Fatalf("unexpected read_file result: id=%q out=%q", id, res)
				}
				return toolCallResponse("c3", "write_file", map[string]any{"path": "README.md", "content": "# Demo\n"}), nil
			default:
				id, res := lastToolOutput(t, history)
				if id != "c3" || !strings.Contains(res, "Wrote") {
					t.Fatalf("unexpected write_file result: id=%q out=%q", id, res)
				}
				return textResponse("Created README.md."), nil
			}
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
	for _, want := range []string{`● list_dir "."`, `● read_file "main.py"`, `Proposal: write_file "README.md"`, `✔ write_file "README.md"`, `Agent: Created README.md.`} {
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
		Generate: func(_ context.Context, history []*genai.Content, _ *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
			step++
			switch step {
			case 1:
				return toolCallResponse("s1", "search_files", map[string]any{"query": "old"}), nil
			case 2:
				id, res := lastToolOutput(t, history)
				if id != "s1" || !strings.Contains(res, "main.py:1:") {
					t.Fatalf("unexpected search_files result: id=%q out=%q", id, res)
				}
				return toolCallResponse("e1", "edit_file", map[string]any{"path": "main.py", "old_text": "'old'", "new_text": "'new'"}), nil
			default:
				id, res := lastToolOutput(t, history)
				if id != "e1" || !strings.Contains(res, "Edited main.py") {
					t.Fatalf("unexpected edit_file result: id=%q out=%q", id, res)
				}
				return textResponse("Updated main.py."), nil
			}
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
		Generate: func(_ context.Context, history []*genai.Content, _ *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
			step++
			switch step {
			case 1:
				return toolCallResponse("w1", "write_file", map[string]any{"path": "nope.txt", "content": "bad"}), nil
			case 2:
				_, seenWriteResult = lastToolOutput(t, history)
				return toolCallResponse("r1", "run_command", map[string]any{"command": "touch ran.txt"}), nil
			default:
				_, seenCmdResult = lastToolOutput(t, history)
				return textResponse("Both actions were denied."), nil
			}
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
		Generate: func(_ context.Context, history []*genai.Content, _ *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
			step++
			if step == 1 {
				return toolCallResponse("e1", "write_file", map[string]any{"path": "../escape.txt", "content": "pwn"}), nil
			}
			_, seenResult = lastToolOutput(t, history)
			return textResponse("Cannot write outside workspace."), nil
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
		Generate: func(_ context.Context, _ []*genai.Content, _ *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
			calls++
			return toolCallResponse("loop", "list_dir", map[string]any{"path": "."}), nil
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
		Generate: func(_ context.Context, _ []*genai.Content, _ *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
			calls++
			if calls == 1 {
				return nil, errors.New("upstream failed with key=" + secret)
			}
			return textResponse("Recovered without leaking " + secret), nil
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
	if !strings.Contains(logged, "Error:") || !strings.Contains(logged, "Agent: Recovered without leaking [REDACTED]") {
		t.Fatalf("expected recovery after API error:\n%s", logged)
	}
}

func TestSlashCommandsInChatLoop(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "demo.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatalf("write demo: %v", err)
	}

	currentModel := "model-a"
	calls := 0
	var out bytes.Buffer
	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 15,
		Model:    currentModel,
		GetModel: func() string { return currentModel },
		SetModel: func(m string) { currentModel = m },
		Generate: func(_ context.Context, _ []*genai.Content, cfg *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
			calls++
			if cfg == nil {
				return textResponse("- user greeted\n- demo.txt present"), nil
			}
			return textResponse("Hello!"), nil
		},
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
	if currentModel != "model-b" {
		t.Fatalf("model = %q, want model-b", currentModel)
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
		Generate: func(_ context.Context, _ []*genai.Content, _ *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
			calls++
			if calls == 1 {
				return nil, context.Canceled
			}
			return textResponse("Back online."), nil
		},
	}

	in := strings.NewReader("first\nsecond\n/exit\n")
	if err := RunChatLoop(context.Background(), ag, in, &out); err != nil {
		t.Fatalf("RunChatLoop: %v", err)
	}
	logged := out.String()
	if !strings.Contains(logged, "Cancelled.") || !strings.Contains(logged, "Agent: Back online.") {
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
			Generate: func(_ context.Context, _ []*genai.Content, _ *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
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
		}
		_ = ag.RunTurn(ctx, nil, "inspect workspace")
	}
}
