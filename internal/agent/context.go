package agent

import (
	"fmt"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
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

func PruneHistory(history []llm.Message, maxTokens, currentTokens int) ([]llm.Message, int) {
	if maxTokens <= 0 || currentTokens <= maxTokens || len(history) <= keepRecentMessages {
		return history, 0
	}

	cutoff := len(history) - keepRecentMessages
	cloned := make([]llm.Message, len(history))
	copy(cloned, history)

	pruned := 0
	for i := 0; i < cutoff; i++ {
		msg := cloned[i]
		if len(msg.Parts) == 0 {
			continue
		}

		modified := false
		newParts := make([]llm.Part, len(msg.Parts))
		copy(newParts, msg.Parts)

		for j, part := range newParts {
			if part.ToolResult == nil {
				continue
			}
			rawOut := part.ToolResult.Output
			if len(rawOut) <= minPrunableOutputBytes || strings.HasPrefix(rawOut, "[pruned tool output:") {
				continue
			}

			trCopy := *part.ToolResult
			trCopy.Output = fmt.Sprintf("[pruned tool output: %s, %d bytes]", trCopy.Name, len(rawOut))
			newParts[j].ToolResult = &trCopy
			modified = true
			pruned++
		}

		if modified {
			msg.Parts = newParts
			cloned[i] = msg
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
