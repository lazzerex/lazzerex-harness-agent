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
	MaxModelNameLen     = 128
	MaxModelPoolSize    = 20
)

type Client struct {
	client *genai.Client
	model  string
	models []string
	apiKey string
}

func ValidateModelName(name string) error {
	if len(name) == 0 || len(name) > MaxModelNameLen {
		return fmt.Errorf("invalid model name length (must be 1-%d chars)", MaxModelNameLen)
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("invalid model name %q: must not contain '..'", name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum {
			return fmt.Errorf("invalid model name %q: must start with alphanumeric character", name)
		}
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return fmt.Errorf("invalid model name %q: contains disallowed character", name)
		}
	}
	return nil
}

func ParseModelList(raw string) ([]string, error) {
	return validateModels(strings.Split(raw, ","))
}

func validateModels(rawModels []string) ([]string, error) {
	seen := make(map[string]bool, len(rawModels))
	models := make([]string, 0, len(rawModels))
	for _, part := range rawModels {
		m := strings.TrimSpace(part)
		if m == "" {
			continue
		}
		if err := ValidateModelName(m); err != nil {
			return nil, err
		}
		if seen[m] {
			continue
		}
		seen[m] = true
		models = append(models, m)
		if len(models) > MaxModelPoolSize {
			return nil, fmt.Errorf("too many models configured (max %d)", MaxModelPoolSize)
		}
	}
	if len(models) == 0 {
		return nil, errors.New("must contain at least one model")
	}
	return models, nil
}

func NewClient(ctx context.Context, apiKey string, models []string) (*Client, error) {
	clean, err := validateModels(models)
	if err != nil {
		return nil, fmt.Errorf("configure models: %w", err)
	}
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:      apiKey,
		Backend:     genai.BackendGeminiAPI,
		HTTPOptions: genai.HTTPOptions{APIVersion: "v1beta"},
	})
	if err != nil {
		return nil, RedactSecret(fmt.Errorf("create Gemini client: %w", err), apiKey)
	}
	return &Client{
		client: client,
		model:  clean[0],
		models: clean,
		apiKey: apiKey,
	}, nil
}

func (c *Client) Model() string {
	return c.model
}

func (c *Client) Models() []string {
	out := make([]string, len(c.models))
	copy(out, c.models)
	return out
}

func (c *Client) SetModel(model string) {
	if err := ValidateModelName(model); err != nil {
		return
	}
	c.model = model
}

func (c *Client) Generate(
	ctx context.Context,
	history []*genai.Content,
	config *genai.GenerateContentConfig,
) (*genai.GenerateContentResponse, error) {
	resp, usedModel, err := generateWithModelRotation(
		ctx,
		c.model,
		c.models,
		func(callCtx context.Context, model string) (*genai.GenerateContentResponse, error) {
			return c.client.Models.GenerateContent(callCtx, model, history, config)
		},
		sleepWithContext,
	)
	if usedModel != "" && usedModel != c.model {
		c.model = usedModel
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		if IsRateLimitError(err) {
			if len(c.models) > 1 {
				return nil, fmt.Errorf("rate limit reached across all %d models; wait a moment and try again", len(c.models))
			}
			return nil, errors.New("rate limit reached after retries; wait a moment and try again")
		}
		if IsServiceUnavailableError(err) {
			return nil, errors.New("Gemini service temporarily unavailable after retries; try again shortly")
		}
		return nil, RedactSecret(err, c.apiKey)
	}
	return resp, nil
}

func buildModelPool(active string, base []string) []string {
	seen := make(map[string]bool, len(base)+1)
	out := make([]string, 0, len(base)+1)
	if active != "" {
		inBase := false
		for _, m := range base {
			if m == active {
				inBase = true
				break
			}
		}
		if !inBase {
			seen[active] = true
			out = append(out, active)
		}
	}
	for _, m := range base {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	if len(out) == 0 && active != "" {
		out = append(out, active)
	}
	return out
}

func rotationOrder(current string, pool []string) []string {
	models := buildModelPool(current, pool)
	if len(models) <= 1 || current == "" {
		return models
	}
	start := 0
	for i, m := range models {
		if m == current {
			start = i
			break
		}
	}
	ordered := make([]string, 0, len(models))
	ordered = append(ordered, models[start:]...)
	ordered = append(ordered, models[:start]...)
	return ordered
}

func NextModel(current string, pool []string) (string, bool) {
	ordered := rotationOrder(current, pool)
	if len(ordered) <= 1 {
		return current, false
	}
	return ordered[1], true
}

func generateWithModelRotation(
	ctx context.Context,
	current string,
	pool []string,
	call func(context.Context, string) (*genai.GenerateContentResponse, error),
	sleep func(context.Context, time.Duration) error,
) (*genai.GenerateContentResponse, string, error) {
	candidates := rotationOrder(current, pool)
	if len(candidates) <= 1 {
		resp, err := generateWithRetry(
			ctx,
			func(callCtx context.Context) (*genai.GenerateContentResponse, error) {
				return call(callCtx, current)
			},
			sleep,
		)
		return resp, current, err
	}

	var lastErr error
	for round := 0; round <= 1; round++ {
		for _, model := range candidates {
			resp, err := call(ctx, model)
			if err == nil {
				return resp, model, nil
			}
			lastErr = err
			if !isRetryableAPIError(err) {
				return nil, current, err
			}
		}
		if round == 0 {
			if sleepErr := sleep(ctx, baseRetryDelay); sleepErr != nil {
				return nil, current, sleepErr
			}
		}
	}
	return nil, current, lastErr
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
