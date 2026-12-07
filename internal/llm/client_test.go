package llm

import (
	"context"
	"errors"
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
		func(context.Context) (*genai.GenerateContentResponse, error) {
			attempts++
			if attempts <= 2 {
				return nil, genai.APIError{Code: http.StatusTooManyRequests, Status: "RESOURCE_EXHAUSTED"}
			}
			return &genai.GenerateContentResponse{
				Candidates: []*genai.Candidate{
					{Content: genai.NewContentFromText("ok", genai.RoleModel)},
				},
			}, nil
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
		func(context.Context) (*genai.GenerateContentResponse, error) {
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
		func(context.Context) (*genai.GenerateContentResponse, error) {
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
		func(context.Context) (*genai.GenerateContentResponse, error) {
			attempts++
			if attempts == 1 {
				return nil, genai.APIError{Code: http.StatusServiceUnavailable, Status: "UNAVAILABLE"}
			}
			return &genai.GenerateContentResponse{
				Candidates: []*genai.Candidate{
					{Content: genai.NewContentFromText("recovered", genai.RoleModel)},
				},
			}, nil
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
		func(context.Context) (*genai.GenerateContentResponse, error) {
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

func TestResponseContentSetsModelRole(t *testing.T) {
	resp := &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{Content: &genai.Content{Parts: []*genai.Part{{Text: "hello"}}}},
		},
	}

	content := ResponseContent(resp)
	if content == nil {
		t.Fatal("expected non-nil content")
	}
	if content.Role != genai.RoleModel {
		t.Fatalf("role = %q, want %q", content.Role, genai.RoleModel)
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
