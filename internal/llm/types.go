package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	MaxModelNameLen  = 128
	MaxModelPoolSize = 20
)

type Role string

const (
	RoleUser  Role = "user"
	RoleModel Role = "model"
)

type Message struct {
	Role  Role   `json:"role"`
	Parts []Part `json:"parts"`
}

type Part struct {
	Text             string      `json:"text,omitempty"`
	Thought          bool        `json:"thought,omitempty"`
	ThoughtSignature []byte      `json:"thought_signature,omitempty"`
	ToolCall         *ToolCall   `json:"tool_call,omitempty"`
	ToolResult       *ToolResult `json:"tool_result,omitempty"`
}

type ToolCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type ToolResult struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name"`
	Output string `json:"output"`
}

type ParamType string

const (
	ParamString  ParamType = "string"
	ParamInteger ParamType = "integer"
)

type ParamDef struct {
	Type        ParamType
	Description string
}

type ToolDef struct {
	Name        string
	Description string
	Parameters  map[string]ParamDef
	Required    []string
}

type GenerateRequest struct {
	SystemPrompt string
	Messages     []Message
	Tools        []ToolDef
}

type Usage struct {
	PromptTokens int `json:"prompt_tokens,omitempty"`
	OutputTokens int `json:"output_tokens,omitempty"`
	CachedTokens int `json:"cached_tokens,omitempty"`
	TotalTokens  int `json:"total_tokens,omitempty"`
}

type Response struct {
	Message Message
	Usage   Usage
}

type StreamEvent struct {
	TextDelta string
	Done      bool
	Response  *Response
}

type Provider interface {
	Generate(ctx context.Context, req GenerateRequest) (*Response, error)
	GenerateStream(ctx context.Context, req GenerateRequest, onEvent func(StreamEvent)) (*Response, error)
	Model() string
	Models() []string
	SetModel(model string)
}

func NewTextMessage(role Role, text string) Message {
	return Message{
		Role:  role,
		Parts: []Part{{Text: text}},
	}
}

func (r *Response) Text() string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range r.Message.Parts {
		if p.Thought || p.ToolCall != nil || p.ToolResult != nil {
			continue
		}
		b.WriteString(p.Text)
	}
	return b.String()
}

func (r *Response) ToolCalls() []ToolCall {
	if r == nil {
		return nil
	}
	var calls []ToolCall
	for _, p := range r.Message.Parts {
		if p.ToolCall != nil {
			calls = append(calls, *p.ToolCall)
		}
	}
	return calls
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
