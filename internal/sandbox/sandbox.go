package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func EnsureWorkdir(workdir, defaultWorkdir string) error {
	if workdir == defaultWorkdir {
		if err := os.MkdirAll(workdir, 0o755); err != nil {
			return fmt.Errorf("create workdir %q: %w", workdir, err)
		}
	}
	_, err := ResolveRoot(workdir)
	return err
}

func ResolveRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", errors.New("root directory is empty")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve root %q: %w", root, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("resolve root %q: %w", root, err)
	}
	return realRoot, nil
}

func OpenConfinement(root, p string) (*os.Root, string, error) {
	realRoot, rel, err := resolvePathInRoot(root, p)
	if err != nil {
		return nil, "", err
	}
	osRoot, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, "", fmt.Errorf("open root %q: %w", root, err)
	}
	return osRoot, rel, nil
}

func ResolvePath(root, p string) (string, error) {
	realRoot, rel, err := resolvePathInRoot(root, p)
	if err != nil {
		return "", err
	}
	if rel == "." {
		return realRoot, nil
	}
	return filepath.Join(realRoot, rel), nil
}

func resolvePathInRoot(root, p string) (string, string, error) {
	if p == "" || strings.ContainsRune(p, 0) {
		return "", "", errors.New("path is empty or invalid")
	}
	if filepath.IsAbs(p) {
		return "", "", fmt.Errorf("absolute path %q is not allowed", p)
	}

	realRoot, err := ResolveRoot(root)
	if err != nil {
		return "", "", err
	}

	cleaned := filepath.Clean(p)
	if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("path %q escapes working directory", p)
	}
	if err := checkForbiddenComponents(cleaned); err != nil {
		return "", "", err
	}

	joined := filepath.Join(realRoot, cleaned)
	if !isWithinRoot(realRoot, joined) {
		return "", "", fmt.Errorf("path %q escapes working directory", p)
	}

	resolved, err := resolveExistingPrefix(realRoot, joined)
	if err != nil {
		return "", "", fmt.Errorf("path %q: %w", p, err)
	}
	if !isWithinRoot(realRoot, resolved) {
		return "", "", fmt.Errorf("path %q escapes working directory via symlink", p)
	}

	relResolved, err := filepath.Rel(realRoot, resolved)
	if err != nil {
		return "", "", fmt.Errorf("path %q: %w", p, err)
	}
	if err := checkForbiddenComponents(relResolved); err != nil {
		return "", "", err
	}

	return realRoot, relResolved, nil
}

func resolveExistingPrefix(realRoot, target string) (string, error) {
	current := target
	var missing []string

	for {
		_, err := os.Lstat(current)
		if err == nil {
			resolved, evalErr := filepath.EvalSymlinks(current)
			if evalErr != nil {
				return "", evalErr
			}
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if current == realRoot {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

func isWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func IsForbiddenName(name string) bool {
	lower := strings.ToLower(name)
	return lower == ".git" || lower == ".env" || strings.HasPrefix(lower, ".env.")
}

func checkForbiddenComponents(relPath string) error {
	if relPath == "." {
		return nil
	}
	for _, part := range strings.Split(filepath.ToSlash(relPath), "/") {
		if IsForbiddenName(part) {
			return fmt.Errorf("access to %q is forbidden", part)
		}
	}
	return nil
}
