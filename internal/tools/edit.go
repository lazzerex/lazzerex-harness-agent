package tools

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/sandbox"
	"github.com/lazzerex/lazzerex-harness-agent/internal/ui"
)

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
	if err := atomicWriteInRoot(osRoot, rel, updated, 0); err != nil {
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
	if err := atomicWriteInRoot(osRoot, rel, updated, 0); err != nil {
		return "", fmt.Errorf("edit file %q: %w", path, err)
	}
	return fmt.Sprintf("Edited %s (old: %d bytes, new: %d bytes)", path, len(original), len(updated)), nil
}

func RestoreFile(root, path, content string, perm os.FileMode) error {
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return err
	}
	defer osRoot.Close()

	return atomicWriteInRoot(osRoot, rel, content, perm)
}

func RemoveFile(root, path string) error {
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return err
	}
	defer osRoot.Close()

	info, err := osRoot.Lstat(rel)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", path)
	}
	return osRoot.Remove(rel)
}

func ReadFileRawWithPerm(root, path string) (bool, string, os.FileMode, error) {
	osRoot, rel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return false, "", 0, err
	}
	defer osRoot.Close()

	info, err := osRoot.Stat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, "", 0, nil
		}
		return false, "", 0, err
	}
	if info.IsDir() {
		return false, "", 0, fmt.Errorf("%q is a directory", path)
	}
	if !info.Mode().IsRegular() {
		return false, "", 0, fmt.Errorf("%q is not a regular file", path)
	}
	content, truncated, err := readFileInRoot(osRoot, rel, path)
	if err != nil {
		return false, "", 0, err
	}
	if truncated {
		return false, "", 0, fmt.Errorf("%q exceeds %d byte checkpoint limit", path, MaxReadFileBytes)
	}
	return true, content, info.Mode().Perm(), nil
}
