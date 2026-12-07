package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"google.golang.org/genai"
)

const (
	MaxTransientRetries = 3
	baseRetryDelay      = 2 * time.Second
)

type Client struct {
	client *genai.Client
	model  string
	apiKey string
}

func NewClient(ctx context.Context, apiKey, model string) (*Client, error) {
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:  apiKey,
		Backend: genai.BackendGeminiAPI,
	})
	if err != nil {
		return nil, RedactSecret(fmt.Errorf("create Gemini client: %w", err), apiKey)
	}
	return &Client{
		client: client,
		model:  model,
		apiKey: apiKey,
	}, nil
}

func (c *Client) Model() string {
	return c.model
}

func (c *Client) SetModel(model string) {
	c.model = model
}

func (c *Client) Generate(
	ctx context.Context,
	history []*genai.Content,
	config *genai.GenerateContentConfig,
) (*genai.GenerateContentResponse, error) {
	resp, err := generateWithRetry(
		ctx,
		func(callCtx context.Context) (*genai.GenerateContentResponse, error) {
			return c.client.Models.GenerateContent(callCtx, c.model, history, config)
		},
		sleepWithContext,
	)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		if IsRateLimitError(err) {
			return nil, errors.New("rate limit reached after retries; wait a moment and try again")
		}
		if IsServiceUnavailableError(err) {
			return nil, errors.New("Gemini service temporarily unavailable after retries; try again shortly")
		}
		return nil, RedactSecret(err, c.apiKey)
	}
	return resp, nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func generateWithRetry(
	ctx context.Context,
	call func(context.Context) (*genai.GenerateContentResponse, error),
	sleep func(context.Context, time.Duration) error,
) (*genai.GenerateContentResponse, error) {
	var lastErr error
	for attempt := 0; attempt <= MaxTransientRetries; attempt++ {
		resp, err := call(ctx)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if !isRetryableAPIError(err) || attempt == MaxTransientRetries {
			return nil, lastErr
		}
		if sleepErr := sleep(ctx, baseRetryDelay<<attempt); sleepErr != nil {
			return nil, sleepErr
		}
	}
	return nil, lastErr
}

func isRetryableAPIError(err error) bool {
	return IsRateLimitError(err) || IsServiceUnavailableError(err)
}

func IsRateLimitError(err error) bool {
	code, status, ok := extractAPIError(err)
	if !ok {
		return false
	}
	return code == http.StatusTooManyRequests || status == "RESOURCE_EXHAUSTED"
}

func IsServiceUnavailableError(err error) bool {
	code, status, ok := extractAPIError(err)
	if !ok {
		return false
	}
	return code == http.StatusServiceUnavailable || status == "UNAVAILABLE"
}

func extractAPIError(err error) (int, string, bool) {
	var apiErr genai.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code, apiErr.Status, true
	}
	var apiErrPtr *genai.APIError
	if errors.As(err, &apiErrPtr) && apiErrPtr != nil {
		return apiErrPtr.Code, apiErrPtr.Status, true
	}
	return 0, "", false
}

type Usage struct {
	PromptTokens int
	OutputTokens int
	CachedTokens int
	TotalTokens  int
}

func ExtractUsage(resp *genai.GenerateContentResponse) Usage {
	if resp == nil || resp.UsageMetadata == nil {
		return Usage{}
	}
	m := resp.UsageMetadata
	return Usage{
		PromptTokens: int(m.PromptTokenCount),
		OutputTokens: int(m.CandidatesTokenCount),
		CachedTokens: int(m.CachedContentTokenCount),
		TotalTokens:  int(m.TotalTokenCount),
	}
}

func ResponseContent(resp *genai.GenerateContentResponse) *genai.Content {
	if resp == nil {
		return nil
	}
	if len(resp.Candidates) > 0 && resp.Candidates[0] != nil && resp.Candidates[0].Content != nil {
		content := resp.Candidates[0].Content
		if content.Role == "" {
			content.Role = genai.RoleModel
		}
		return content
	}
	if text := resp.Text(); text != "" {
		return genai.NewContentFromText(text, genai.RoleModel)
	}
	return nil
}

func RedactSecret(err error, secret string) error {
	if err == nil || secret == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, secret) {
		return err
	}
	return errors.New(strings.ReplaceAll(msg, secret, "[REDACTED]"))
}

func RedactText(text, secret string) string {
	if secret == "" || !strings.Contains(text, secret) {
		return text
	}
	return strings.ReplaceAll(text, secret, "[REDACTED]")
}
