package agent

import (
	"errors"
	"fmt"
	"os"

	"github.com/lazzerex/lazzerex-harness-agent/internal/tools"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

const (
	maxCheckpoints     = 20
	maxCheckpointBytes = 2 * 1024 * 1024
)

type Checkpoint struct {
	Path    string
	Existed bool
	Content string
	Perm    os.FileMode
}

type CheckpointStack struct {
	items      []Checkpoint
	totalBytes int
}

func (s *CheckpointStack) Len() int {
	if s == nil {
		return 0
	}
	return len(s.items)
}

func (s *CheckpointStack) Clear() {
	if s == nil {
		return
	}
	s.items = nil
	s.totalBytes = 0
}

func (s *CheckpointStack) Capture(workdir, path string) error {
	if s == nil {
		return nil
	}
	existed, content, perm, err := tools.ReadFileRawWithPerm(workdir, path)
	if err != nil {
		return err
	}
	if len(content) > maxCheckpointBytes {
		return nil
	}

	cp := Checkpoint{
		Path:    path,
		Existed: existed,
		Content: content,
		Perm:    perm,
	}
	s.items = append(s.items, cp)
	s.totalBytes += len(content)

	for len(s.items) > maxCheckpoints || (s.totalBytes > maxCheckpointBytes && len(s.items) > 1) {
		s.totalBytes -= len(s.items[0].Content)
		s.items = s.items[1:]
	}
	return nil
}

func (s *CheckpointStack) Undo(workdir string, theme ui.Theme) (string, error) {
	if s == nil || len(s.items) == 0 {
		return "", errors.New("nothing to undo")
	}

	cp := s.items[len(s.items)-1]
	s.items = s.items[:len(s.items)-1]
	s.totalBytes -= len(cp.Content)

	if !cp.Existed {
		if err := tools.RemoveFile(workdir, cp.Path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Sprintf("File %q was already removed.", cp.Path), nil
			}
			return "", fmt.Errorf("undo create %q: %w", cp.Path, err)
		}
		return fmt.Sprintf("Undid creation of %q (removed file).", cp.Path), nil
	}

	_, currentContent, _, readErr := tools.ReadFileRawWithPerm(workdir, cp.Path)
	if err := tools.RestoreFile(workdir, cp.Path, cp.Content, cp.Perm); err != nil {
		return "", fmt.Errorf("undo edit %q: %w", cp.Path, err)
	}

	title := fmt.Sprintf("Undid edit: %q", ui.SanitizeInline(cp.Path))
	if readErr == nil {
		diff := ui.FormatUnifiedDiff(currentContent, cp.Content, theme)
		return ui.RenderOpenFrame(title, diff, theme.Cyan, theme), nil
	}
	return fmt.Sprintf("Restored %q (%d bytes).", cp.Path, len(cp.Content)), nil
}
