package tools

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lazzerex/lazzerex-harness-agent/internal/sandbox"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

const (
	MaxListDirEntries    = 200
	MaxReadFileBytes     = 100 * 1024
	MaxWritePreviewLines = 40
)

type FileSnapshot struct {
	Exists  bool
	Size    int64
	ModTime time.Time
}

func snapshotInRoot(osRoot *os.Root, rel string) (FileSnapshot, error) {
	info, err := osRoot.Stat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FileSnapshot{Exists: false}, nil
		}
		return FileSnapshot{}, err
	}
	if info.IsDir() {
		return FileSnapshot{}, fmt.Errorf("%q is a directory", rel)
	}
	if !info.Mode().IsRegular() {
		return FileSnapshot{}, fmt.Errorf("%q is not a regular file", rel)
	}
	return FileSnapshot{
		Exists:  true,
		Size:    info.Size(),
		ModTime: info.ModTime(),
	}, nil
}

func verifySnapshot(osRoot *os.Root, rel string, expected FileSnapshot) error {
	current, err := snapshotInRoot(osRoot, rel)
	if err != nil {
		return err
	}
	if current.Exists != expected.Exists {
		return errors.New("file state changed since proposal preview; refusing to overwrite")
	}
	if expected.Exists && (current.Size != expected.Size || !current.ModTime.Equal(expected.ModTime)) {
		return errors.New("file changed since proposal preview; refusing to overwrite")
	}
	return nil
}

func ListDir(root, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		path = "."
	}
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return "", err
	}
	defer osRoot.Close()

	dir, err := osRoot.Open(rel)
	if err != nil {
		return "", fmt.Errorf("list directory %q: %w", path, err)
	}
	defer dir.Close()

	entries, err := dir.ReadDir(-1)
	if err != nil {
		return "", fmt.Errorf("list directory %q: %w", path, err)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	var names []string
	for _, entry := range entries {
		if sandbox.IsForbiddenName(entry.Name()) {
			continue
		}
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}

	if len(names) == 0 {
		return "(empty directory)", nil
	}

	truncated := false
	total := len(names)
	if total > MaxListDirEntries {
		names = names[:MaxListDirEntries]
		truncated = true
	}

	result := strings.Join(names, "\n")
	if truncated {
		result += fmt.Sprintf("\n(truncated) showing %d of %d entries", MaxListDirEntries, total)
	}
	return result, nil
}

func readFileInRoot(osRoot *os.Root, rel, displayPath string) (string, bool, error) {
	info, err := osRoot.Stat(rel)
	if err != nil {
		return "", false, fmt.Errorf("read file %q: %w", displayPath, err)
	}
	if info.IsDir() {
		return "", false, fmt.Errorf("%q is a directory", displayPath)
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("%q is not a regular file", displayPath)
	}

	file, err := osRoot.Open(rel)
	if err != nil {
		return "", false, fmt.Errorf("read file %q: %w", displayPath, err)
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, MaxReadFileBytes+1))
	if err != nil {
		return "", false, fmt.Errorf("read file %q: %w", displayPath, err)
	}

	truncated := false
	if len(data) > MaxReadFileBytes {
		data = data[:MaxReadFileBytes]
		truncated = true
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", false, fmt.Errorf("%q appears to be a binary file", displayPath)
	}
	return string(data), truncated, nil
}

func ReadFile(root, path string) (string, error) {
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return "", err
	}
	defer osRoot.Close()

	content, truncated, err := readFileInRoot(osRoot, rel, path)
	if err != nil {
		return "", err
	}
	if truncated {
		content += "\n(truncated)"
	}
	return content, nil
}

func FormatWriteProposal(root, path, content string, theme ui.Theme) (string, FileSnapshot, error) {
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return "", FileSnapshot{}, err
	}
	defer osRoot.Close()

	snap, err := snapshotInRoot(osRoot, rel)
	if err != nil {
		return "", FileSnapshot{}, fmt.Errorf("inspect %q: %w", path, err)
	}

	title := fmt.Sprintf("Proposal: write_file %q", ui.SanitizeInline(path))
	var body []string

	if snap.Exists {
		body = append(body, theme.Yellow(fmt.Sprintf("will OVERWRITE existing file (old: %d bytes, new: %d bytes)", snap.Size, len(content))))
		oldContent, truncated, readErr := readFileInRoot(osRoot, rel, path)
		if readErr == nil && !truncated {
			body = append(body, ui.FormatUnifiedDiff(oldContent, content, theme))
			return ui.RenderOpenFrame(title, strings.Join(body, "\n"), theme.Yellow, theme), snap, nil
		}
	}

	safeContent := ui.SanitizeTerminal(strings.ReplaceAll(content, "\r\n", "\n"))
	lines := countAndPreviewLines(safeContent, MaxWritePreviewLines)
	body = append(body, theme.Dim(fmt.Sprintf("new file (%d lines, %d bytes)", lines.total, len(content))))
	if lines.preview != "" {
		body = append(body, lines.preview)
	}
	if lines.omitted > 0 {
		body = append(body, theme.Dim(fmt.Sprintf("... (%d more lines)", lines.omitted)))
	}
	return ui.RenderOpenFrame(title, strings.Join(body, "\n"), theme.Yellow, theme), snap, nil
}

type linePreview struct {
	total   int
	omitted int
	preview string
}

func countAndPreviewLines(content string, maxLines int) linePreview {
	if content == "" {
		return linePreview{}
	}
	trimmed := strings.TrimSuffix(content, "\n")
	parts := strings.Split(trimmed, "\n")
	total := len(parts)
	if total <= maxLines {
		return linePreview{total: total, preview: strings.Join(parts, "\n")}
	}
	return linePreview{
		total:   total,
		omitted: total - maxLines,
		preview: strings.Join(parts[:maxLines], "\n"),
	}
}

func atomicWriteInRoot(osRoot *os.Root, rel, content string) error {
	dir := filepath.Dir(rel)
	if dir != "." {
		if err := osRoot.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create parent directories: %w", err)
		}
	}

	perm := os.FileMode(0o644)
	if info, err := osRoot.Stat(rel); err == nil {
		if info.IsDir() {
			return fmt.Errorf("%q is a directory", rel)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%q is not a regular file", rel)
		}
		perm = info.Mode().Perm()
	}

	var token [8]byte
	if _, err := rand.Read(token[:]); err != nil {
		return fmt.Errorf("generate temp filename: %w", err)
	}
	tmpName := ".lazzerex-tmp-" + hex.EncodeToString(token[:])
	tmpRel := tmpName
	if dir != "." {
		tmpRel = filepath.Join(dir, tmpName)
	}

	tmpFile, err := osRoot.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}

	_, writeErr := io.WriteString(tmpFile, content)
	closeErr := tmpFile.Close()
	if writeErr != nil {
		_ = osRoot.Remove(tmpRel)
		return writeErr
	}
	if closeErr != nil {
		_ = osRoot.Remove(tmpRel)
		return closeErr
	}
	if err := osRoot.Rename(tmpRel, rel); err != nil {
		_ = osRoot.Remove(tmpRel)
		return err
	}
	return nil
}

func WriteFile(root, path, content string) (string, error) {
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return "", err
	}
	defer osRoot.Close()

	if err := atomicWriteInRoot(osRoot, rel, content); err != nil {
		return "", fmt.Errorf("write file %q: %w", path, err)
	}
	return fmt.Sprintf("Wrote %d bytes to %s", len(content), path), nil
}

func WriteFileChecked(root, path, content string, expected FileSnapshot) (string, error) {
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return "", err
	}
	defer osRoot.Close()

	if err := verifySnapshot(osRoot, rel, expected); err != nil {
		return "", fmt.Errorf("write file %q: %w", path, err)
	}
	if err := atomicWriteInRoot(osRoot, rel, content); err != nil {
		return "", fmt.Errorf("write file %q: %w", path, err)
	}
	return fmt.Sprintf("Wrote %d bytes to %s", len(content), path), nil
}

func prepareEdit(osRoot *os.Root, rel, path, oldText, newText string) (string, string, error) {
	if oldText == "" {
		return "", "", errors.New("old_text must not be empty")
	}
	if oldText == newText {
		return "", "", errors.New("old_text and new_text are identical")
	}
	original, truncated, err := readFileInRoot(osRoot, rel, path)
	if err != nil {
		return "", "", err
	}
	if truncated {
		return "", "", fmt.Errorf("%q exceeds %d byte edit limit", path, MaxReadFileBytes)
	}
	matches := strings.Count(original, oldText)
	if matches == 0 {
		return "", "", fmt.Errorf("old_text not found in %q", path)
	}
	if matches > 1 {
		return "", "", fmt.Errorf("old_text matched %d times in %q; provide more surrounding context", matches, path)
	}
	updated := strings.Replace(original, oldText, newText, 1)
	return original, updated, nil
}

func FormatEditProposal(root, path, oldText, newText string, theme ui.Theme) (string, FileSnapshot, error) {
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return "", FileSnapshot{}, err
	}
	defer osRoot.Close()

	snap, err := snapshotInRoot(osRoot, rel)
	if err != nil {
		return "", FileSnapshot{}, fmt.Errorf("inspect %q: %w", path, err)
	}
	original, updated, err := prepareEdit(osRoot, rel, path, oldText, newText)
	if err != nil {
		return "", FileSnapshot{}, err
	}

	title := fmt.Sprintf("Proposal: edit_file %q", ui.SanitizeInline(path))
	diff := ui.FormatUnifiedDiff(original, updated, theme)
	return ui.RenderOpenFrame(title, diff, theme.Yellow, theme), snap, nil
}

func EditFile(root, path, oldText, newText string) (string, error) {
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return "", err
	}
	defer osRoot.Close()

	original, updated, err := prepareEdit(osRoot, rel, path, oldText, newText)
	if err != nil {
		return "", err
	}
	if err := atomicWriteInRoot(osRoot, rel, updated); err != nil {
		return "", fmt.Errorf("edit file %q: %w", path, err)
	}
	return fmt.Sprintf("Edited %s (old: %d bytes, new: %d bytes)", path, len(original), len(updated)), nil
}

func EditFileChecked(root, path, oldText, newText string, expected FileSnapshot) (string, error) {
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return "", err
	}
	defer osRoot.Close()

	if err := verifySnapshot(osRoot, rel, expected); err != nil {
		return "", fmt.Errorf("edit file %q: %w", path, err)
	}
	original, updated, err := prepareEdit(osRoot, rel, path, oldText, newText)
	if err != nil {
		return "", err
	}
	if err := atomicWriteInRoot(osRoot, rel, updated); err != nil {
		return "", fmt.Errorf("edit file %q: %w", path, err)
	}
	return fmt.Sprintf("Edited %s (old: %d bytes, new: %d bytes)", path, len(original), len(updated)), nil
}
