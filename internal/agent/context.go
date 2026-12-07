package agent

import (
	"fmt"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"google.golang.org/genai"
)

const (
	keepRecentMessages      = 6
	minPrunableOutputBytes  = 400
	maxWorkspaceAgentsBytes = 16 * 1024
	maxWorkspaceListLines   = 50
)

type SessionUsage struct {
	LastPromptTokens  int
	TotalPromptTokens int
	TotalOutputTokens int
	TotalCachedTokens int
	HasRealUsage      bool
	PrunedOutputs     int
}

func (u *SessionUsage) Record(usage llm.Usage) {
	if usage.PromptTokens == 0 && usage.OutputTokens == 0 && usage.TotalTokens == 0 {
		return
	}
	u.HasRealUsage = true
	if usage.PromptTokens > 0 {
		u.LastPromptTokens = usage.PromptTokens
		u.TotalPromptTokens += usage.PromptTokens
	}
	u.TotalOutputTokens += usage.OutputTokens
	u.TotalCachedTokens += usage.CachedTokens
}

func (u *SessionUsage) Reset() {
	*u = SessionUsage{}
}

func PruneHistory(history []*genai.Content, maxTokens, currentTokens int) ([]*genai.Content, int) {
	if maxTokens <= 0 || currentTokens <= maxTokens || len(history) <= keepRecentMessages {
		return history, 0
	}

	cutoff := len(history) - keepRecentMessages
	cloned := make([]*genai.Content, len(history))
	copy(cloned, history)

	pruned := 0
	for i := 0; i < cutoff; i++ {
		msg := cloned[i]
		if msg == nil || len(msg.Parts) == 0 {
			continue
		}

		modified := false
		newParts := make([]*genai.Part, len(msg.Parts))
		copy(newParts, msg.Parts)

		for j, part := range newParts {
			if part == nil || part.FunctionResponse == nil {
				continue
			}
			rawOut, ok := part.FunctionResponse.Response["output"].(string)
			if !ok || len(rawOut) <= minPrunableOutputBytes || strings.HasPrefix(rawOut, "[pruned tool output:") {
				continue
			}

			stub := fmt.Sprintf("[pruned tool output: %s, %d bytes]", part.FunctionResponse.Name, len(rawOut))
			newResp := make(map[string]any, len(part.FunctionResponse.Response))
			for k, v := range part.FunctionResponse.Response {
				newResp[k] = v
			}
			newResp["output"] = stub

			partCopy := *part
			frCopy := *part.FunctionResponse
			frCopy.Response = newResp
			partCopy.FunctionResponse = &frCopy
			newParts[j] = &partCopy
			modified = true
			pruned++
		}

		if modified {
			msgCopy := *msg
			msgCopy.Parts = newParts
			cloned[i] = &msgCopy
		}
	}

	if pruned == 0 {
		return history, 0
	}
	return cloned, pruned
}

func LoadWorkspaceContext(workdir string) string {
	if strings.TrimSpace(workdir) == "" {
		return ""
	}
	var sections []string

	if listing, err := tools.ListDir(workdir, "."); err == nil && listing != "" && listing != "(empty directory)" {
		lines := strings.Split(listing, "\n")
		if len(lines) > maxWorkspaceListLines {
			lines = append(lines[:maxWorkspaceListLines], "(truncated)")
		}
		sections = append(sections, "Workspace files:\n"+strings.Join(lines, "\n"))
	}

	if exists, content, _, err := tools.ReadFileRawWithPerm(workdir, "AGENTS.md"); err == nil && exists {
		trimmed := strings.TrimSpace(content)
		if len(trimmed) > maxWorkspaceAgentsBytes {
			trimmed = trimmed[:maxWorkspaceAgentsBytes] + "\n(truncated)"
		}
		if trimmed != "" {
			sections = append(sections, "Workspace AGENTS.md:\n"+trimmed)
		}
	}

	return strings.Join(sections, "\n\n")
}
