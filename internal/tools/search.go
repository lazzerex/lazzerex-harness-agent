package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lazzerex/lazzerex-harness-agent/internal/sandbox"
)

const (
	maxSearchMatches     = 100
	maxSearchFiles       = 1000
	maxSearchOutputBytes = 16 * 1024
	maxSearchLineChars   = 200
	maxTreeDepth         = 3
	maxTreeEntries       = 100
)

func SearchFiles(root, query, path string) (string, error) {
	if strings.TrimSpace(query) == "" {
		return "", errors.New("query is empty")
	}
	if strings.TrimSpace(path) == "" {
		path = "."
	}
	osRoot, startRel, err := sandbox.OpenConfinement(root, path)
	if err != nil {
		return "", err
	}
	defer osRoot.Close()

	needle := strings.ToLower(query)
	var matches []string
	var totalBytes int
	filesScanned := 0
	truncated := false

	var walk func(rel string) error
	walk = func(rel string) error {
		if truncated {
			return nil
		}
		info, err := osRoot.Lstat(rel)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		if !info.IsDir() {
			if !info.Mode().IsRegular() {
				return nil
			}
			if filesScanned >= maxSearchFiles {
				truncated = true
				return nil
			}
			filesScanned++
			content, _, readErr := readFileInRoot(osRoot, rel, rel)
			if readErr != nil {
				return nil
			}
			lines := strings.Split(content, "\n")
			for i, rawLine := range lines {
				if strings.Contains(strings.ToLower(rawLine), needle) {
					line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
					if len(line) > maxSearchLineChars {
						line = line[:maxSearchLineChars] + "..."
					}
					entry := fmt.Sprintf("%s:%d: %s", filepath.ToSlash(rel), i+1, line)
					if len(matches) >= maxSearchMatches || totalBytes+len(entry)+1 > maxSearchOutputBytes {
						truncated = true
						return nil
					}
					matches = append(matches, entry)
					totalBytes += len(entry) + 1
				}
			}
			return nil
		}

		dir, err := osRoot.Open(rel)
		if err != nil {
			return err
		}
		entries, readErr := dir.ReadDir(-1)
		_ = dir.Close()
		if readErr != nil {
			return readErr
		}
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})
		for _, entry := range entries {
			if truncated {
				return nil
			}
			if sandbox.IsForbiddenName(entry.Name()) || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			child := entry.Name()
			if rel != "." {
				child = filepath.Join(rel, entry.Name())
			}
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walk(startRel); err != nil {
		return "", fmt.Errorf("search %q: %w", path, err)
	}
	if len(matches) == 0 {
		return "No matches found.", nil
	}
	result := strings.Join(matches, "\n")
	if truncated {
		result += "\n(truncated)"
	}
	return result, nil
}

func TreeSummary(root string) (string, error) {
	osRoot, rel, err := sandbox.OpenConfinement(root, ".")
	if err != nil {
		return "", err
	}
	defer osRoot.Close()

	var lines []string
	truncated := false

	var walk func(cur string, depth int, prefix string) error
	walk = func(cur string, depth int, prefix string) error {
		if depth > maxTreeDepth || truncated {
			return nil
		}
		dir, err := osRoot.Open(cur)
		if err != nil {
			return err
		}
		entries, readErr := dir.ReadDir(-1)
		_ = dir.Close()
		if readErr != nil {
			return readErr
		}
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})

		for _, entry := range entries {
			if sandbox.IsForbiddenName(entry.Name()) || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if len(lines) >= maxTreeEntries {
				truncated = true
				return nil
			}
			name := entry.Name()
			if entry.IsDir() {
				name += "/"
			}
			lines = append(lines, prefix+name)
			if entry.IsDir() && depth < maxTreeDepth {
				child := entry.Name()
				if cur != "." {
					child = filepath.Join(cur, entry.Name())
				}
				if err := walk(child, depth+1, prefix+"  "); err != nil {
					return err
				}
			}
		}
		return nil
	}

	if err := walk(rel, 1, ""); err != nil {
		return "", err
	}
	if len(lines) == 0 {
		return "(empty directory)", nil
	}
	out := strings.Join(lines, "\n")
	if truncated {
		out += "\n(truncated)"
	}
	return out, nil
}
