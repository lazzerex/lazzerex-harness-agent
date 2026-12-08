package trace

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/llm"
)

func validateMessage(msg llm.Message) error {
	if msg.Role != llm.RoleUser && msg.Role != llm.RoleModel {
		return fmt.Errorf("invalid message role %q", msg.Role)
	}
	for i, p := range msg.Parts {
		hasCall := p.ToolCall != nil
		hasResult := p.ToolResult != nil
		hasText := p.Text != "" || p.Thought
		if hasCall && hasResult {
			return fmt.Errorf("part %d sets both tool_call and tool_result", i)
		}
		if (hasCall || hasResult) && hasText {
			return fmt.Errorf("part %d mixes text/thought with tool payload", i)
		}
		if hasCall && strings.TrimSpace(p.ToolCall.Name) == "" {
			return fmt.Errorf("part %d has empty tool_call name", i)
		}
		if hasResult && strings.TrimSpace(p.ToolResult.Name) == "" {
			return fmt.Errorf("part %d has empty tool_result name", i)
		}
	}
	return nil
}

func LoadSession(dir, id string) ([]llm.Message, SessionMeta, error) {
	if err := ValidateSessionID(id); err != nil {
		return nil, SessionMeta{}, err
	}
	root, err := openSecureDirRoot(dir)
	if err != nil {
		return nil, SessionMeta{}, fmt.Errorf("open trace directory: %w", err)
	}
	defer root.Close()

	f, err := root.Open(id + ".jsonl")
	if err != nil {
		return nil, SessionMeta{}, fmt.Errorf("open session %q: %w", id, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, SessionMeta{}, fmt.Errorf("stat session %q: %w", id, err)
	}
	if !info.Mode().IsRegular() {
		return nil, SessionMeta{}, fmt.Errorf("session %q is not a regular file", id)
	}
	if info.Size() > maxSessionBytes {
		return nil, SessionMeta{}, fmt.Errorf("session %q exceeds %d byte limit", id, maxSessionBytes)
	}

	meta := SessionMeta{ID: id, UpdatedAt: info.ModTime().UTC()}
	var history []llm.Message

	scanner := bufio.NewScanner(io.LimitReader(f, maxSessionBytes))
	scanner.Buffer(make([]byte, 0, 64*1024), maxTraceLineBytes)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return nil, SessionMeta{}, fmt.Errorf("parse session %q line %d: %w", id, lineNo, err)
		}
		if !ev.Timestamp.IsZero() {
			if meta.StartedAt.IsZero() {
				meta.StartedAt = ev.Timestamp
			}
			meta.UpdatedAt = ev.Timestamp
		}
		if ev.Model != "" {
			meta.Model = ev.Model
		}
		if ev.Workdir != "" {
			meta.Workdir = ev.Workdir
		}

		switch ev.Type {
		case EventMessage:
			if ev.Message != nil {
				if err := validateMessage(*ev.Message); err != nil {
					return nil, SessionMeta{}, fmt.Errorf("invalid session %q line %d: %w", id, lineNo, err)
				}
				msg := *ev.Message
				history = append(history, msg)
				if msg.Role == llm.RoleModel && !hasToolCalls(msg) {
					meta.Turns++
				}
			}
		case EventCompact:
			for _, msg := range ev.History {
				if err := validateMessage(msg); err != nil {
					return nil, SessionMeta{}, fmt.Errorf("invalid session %q line %d: %w", id, lineNo, err)
				}
			}
			history = slices.Clone(ev.History)
		case EventHistoryReset:
			history = nil
			meta.Turns = 0
			meta.ToolCalls = 0
			meta.LastPromptTokens = 0
			meta.TotalUsage = llm.Usage{}
			meta.HasUsage = false
		case EventToolCall:
			meta.ToolCalls++
		case EventLLMCall:
			if ev.Usage != nil && (*ev.Usage != (llm.Usage{})) {
				meta.HasUsage = true
				if ev.Usage.PromptTokens > 0 {
					meta.LastPromptTokens = ev.Usage.PromptTokens
					meta.TotalUsage.PromptTokens += ev.Usage.PromptTokens
				}
				meta.TotalUsage.OutputTokens += ev.Usage.OutputTokens
				meta.TotalUsage.CachedTokens += ev.Usage.CachedTokens
				meta.TotalUsage.TotalTokens += ev.Usage.TotalTokens
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, SessionMeta{}, fmt.Errorf("read session %q: %w", id, err)
	}
	return history, meta, nil
}

func ListSessions(dir string, limit int) ([]SessionSummary, error) {
	if limit <= 0 {
		limit = defaultListLimit
	}
	root, err := openSecureDirRoot(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open trace directory: %w", err)
	}
	defer root.Close()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("list trace directory: %w", err)
	}

	type candidate struct {
		id      string
		modTime time.Time
	}
	var cands []candidate
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".jsonl") || entry.Type()&os.ModeSymlink != 0 || entry.IsDir() {
			continue
		}
		id := strings.TrimSuffix(name, ".jsonl")
		if err := ValidateSessionID(id); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		cands = append(cands, candidate{id: id, modTime: info.ModTime().UTC()})
	}

	sort.Slice(cands, func(i, j int) bool {
		if !cands[i].modTime.Equal(cands[j].modTime) {
			return cands[i].modTime.After(cands[j].modTime)
		}
		return cands[i].id > cands[j].id
	})

	if len(cands) > limit {
		cands = cands[:limit]
	}

	out := make([]SessionSummary, 0, len(cands))
	for _, c := range cands {
		summary, err := summarizeSession(root, c.id, c.modTime)
		if err != nil {
			continue
		}
		out = append(out, summary)
	}
	return out, nil
}

type summaryEvent struct {
	Type    EventType        `json:"type"`
	Model   string           `json:"model"`
	Message *summaryMessage  `json:"message"`
	History []summaryMessage `json:"history"`
}

type summaryMessage struct {
	Role  llm.Role      `json:"role"`
	Parts []summaryPart `json:"parts"`
}

type summaryPart struct {
	Text       string `json:"text"`
	Thought    bool   `json:"thought"`
	ToolCall   *any   `json:"tool_call"`
	ToolResult *any   `json:"tool_result"`
}

func summarizeSession(root *os.Root, id string, modTime time.Time) (SessionSummary, error) {
	f, err := root.Open(id + ".jsonl")
	if err != nil {
		return SessionSummary{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSessionBytes {
		return SessionSummary{}, errors.New("unreadable session file")
	}

	summary := SessionSummary{ID: id, ModTime: modTime}
	scanner := bufio.NewScanner(io.LimitReader(f, maxSessionBytes))
	scanner.Buffer(make([]byte, 0, 16*1024), maxTraceLineBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev summaryEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return SessionSummary{}, err
		}
		if ev.Model != "" {
			summary.Model = ev.Model
		}
		switch ev.Type {
		case EventMessage:
			if ev.Message != nil {
				summary.Messages++
				if summary.Preview == "" {
					summary.Preview = extractSummaryPreview(*ev.Message)
				}
			}
		case EventCompact:
			summary.Messages = len(ev.History)
			summary.Preview = ""
			for _, m := range ev.History {
				if p := extractSummaryPreview(m); p != "" {
					summary.Preview = p
					break
				}
			}
		case EventHistoryReset:
			summary.Messages = 0
			summary.Preview = ""
		}
	}
	if err := scanner.Err(); err != nil {
		return SessionSummary{}, err
	}
	return summary, nil
}

func extractSummaryPreview(msg summaryMessage) string {
	if msg.Role != llm.RoleUser {
		return ""
	}
	for _, p := range msg.Parts {
		if p.ToolCall != nil || p.ToolResult != nil || p.Thought {
			continue
		}
		clean := strings.Join(strings.Fields(p.Text), " ")
		if clean == "" {
			continue
		}
		if len(clean) > 60 {
			return clean[:57] + "..."
		}
		return clean
	}
	return ""
}

func hasToolCalls(msg llm.Message) bool {
	for _, p := range msg.Parts {
		if p.ToolCall != nil {
			return true
		}
	}
	return false
}
