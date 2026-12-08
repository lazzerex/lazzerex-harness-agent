package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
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
