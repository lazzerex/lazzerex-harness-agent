package llm

import (
	"bytes"
	"context"
	"errors"
	"iter"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/genai"
)

func TestGenerateWithRetryBackoffThenSucceeds(t *testing.T) {
	attempts := 0
	var delays []time.Duration

	resp, err := generateWithRetry(
		context.Background(),
		func(context.Context) (*Response, error) {
			attempts++
			if attempts <= 2 {
				return nil, genai.APIError{Code: http.StatusTooManyRequests, Status: "RESOURCE_EXHAUSTED"}
			}
			return &Response{Message: NewTextMessage(RoleModel, "ok")}, nil
		},
		func(_ context.Context, d time.Duration) error {
			delays = append(delays, d)
			return nil
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Text() != "ok" {
		t.Fatalf("reply = %q, want %q", resp.Text(), "ok")
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	wantDelays := []time.Duration{2 * time.Second, 4 * time.Second}
	if len(delays) != len(wantDelays) || delays[0] != wantDelays[0] || delays[1] != wantDelays[1] {
		t.Fatalf("delays = %v, want %v", delays, wantDelays)
	}
}

func TestGenerateWithRetryExhausted(t *testing.T) {
	attempts := 0
	var delays []time.Duration

	_, err := generateWithRetry(
		context.Background(),
		func(context.Context) (*Response, error) {
			attempts++
			return nil, genai.APIError{Code: http.StatusTooManyRequests, Message: "quota exceeded"}
		},
		func(_ context.Context, d time.Duration) error {
			delays = append(delays, d)
			return nil
		},
	)
	if err == nil {
		t.Fatal("expected error after exhausting retries, got nil")
	}
	if !IsRateLimitError(err) {
		t.Fatalf("expected rate limit error, got %v", err)
	}
	if attempts != MaxTransientRetries+1 {
		t.Fatalf("attempts = %d, want %d", attempts, MaxTransientRetries+1)
	}
	wantDelays := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}
	if len(delays) != len(wantDelays) {
		t.Fatalf("delays = %v, want %v", delays, wantDelays)
	}
	for i := range wantDelays {
		if delays[i] != wantDelays[i] {
			t.Fatalf("delays[%d] = %v, want %v", i, delays[i], wantDelays[i])
		}
	}
}

func TestGenerateWithRetryDoesNotRetryNonRateLimitError(t *testing.T) {
	attempts := 0
	slept := false

	_, err := generateWithRetry(
		context.Background(),
		func(context.Context) (*Response, error) {
			attempts++
			return nil, genai.APIError{Code: http.StatusBadRequest, Message: "invalid request"}
		},
		func(context.Context, time.Duration) error {
			slept = true
			return nil
		},
	)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
	if slept {
		t.Fatal("expected no sleep on non-429 error")
	}
}

func TestGenerateWithRetry503ThenSucceeds(t *testing.T) {
	attempts := 0
	var delays []time.Duration

	resp, err := generateWithRetry(
		context.Background(),
		func(context.Context) (*Response, error) {
			attempts++
			if attempts == 1 {
				return nil, genai.APIError{Code: http.StatusServiceUnavailable, Status: "UNAVAILABLE"}
			}
			return &Response{Message: NewTextMessage(RoleModel, "recovered")}, nil
		},
		func(_ context.Context, d time.Duration) error {
			delays = append(delays, d)
			return nil
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Text() != "recovered" {
		t.Fatalf("reply = %q, want %q", resp.Text(), "recovered")
	}
	if attempts != 2 || len(delays) != 1 || delays[0] != 2*time.Second {
		t.Fatalf("attempts=%d delays=%v, want 2 and [2s]", attempts, delays)
	}
}

func TestGenerateWithRetryCancelsDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0

	_, err := generateWithRetry(
		ctx,
		func(context.Context) (*Response, error) {
			attempts++
			cancel()
			return nil, genai.APIError{Code: http.StatusTooManyRequests, Status: "RESOURCE_EXHAUSTED"}
		},
		sleepWithContext,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func TestRedactSecretRemovesKey(t *testing.T) {
	secret := "test-secret-api-key-12345"
	err := RedactSecret(errors.New("request failed for key="+secret), secret)
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("secret leaked in error: %v", err)
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] placeholder, got %v", err)
	}
}

func TestFromGenaiResponseAndRoundTripConversion(t *testing.T) {
	sig := []byte{0x01, 0x02, 0x03}
	raw := &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{
				Content: &genai.Content{
					Parts: []*genai.Part{
						{Text: "thinking...", Thought: true, ThoughtSignature: sig},
						{Text: "hello"},
						{
							FunctionCall: &genai.FunctionCall{
								ID:   "call-1",
								Name: "read_file",
								Args: map[string]any{"path": "a.go"},
							},
							ThoughtSignature: sig,
						},
					},
				},
			},
		},
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:     10,
			CandidatesTokenCount: 5,
			TotalTokenCount:      15,
		},
	}

	resp := fromGenaiResponse(raw)
	if resp.Message.Role != RoleModel {
		t.Fatalf("role = %q, want %q", resp.Message.Role, RoleModel)
	}
	if resp.Text() != "hello" {
		t.Fatalf("Text() = %q, want hello (thought text must be excluded)", resp.Text())
	}
	calls := resp.ToolCalls()
	if len(calls) != 1 || calls[0].Name != "read_file" || calls[0].ID != "call-1" {
		t.Fatalf("unexpected ToolCalls: %+v", calls)
	}
	if !bytes.Equal(resp.Message.Parts[2].ThoughtSignature, sig) {
		t.Fatalf("ThoughtSignature lost on ToolCall part")
	}

	contents := toGenaiContents([]Message{
		NewTextMessage(RoleUser, "hi"),
		resp.Message,
		{
			Role: RoleUser,
			Parts: []Part{{
				ToolResult: &ToolResult{ID: "call-1", Name: "read_file", Output: "1: pkg"},
			}},
		},
	})
	if len(contents) != 3 {
		t.Fatalf("contents len = %d, want 3", len(contents))
	}
	if !bytes.Equal(contents[1].Parts[2].ThoughtSignature, sig) {
		t.Fatalf("ThoughtSignature not preserved in toGenaiContents")
	}
	if contents[2].Parts[0].FunctionResponse == nil || contents[2].Parts[0].FunctionResponse.Response["output"] != "1: pkg" {
		t.Fatalf("unexpected FunctionResponse: %+v", contents[2].Parts[0].FunctionResponse)
	}

	cfg := toGenaiConfig(GenerateRequest{
		SystemPrompt: "be helpful",
		Tools: []ToolDef{{
			Name:        "read_file",
			Description: "read a file",
			Parameters: map[string]ParamDef{
				"path":       {Type: ParamString, Description: "file path"},
				"start_line": {Type: ParamInteger, Description: "start line"},
			},
			Required: []string{"path"},
		}},
	})
	if cfg == nil || cfg.SystemInstruction == nil || len(cfg.Tools) != 1 || len(cfg.Tools[0].FunctionDeclarations) != 1 {
		t.Fatalf("unexpected genai config: %+v", cfg)
	}
	decl := cfg.Tools[0].FunctionDeclarations[0]
	if decl.Parameters.Properties["start_line"].Type != genai.TypeInteger {
		t.Fatalf("start_line type = %v, want TypeInteger", decl.Parameters.Properties["start_line"].Type)
	}
}

func TestConsumeStreamMergesTextSkipsThoughtAndCapturesUsage(t *testing.T) {
	sig := []byte("sig-bytes")
	chunks := []*genai.GenerateContentResponse{
		{
			Candidates: []*genai.Candidate{{
				Content: &genai.Content{Parts: []*genai.Part{
					{Text: "hidden thought", Thought: true, ThoughtSignature: sig},
				}},
			}},
		},
		{
			Candidates: []*genai.Candidate{{
				Content: &genai.Content{Parts: []*genai.Part{{Text: "Hello, "}}},
			}},
		},
		{
			Candidates: []*genai.Candidate{{
				Content: &genai.Content{Parts: []*genai.Part{{Text: "world!"}}},
			}},
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount:     50,
				CandidatesTokenCount: 12,
				TotalTokenCount:      62,
			},
		},
	}

	seq := func(yield func(*genai.GenerateContentResponse, error) bool) {
		for _, c := range chunks {
			if !yield(c, nil) {
				return
			}
		}
	}

	var deltas []string
	var doneResp *Response
	resp, emitted, err := consumeStream(seq, func(ev StreamEvent) {
		if ev.TextDelta != "" {
			deltas = append(deltas, ev.TextDelta)
		}
		if ev.Done {
			doneResp = ev.Response
		}
	})
	if err != nil {
		t.Fatalf("consumeStream error: %v", err)
	}
	if !emitted {
		t.Fatal("expected emitted = true")
	}
	if len(deltas) != 2 || deltas[0] != "Hello, " || deltas[1] != "world!" {
		t.Fatalf("deltas = %v, want [Hello,  world!]", deltas)
	}
	if resp.Text() != "Hello, world!" {
		t.Fatalf("resp.Text() = %q, want Hello, world!", resp.Text())
	}
	if len(resp.Message.Parts) != 2 {
		t.Fatalf("parts len = %d, want 2 (1 thought + 1 merged text)", len(resp.Message.Parts))
	}
	if !resp.Message.Parts[0].Thought || !bytes.Equal(resp.Message.Parts[0].ThoughtSignature, sig) {
		t.Fatalf("thought part corrupted: %+v", resp.Message.Parts[0])
	}
	if resp.Usage.PromptTokens != 50 || resp.Usage.OutputTokens != 12 {
		t.Fatalf("usage = %+v, want prompt=50 output=12", resp.Usage)
	}
	if doneResp != resp {
		t.Fatal("expected Done event to carry final Response")
	}
}

func TestStreamPartialErrorBlocksRotation(t *testing.T) {
	pool := []string{"m1", "m2"}
	calls := 0

	_, _, err := generateWithModelRotation(
		context.Background(),
		"m1",
		pool,
		func(_ context.Context, _ string) (*Response, error) {
			calls++
			seq := iter.Seq2[*genai.GenerateContentResponse, error](func(yield func(*genai.GenerateContentResponse, error) bool) {
				if !yield(&genai.GenerateContentResponse{
					Candidates: []*genai.Candidate{{Content: genai.NewContentFromText("partial ", genai.RoleModel)}},
				}, nil) {
					return
				}
				yield(nil, genai.APIError{Code: http.StatusServiceUnavailable, Status: "UNAVAILABLE"})
			})
			resp, emitted, err := consumeStream(seq, nil)
			if err != nil {
				if emitted {
					return nil, streamPartialError{err: err}
				}
				return nil, err
			}
			return resp, nil
		},
		func(context.Context, time.Duration) error {
			t.Fatal("must not sleep after partial stream failure")
			return nil
		},
	)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (must not rotate after emitting chunks)", calls)
	}
	c := &Client{models: pool}
	formatted := c.formatError(err)
	if !strings.Contains(formatted.Error(), "temporarily unavailable") {
		t.Fatalf("unexpected formatted error: %v", formatted)
	}
}

func TestExtractUsage(t *testing.T) {
	if got := ExtractUsage(nil); got != (Usage{}) {
		t.Fatalf("ExtractUsage(nil) = %+v, want zero", got)
	}
	resp := &genai.GenerateContentResponse{
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:        120,
			CandidatesTokenCount:    45,
			CachedContentTokenCount: 80,
			TotalTokenCount:         165,
		},
	}
	got := ExtractUsage(resp)
	want := Usage{PromptTokens: 120, OutputTokens: 45, CachedTokens: 80, TotalTokens: 165}
	if got != want {
		t.Fatalf("ExtractUsage = %+v, want %+v", got, want)
	}
}

func TestValidateModelNameAndParseModelList(t *testing.T) {
	for _, valid := range []string{"model-1", "model_2.5-preview", "A1.b_2-c"} {
		if err := ValidateModelName(valid); err != nil {
			t.Fatalf("ValidateModelName(%q) unexpected error: %v", valid, err)
		}
	}
	for _, invalid := range []string{
		"",
		"-leading",
		".leading",
		"model..bad",
		"a/b",
		"model?key=1",
		"model#frag",
		"model\x1b[31m",
		"has space",
		strings.Repeat("a", MaxModelNameLen+1),
	} {
		if err := ValidateModelName(invalid); err == nil {
			t.Fatalf("ValidateModelName(%q) expected error, got nil", invalid)
		}
	}

	parsed, err := ParseModelList(" model-a , model-b , model-a , ")
	if err != nil {
		t.Fatalf("ParseModelList: %v", err)
	}
	if len(parsed) != 2 || parsed[0] != "model-a" || parsed[1] != "model-b" {
		t.Fatalf("ParseModelList = %v, want [model-a model-b]", parsed)
	}

	if _, err := ParseModelList(" , , "); err == nil {
		t.Fatal("expected error for empty model list")
	}
	if _, err := ParseModelList("model-a,../escape"); err == nil {
		t.Fatal("expected error for invalid model in list")
	}
	tooMany := make([]string, MaxModelPoolSize+1)
	for i := range tooMany {
		tooMany[i] = "model-" + strings.Repeat("a", i+1)
	}
	if _, err := ParseModelList(strings.Join(tooMany, ",")); err == nil {
		t.Fatal("expected error when exceeding MaxModelPoolSize")
	}
}

func TestGenerateWithModelRotationSwitchesOnRateLimit(t *testing.T) {
	pool := []string{"model-a", "model-b", "model-c", "model-d"}
	var tried []string
	slept := false

	resp, usedModel, err := generateWithModelRotation(
		context.Background(),
		"model-b",
		pool,
		func(_ context.Context, model string) (*Response, error) {
			tried = append(tried, model)
			switch model {
			case "model-b":
				return nil, genai.APIError{Code: http.StatusTooManyRequests, Status: "RESOURCE_EXHAUSTED"}
			case "model-c":
				return nil, genai.APIError{Code: http.StatusServiceUnavailable, Status: "UNAVAILABLE"}
			default:
				return &Response{Message: NewTextMessage(RoleModel, "rotated ok")}, nil
			}
		},
		func(context.Context, time.Duration) error {
			slept = true
			return nil
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Text() != "rotated ok" {
		t.Fatalf("reply = %q, want rotated ok", resp.Text())
	}
	if usedModel != "model-d" {
		t.Fatalf("usedModel = %q, want model-d", usedModel)
	}
	if slept {
		t.Fatal("expected immediate rotation without sleeping when another model succeeds")
	}
	wantTried := []string{"model-b", "model-c", "model-d"}
	if len(tried) != len(wantTried) {
		t.Fatalf("tried = %v, want %v", tried, wantTried)
	}
	for i := range wantTried {
		if tried[i] != wantTried[i] {
			t.Fatalf("tried[%d] = %q, want %q", i, tried[i], wantTried[i])
		}
	}
}

func TestGenerateWithModelRotationExhaustsPoolAndDoesNotRotateOnBadRequest(t *testing.T) {
	pool := []string{"m1", "m2"}
	var tried []string
	sleeps := 0

	_, _, err := generateWithModelRotation(
		context.Background(),
		"m1",
		pool,
		func(_ context.Context, model string) (*Response, error) {
			tried = append(tried, model)
			return nil, genai.APIError{Code: http.StatusTooManyRequests, Status: "RESOURCE_EXHAUSTED"}
		},
		func(context.Context, time.Duration) error {
			sleeps++
			return nil
		},
	)
	if !IsRateLimitError(err) {
		t.Fatalf("expected rate limit error, got %v", err)
	}
	if len(tried) != 4 || sleeps != 1 {
		t.Fatalf("tried=%v sleeps=%d, want 4 calls and 1 sleep", tried, sleeps)
	}

	badCalls := 0
	_, _, badErr := generateWithModelRotation(
		context.Background(),
		"m1",
		pool,
		func(_ context.Context, _ string) (*Response, error) {
			badCalls++
			return nil, genai.APIError{Code: http.StatusBadRequest, Message: "bad input"}
		},
		func(context.Context, time.Duration) error {
			t.Fatal("must not sleep on 400 error")
			return nil
		},
	)
	if badErr == nil || badCalls != 1 {
		t.Fatalf("badCalls=%d err=%v, want 1 call and error", badCalls, badErr)
	}
}

func TestNextModelWrapsAroundPool(t *testing.T) {
	pool := []string{"model-1", "model-2", "model-3"}
	next, ok := NextModel("model-3", pool)
	if !ok || next != "model-1" {
		t.Fatalf("NextModel wrap = (%q, %v), want (model-1, true)", next, ok)
	}
	customPool := buildModelPool("custom-model", pool)
	if len(customPool) != len(pool)+1 || customPool[0] != "custom-model" {
		t.Fatalf("unexpected custom pool: %v", customPool)
	}
	if _, err := validateModels([]string{"model-a,model-b"}); err == nil {
		t.Fatal("expected comma inside slice element to fail validateModels")
	}

	c := &Client{model: "model-1", models: []string{"model-1", "model-2"}}
	c.SetModel("ad-hoc-model")
	if c.Model() != "ad-hoc-model" {
		t.Fatalf("Model() = %q, want ad-hoc-model", c.Model())
	}
	if len(c.Models()) != 2 {
		t.Fatalf("SetModel must not grow configured pool, got %v", c.Models())
	}
	c.SetModel("../invalid")
	if c.Model() != "ad-hoc-model" {
		t.Fatalf("invalid SetModel mutated active model to %q", c.Model())
	}
}
