package llm

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"time"

	"google.golang.org/genai"
)

const (
	MaxTransientRetries = 3
	baseRetryDelay      = 2 * time.Second
)

var _ Provider = (*Client)(nil)

type Client struct {
	client *genai.Client
	model  string
	models []string
	apiKey string
}

type streamPartialError struct {
	err error
}

func (e streamPartialError) Error() string {
	return e.err.Error()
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

func (c *Client) Generate(ctx context.Context, req GenerateRequest) (*Response, error) {
	contents := toGenaiContents(req.Messages)
	cfg := toGenaiConfig(req)
	resp, usedModel, err := generateWithModelRotation(
		ctx,
		c.model,
		c.models,
		func(callCtx context.Context, model string) (*Response, error) {
			raw, err := c.client.Models.GenerateContent(callCtx, model, contents, cfg)
			if err != nil {
				return nil, err
			}
			return fromGenaiResponse(raw), nil
		},
		sleepWithContext,
	)
	if usedModel != "" && usedModel != c.model {
		c.model = usedModel
	}
	if err != nil {
		return nil, c.formatError(err)
	}
	return resp, nil
}

func (c *Client) GenerateStream(ctx context.Context, req GenerateRequest, onEvent func(StreamEvent)) (*Response, error) {
	contents := toGenaiContents(req.Messages)
	cfg := toGenaiConfig(req)
	resp, usedModel, err := generateWithModelRotation(
		ctx,
		c.model,
		c.models,
		func(callCtx context.Context, model string) (*Response, error) {
			seq := c.client.Models.GenerateContentStream(callCtx, model, contents, cfg)
			streamResp, emitted, err := consumeStream(seq, func(ev StreamEvent) {
				if model != c.model {
					c.model = model
				}
				if onEvent != nil {
					onEvent(ev)
				}
			})
			if err != nil {
				if emitted {
					return nil, streamPartialError{err: err}
				}
				return nil, err
			}
			return streamResp, nil
		},
		sleepWithContext,
	)
	if usedModel != "" && usedModel != c.model {
		c.model = usedModel
	}
	if err != nil {
		return nil, c.formatError(err)
	}
	return resp, nil
}

func (c *Client) formatError(err error) error {
	var partial streamPartialError
	if errors.As(err, &partial) {
		err = partial.err
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if IsRateLimitError(err) {
		if len(c.models) > 1 {
			return fmt.Errorf("rate limit reached across all %d models; wait a moment and try again", len(c.models))
		}
		return errors.New("rate limit reached after retries; wait a moment and try again")
	}
	if IsServiceUnavailableError(err) {
		return errors.New("Gemini service temporarily unavailable after retries; try again shortly")
	}
	return RedactSecret(err, c.apiKey)
}

func consumeStream(
	seq iter.Seq2[*genai.GenerateContentResponse, error],
	onEvent func(StreamEvent),
) (*Response, bool, error) {
	var parts []Part
	var usage Usage
	emitted := false

	for chunk, err := range seq {
		if err != nil {
			return nil, emitted, err
		}
		if chunk == nil {
			continue
		}
		if u := ExtractUsage(chunk); u != (Usage{}) {
			usage = u
		}
		if len(chunk.Candidates) == 0 || chunk.Candidates[0] == nil || chunk.Candidates[0].Content == nil {
			continue
		}
		for _, gp := range chunk.Candidates[0].Content.Parts {
			part, ok := fromGenaiPart(gp)
			if !ok {
				continue
			}
			parts = appendOrMergePart(parts, part)
			if !part.Thought && part.ToolCall == nil && part.ToolResult == nil && part.Text != "" {
				emitted = true
				if onEvent != nil {
					onEvent(StreamEvent{TextDelta: part.Text})
				}
			}
		}
	}

	resp := &Response{
		Message: Message{
			Role:  RoleModel,
			Parts: parts,
		},
		Usage: usage,
	}
	if onEvent != nil {
		onEvent(StreamEvent{Done: true, Response: resp})
	}
	return resp, emitted, nil
}

func appendOrMergePart(parts []Part, part Part) []Part {
	if part.ToolCall == nil && part.ToolResult == nil && len(part.ThoughtSignature) == 0 && len(parts) > 0 {
		last := &parts[len(parts)-1]
		if last.ToolCall == nil && last.ToolResult == nil && len(last.ThoughtSignature) == 0 && last.Thought == part.Thought {
			last.Text += part.Text
			return parts
		}
	}
	return append(parts, part)
}

func generateWithModelRotation(
	ctx context.Context,
	current string,
	pool []string,
	call func(context.Context, string) (*Response, error),
	sleep func(context.Context, time.Duration) error,
) (*Response, string, error) {
	candidates := rotationOrder(current, pool)
	if len(candidates) <= 1 {
		resp, err := generateWithRetry(
			ctx,
			func(callCtx context.Context) (*Response, error) {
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

func generateWithRetry(
	ctx context.Context,
	call func(context.Context) (*Response, error),
	sleep func(context.Context, time.Duration) error,
) (*Response, error) {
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
	var partial streamPartialError
	if errors.As(err, &partial) {
		return false
	}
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
