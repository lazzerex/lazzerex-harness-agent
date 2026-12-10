package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

type recordingSink struct {
	statuses    []string
	deltas      []string
	textEnds    int
	fallbacks   []string
	toolStarts  []string
	toolResults []ToolResultEvent
	notices     []string
	errors      []error
	cancelled   int
	approvals   []ApprovalRequest
	decision    ApprovalDecision
}

func (r *recordingSink) OnStatus(status string)           { r.statuses = append(r.statuses, status) }
func (r *recordingSink) OnTextDelta(delta string)         { r.deltas = append(r.deltas, delta) }
func (r *recordingSink) OnTextEnd()                       { r.textEnds++ }
func (r *recordingSink) OnTextFallback(s string, _ bool)  { r.fallbacks = append(r.fallbacks, s) }
func (r *recordingSink) OnToolStart(tool, _ string)       { r.toolStarts = append(r.toolStarts, tool) }
func (r *recordingSink) OnToolResult(ev ToolResultEvent)  { r.toolResults = append(r.toolResults, ev) }
func (r *recordingSink) OnNotice(_ NoticeLevel, s string) { r.notices = append(r.notices, s) }
func (r *recordingSink) OnError(err error)                { r.errors = append(r.errors, err) }
func (r *recordingSink) OnCancelled()                     { r.cancelled++ }
func (r *recordingSink) RequestApproval(_ context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	r.approvals = append(r.approvals, req)
	return r.decision, nil
}

func TestAgentEmitsStructuredEventsWithoutWritingOut(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	secret := "AIzaSecretToken42"
	step := 0
	sink := &recordingSink{decision: ApprovalOnce}
	var out bytes.Buffer

	ag := &Agent{
		Workdir:  workdir,
		MaxSteps: 8,
		APIKey:   secret,
		Out:      &out,
		Events:   sink,
		Provider: &mockProvider{
			model: "model-a",
			stream: func(_ context.Context, _ llm.GenerateRequest, onEvent func(llm.StreamEvent)) (*llm.Response, error) {
				step++
				switch step {
				case 1:
					return toolCallResponse("t1", "read_file", map[string]any{"path": "a.txt"}), nil
				case 2:
					return toolCallResponse("t2", "write_file", map[string]any{"path": "b.txt", "content": "ok\n"}), nil
				default:
					onEvent(llm.StreamEvent{TextDelta: "Done AIzaSe"})
					onEvent(llm.StreamEvent{TextDelta: "cretToken42!"})
					resp := textResponse("Done AIzaSecretToken42!")
					onEvent(llm.StreamEvent{Done: true, Response: resp})
					return resp, nil
				}
			},
		},
	}

	history := ag.RunTurn(context.Background(), nil, "read and write")
	if len(history) == 0 {
		t.Fatal("expected non-empty history")
	}
	if out.Len() != 0 {
		t.Fatalf("expected zero direct writes to Out when EventSink is set, got %q", out.String())
	}
	if len(sink.approvals) != 1 || sink.approvals[0].Tool != "write_file" {
		t.Fatalf("expected 1 write_file approval request, got %+v", sink.approvals)
	}
	if len(sink.toolResults) != 2 {
		t.Fatalf("expected 2 tool results, got %d", len(sink.toolResults))
	}
	joined := strings.Join(sink.deltas, "")
	if strings.Contains(joined, secret) || !strings.Contains(joined, "[REDACTED]") {
		t.Fatalf("streamed deltas failed secret redaction: %q", joined)
	}
}

func TestAgentEventSinkCancelDuringTurn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	sink := &recordingSink{}
	var out bytes.Buffer

	ag := &Agent{
		Workdir:  t.TempDir(),
		MaxSteps: 4,
		Out:      &out,
		Events:   sink,
		Provider: &mockProvider{
			model: "model-a",
			stream: func(callCtx context.Context, _ llm.GenerateRequest, _ func(llm.StreamEvent)) (*llm.Response, error) {
				cancel()
				<-callCtx.Done()
				return nil, callCtx.Err()
			},
		},
	}

	history := ag.RunTurn(ctx, nil, "cancel me")
	if len(history) != 0 {
		t.Fatalf("cancelled turn mutated history: %d", len(history))
	}
	if sink.cancelled != 1 {
		t.Fatalf("cancelled count = %d, want 1", sink.cancelled)
	}
	if out.Len() != 0 {
		t.Fatalf("unexpected direct Out write: %q", out.String())
	}
}

func TestTUISinkRequestApprovalInlineEventAndCancel(t *testing.T) {
	t.Run("emits_inline_approval_and_maps_decisions", func(t *testing.T) {
		cases := []struct {
			name      string
			req       ApprovalRequest
			uiDec     ui.ApprovalDecision
			wantAllow bool
			wantDec   ApprovalDecision
		}{
			{
				name:      "write_file once",
				req:       ApprovalRequest{Tool: "write_file", Target: `"a.txt"`, Proposal: "diff", AllowAlways: false},
				uiDec:     ui.ApprovalOnce,
				wantAllow: false,
				wantDec:   ApprovalOnce,
			},
			{
				name:      "write_file blocks always",
				req:       ApprovalRequest{Tool: "write_file", Target: `"a.txt"`, Proposal: "diff", AllowAlways: true},
				uiDec:     ui.ApprovalAlways,
				wantAllow: false,
				wantDec:   ApprovalDenied,
			},
			{
				name:      "run_command non-risky always",
				req:       ApprovalRequest{Tool: "run_command", Proposal: "go test", AllowAlways: true},
				uiDec:     ui.ApprovalAlways,
				wantAllow: true,
				wantDec:   ApprovalAlways,
			},
			{
				name:      "run_command risky blocks always",
				req:       ApprovalRequest{Tool: "run_command", Proposal: "rm -rf /tmp/x", AllowAlways: false},
				uiDec:     ui.ApprovalAlways,
				wantAllow: false,
				wantDec:   ApprovalDenied,
			},
			{
				name:      "denied stays denied",
				req:       ApprovalRequest{Tool: "edit_file", Target: `"b.go"`, Proposal: "diff"},
				uiDec:     ui.ApprovalDenied,
				wantAllow: false,
				wantDec:   ApprovalDenied,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var gotEvent ui.AppEvent
				sink := &tuiSink{
					emit: func(ev ui.AppEvent) {
						gotEvent = ev
						if ev.Approval != nil && ev.Approval.Response != nil {
							ev.Approval.Response <- tc.uiDec
						}
					},
				}
				got, err := sink.RequestApproval(context.Background(), tc.req)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if gotEvent.Kind != ui.AppEventApproval || gotEvent.Approval == nil {
					t.Fatalf("expected AppEventApproval, got kind=%v approval=%v", gotEvent.Kind, gotEvent.Approval)
				}
				if gotEvent.Approval.AllowAlways != tc.wantAllow {
					t.Fatalf("emitted AllowAlways = %v, want %v", gotEvent.Approval.AllowAlways, tc.wantAllow)
				}
				if gotEvent.Approval.Proposal != tc.req.Proposal {
					t.Fatalf("emitted Proposal = %q, want %q", gotEvent.Approval.Proposal, tc.req.Proposal)
				}
				if got != tc.wantDec {
					t.Fatalf("decision = %v, want %v", got, tc.wantDec)
				}
			})
		}
	})

	t.Run("cancelled_context_denies_without_blocking", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		sink := &tuiSink{
			emit: func(_ ui.AppEvent) {
				cancel()
			},
		}
		got, err := sink.RequestApproval(ctx, ApprovalRequest{Tool: "run_command", Proposal: "echo hi", AllowAlways: true})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if got != ApprovalDenied {
			t.Fatalf("decision on cancel = %v, want ApprovalDenied", got)
		}
	})

	t.Run("pre_cancelled_context_skips_emit", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		emitted := false
		sink := &tuiSink{
			emit: func(_ ui.AppEvent) {
				emitted = true
			},
		}
		got, err := sink.RequestApproval(ctx, ApprovalRequest{Tool: "write_file", Proposal: "diff"})
		if !errors.Is(err, context.Canceled) || got != ApprovalDenied {
			t.Fatalf("got (%v, %v), want (ApprovalDenied, context.Canceled)", got, err)
		}
		if emitted {
			t.Fatal("pre-cancelled context must not emit approval prompt")
		}
	})
}

func TestRunInteractiveModelPickerInlineEventsAndCancel(t *testing.T) {
	ag := &Agent{
		Model: "model-a",
		Provider: &mockProvider{
			model:  "model-a",
			models: []string{"model-a", "model-b"},
		},
	}

	var printed []string
	runInteractiveModelPicker(context.Background(), ag, ui.Theme{Color: false}, func(ev ui.AppEvent) {
		switch ev.Kind {
		case ui.AppEventModelPicker:
			if ev.ModelPicker == nil || len(ev.ModelPicker.Models) != 2 {
				t.Fatalf("unexpected model picker event: %+v", ev)
			}
			ev.ModelPicker.Response <- ui.ModelPickResult{Chosen: "model-b", Changed: true}
		case ui.AppEventPrint:
			printed = append(printed, ev.Text)
		}
	})
	if ag.ActiveModel() != "model-b" {
		t.Fatalf("ActiveModel = %q, want model-b", ag.ActiveModel())
	}
	if len(printed) != 1 || !strings.Contains(printed[0], "Model switched to: model-b") {
		t.Fatalf("unexpected switch print: %v", printed)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runInteractiveModelPicker(ctx, ag, ui.Theme{Color: false}, func(ev ui.AppEvent) {
		if ev.Kind == ui.AppEventModelPicker {
			cancel()
		}
	})
	if ag.ActiveModel() != "model-b" {
		t.Fatalf("cancelled picker changed model to %q", ag.ActiveModel())
	}
}

func TestRunChatLoopNonTTYPlainFallbackAndNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("TERM", "dumb")

	var out bytes.Buffer
	ag := &Agent{
		Workdir:  t.TempDir(),
		MaxSteps: 4,
		Model:    "model-a",
		Provider: &mockProvider{
			model:  "model-a",
			models: []string{"model-a", "model-b"},
		},
	}

	script := strings.NewReader("/help\n/mode plan\n/status\n/model\n/exit\n")
	if err := RunChatLoop(context.Background(), ag, script, &out); err != nil {
		t.Fatalf("RunChatLoop non-TTY failed: %v", err)
	}
	got := out.String()
	if strings.Contains(got, "\x1b") {
		t.Fatalf("non-TTY NO_COLOR output leaked ANSI escapes: %q", got)
	}
	for _, want := range []string{"Help", "Mode switched to: plan (read-only)", "[plan]", "Current model: model-a", "model-b"} {
		if !strings.Contains(got, want) {
			t.Fatalf("non-TTY output missing %q:\n%s", want, got)
		}
	}
}
