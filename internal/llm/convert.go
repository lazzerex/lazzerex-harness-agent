package llm

import (
	"bytes"
	"slices"

	"google.golang.org/genai"
)

func toGenaiContents(messages []Message) []*genai.Content {
	contents := make([]*genai.Content, 0, len(messages))
	for _, msg := range messages {
		gparts := make([]*genai.Part, 0, len(msg.Parts))
		for _, p := range msg.Parts {
			if gp := toGenaiPart(p); gp != nil {
				gparts = append(gparts, gp)
			}
		}
		if len(gparts) == 0 {
			continue
		}
		var role genai.Role = genai.RoleUser
		if msg.Role == RoleModel {
			role = genai.RoleModel
		}
		contents = append(contents, genai.NewContentFromParts(gparts, role))
	}
	return contents
}

func toGenaiPart(p Part) *genai.Part {
	if p.ToolCall != nil {
		return &genai.Part{
			FunctionCall: &genai.FunctionCall{
				ID:   p.ToolCall.ID,
				Name: p.ToolCall.Name,
				Args: p.ToolCall.Args,
			},
			ThoughtSignature: bytes.Clone(p.ThoughtSignature),
		}
	}
	if p.ToolResult != nil {
		return &genai.Part{
			FunctionResponse: &genai.FunctionResponse{
				ID:       p.ToolResult.ID,
				Name:     p.ToolResult.Name,
				Response: map[string]any{"output": p.ToolResult.Output},
			},
		}
	}
	if p.Text == "" && !p.Thought && len(p.ThoughtSignature) == 0 {
		return nil
	}
	return &genai.Part{
		Text:             p.Text,
		Thought:          p.Thought,
		ThoughtSignature: bytes.Clone(p.ThoughtSignature),
	}
}

func toGenaiConfig(req GenerateRequest) *genai.GenerateContentConfig {
	if req.SystemPrompt == "" && len(req.Tools) == 0 {
		return nil
	}
	cfg := &genai.GenerateContentConfig{}
	if req.SystemPrompt != "" {
		cfg.SystemInstruction = genai.NewContentFromText(req.SystemPrompt, genai.RoleUser)
	}
	if len(req.Tools) > 0 {
		decls := make([]*genai.FunctionDeclaration, 0, len(req.Tools))
		for _, td := range req.Tools {
			props := make(map[string]*genai.Schema, len(td.Parameters))
			for name, param := range td.Parameters {
				schemaType := genai.TypeString
				if param.Type == ParamInteger {
					schemaType = genai.TypeInteger
				}
				props[name] = &genai.Schema{
					Type:        schemaType,
					Description: param.Description,
				}
			}
			decls = append(decls, &genai.FunctionDeclaration{
				Name:        td.Name,
				Description: td.Description,
				Parameters: &genai.Schema{
					Type:       genai.TypeObject,
					Properties: props,
					Required:   slices.Clone(td.Required),
				},
			})
		}
		cfg.Tools = []*genai.Tool{{FunctionDeclarations: decls}}
	}
	return cfg
}

func fromGenaiResponse(resp *genai.GenerateContentResponse) *Response {
	out := &Response{
		Message: Message{Role: RoleModel},
		Usage:   ExtractUsage(resp),
	}
	if resp == nil {
		return out
	}
	if len(resp.Candidates) > 0 && resp.Candidates[0] != nil && resp.Candidates[0].Content != nil {
		for _, gp := range resp.Candidates[0].Content.Parts {
			if part, ok := fromGenaiPart(gp); ok {
				out.Message.Parts = append(out.Message.Parts, part)
			}
		}
		return out
	}
	if text := resp.Text(); text != "" {
		out.Message.Parts = []Part{{Text: text}}
	}
	return out
}

func fromGenaiPart(gp *genai.Part) (Part, bool) {
	if gp == nil {
		return Part{}, false
	}
	if gp.FunctionCall != nil {
		return Part{
			ToolCall: &ToolCall{
				ID:   gp.FunctionCall.ID,
				Name: gp.FunctionCall.Name,
				Args: gp.FunctionCall.Args,
			},
			ThoughtSignature: bytes.Clone(gp.ThoughtSignature),
		}, true
	}
	if gp.FunctionResponse != nil {
		out, _ := gp.FunctionResponse.Response["output"].(string)
		return Part{
			ToolResult: &ToolResult{
				ID:     gp.FunctionResponse.ID,
				Name:   gp.FunctionResponse.Name,
				Output: out,
			},
		}, true
	}
	if gp.Text == "" && !gp.Thought && len(gp.ThoughtSignature) == 0 {
		return Part{}, false
	}
	return Part{
		Text:             gp.Text,
		Thought:          gp.Thought,
		ThoughtSignature: bytes.Clone(gp.ThoughtSignature),
	}, true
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
