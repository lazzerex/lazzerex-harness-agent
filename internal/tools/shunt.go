package tools

import (
	"errors"
	"fmt"
	"strings"
)

const (
	maxShuntedOutputs   = 16
	maxShuntedEntrySize = 256 * 1024
)

type shuntedEntry struct {
	id      string
	content string
}

type OutputStore struct {
	nextID  int
	entries []shuntedEntry
}

func NewOutputStore() *OutputStore {
	return &OutputStore{}
}

func (s *OutputStore) Shunt(text string, inlineLimit int) string {
	if s == nil || inlineLimit <= 0 || len(text) <= inlineLimit {
		return text
	}

	stored := text
	if len(stored) > maxShuntedEntrySize {
		stored = stored[:maxShuntedEntrySize]
	}

	s.nextID++
	id := fmt.Sprintf("out-%d", s.nextID)
	s.entries = append(s.entries, shuntedEntry{id: id, content: stored})
	if len(s.entries) > maxShuntedOutputs {
		s.entries = s.entries[len(s.entries)-maxShuntedOutputs:]
	}

	headLen := (inlineLimit * 2) / 3
	tailLen := inlineLimit - headLen
	if headLen+tailLen >= len(text) {
		return text
	}
	omitted := len(text) - headLen - tailLen
	return fmt.Sprintf("%s\n... (omitted %d bytes; full output stored as %s, use read_output to inspect) ...\n%s",
		text[:headLen], omitted, id, text[len(text)-tailLen:])
}

func (s *OutputStore) ReadSlice(id string, startLine, endLine int) (string, error) {
	if s == nil {
		return "", errors.New("output store is empty")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("output id is empty")
	}
	if startLine < 0 || endLine < 0 {
		return "", errors.New("start_line and end_line must be positive integers")
	}
	if startLine > 0 && endLine > 0 && endLine < startLine {
		return "", fmt.Errorf("end_line (%d) must be >= start_line (%d)", endLine, startLine)
	}

	for i := len(s.entries) - 1; i >= 0; i-- {
		if s.entries[i].id == id {
			return formatNumberedSlice(s.entries[i].content, startLine, endLine, false)
		}
	}
	return "", fmt.Errorf("output %q not found", id)
}

func (s *OutputStore) Clear() {
	if s == nil {
		return
	}
	s.entries = nil
}
